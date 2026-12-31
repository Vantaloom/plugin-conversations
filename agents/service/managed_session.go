package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/transport"
)

type managedState struct {
	Provider string
	Paused   bool
	Sequence uint64
	Mail     []mailReceipt
	Commands []commandReceipt
	Children map[string]managedChild
}

type managedChild struct {
	Node, Batch, Name, Status string
	LastSequence              uint64
}

type commandReceipt struct {
	ID, Operation, State string
	Targets              []string
}

type mailReceipt struct {
	ID, Target, State string
}

func (h *Handler) markManaged() {
	if h.sessionTopic != nil {
		h.sessionTopic.Mark()
	}
}

type openManagedStore func() (*config.Store[managedState], error)

func (h *Handler) managedStore(id string, create bool) (*config.Store[managedState], error) {
	if v, ok := h.managed.Load(id); ok {
		return v.(openManagedStore)()
	}
	path := filepath.Join(h.dataDir, "managed", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
	if !create {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
	}
	open := openManagedStore(sync.OnceValues(func() (*config.Store[managedState], error) {
		state, err := config.OpenStore(path, managedState{})
		if err != nil {
			return nil, err
		}
		saved, _ := state.Get()
		if slices.ContainsFunc(saved.Mail, func(m mailReceipt) bool { return m.State == "pending" }) ||
			slices.ContainsFunc(saved.Commands, func(c commandReceipt) bool { return c.State == "pending" }) {
			_, _, err = state.Update(0, func(x managedState) (managedState, error) {
				for i := range x.Commands {
					if x.Commands[i].State == "pending" {
						x.Commands[i].State = "unknown"
					}
				}
				for i, m := range x.Mail {
					if m.State == "pending" {
						x.Mail[i].State = "unknown"
					}
				}
				return x, nil
			})
			if err != nil {
				return nil, err
			}
		}
		return state, nil
	}))
	v, _ := h.managed.LoadOrStore(id, open)
	return v.(openManagedStore)()
}

func (h *Handler) registerManaged(id, provider string) error {
	store, err := h.managedStore(id, true)
	if err != nil {
		return err
	}
	_, _, err = store.Update(0, func(x managedState) (managedState, error) {
		x.Provider = provider
		return x, nil
	})
	h.markManaged()
	return err
}

func (h *Handler) isManaged(id string) bool {
	_, err := h.managedStore(id, false)
	return err == nil
}

func (h *Handler) paused(id string) bool {
	store, err := h.managedStore(id, false)
	if err != nil {
		return !os.IsNotExist(err)
	}
	state, _ := store.Get()
	return state.Paused
}

func (h *Handler) setPaused(id string, paused bool) error {
	store, err := h.managedStore(id, false)
	if err != nil {
		return err
	}
	_, _, err = store.Update(0, func(x managedState) (managedState, error) {
		x.Paused = paused
		return x, nil
	})
	if err != nil {
		log.Printf("[acp-host] save pause state: %v", err)
		return err
	}
	h.inbox.mu.Lock()
	if paused {
		h.inbox.interrupted[id] = true
	} else {
		delete(h.inbox.interrupted, id)
	}
	h.inbox.mu.Unlock()
	h.markManaged()
	return nil
}

// Persist intent before a side effect. No store lock is held during RPCs.
func reserveCommand(store *config.Store[managedState], id, operation string, children ...string) (bool, error) {
	if id == "" || len(id) > 128 {
		return false, connect.NewError(connect.CodeInvalidArgument, errors.New("缺少有效操作编号"))
	}
	var targets []string
	if operation == "selected" {
		targets = slices.Clone(children)
		slices.Sort(targets)
		targets = slices.Compact(targets)
		if len(targets) == 0 || targets[0] == "" {
			return false, connect.NewError(connect.CodeInvalidArgument, errors.New("请选择子任务"))
		}
	}
	fresh := false
	_, _, err := store.Update(0, func(state managedState) (managedState, error) {
		for _, cmd := range state.Commands {
			if cmd.ID == id {
				if cmd.Operation != operation || !slices.Equal(cmd.Targets, targets) {
					return state, connect.NewError(connect.CodeAlreadyExists, errors.New("操作编号冲突"))
				}
				return state, nil
			}
			if cmd.State == "pending" {
				return state, connect.NewError(connect.CodeAborted, errors.New("已有操作正在执行"))
			}
		}
		fresh = true
		state.Commands = append(state.Commands, commandReceipt{ID: id, Operation: operation, State: "pending", Targets: targets})
		if len(state.Commands) > 128 {
			state.Commands = state.Commands[1:]
		}
		return state, nil
	})
	return fresh, err
}

func (h *Handler) ManageSession(ctx context.Context, req *connect.Request[acp.ManageSessionRequest]) (*connect.Response[acp.ManageSessionResponse], error) {
	q := req.Msg
	id := q.ConversationId
	store, err := h.managedStore(id, false)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("当前会话尚未使用托管直连"))
	}
	state, _ := store.Get()
	if q.Provider == "" || q.Provider != state.Provider {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("当前会话使用其他直连策略"))
	}
	children := h.managedChildren(id)
	if q.Operation != "status" {
		command := q.GetMeta().GetCommandId()
		fresh, err := reserveCommand(store, command, q.Operation, q.Children...)
		if err != nil {
			return nil, err
		}
		if fresh {
			opErr := h.controlManaged(ctx, q, children)
			_, _, saveErr := store.Update(0, func(state managedState) (managedState, error) {
				for i, cmd := range state.Commands {
					if cmd.ID == command {
						state.Commands[i].State = "done"
						if opErr != nil {
							state.Commands[i].State = "unknown"
						}
						break
					}
				}
				return state, nil
			})
			h.markManaged()
			if opErr != nil || saveErr != nil {
				return nil, errors.Join(opErr, saveErr)
			}
		}
	}
	return h.managedSnapshot(ctx, id, store, children)
}

func (h *Handler) controlManaged(ctx context.Context, q *acp.ManageSessionRequest, children []*subagentRec) error {
	id := q.ConversationId
	switch q.Operation {
	case "pause", "resume":
		if err := h.setPaused(id, q.Operation == "pause"); err != nil {
			return err
		}
		if q.Operation == "resume" {
			h.handOverWaiting(id)
		}
	case "stop", "tree", "selected":
		if q.Operation != "selected" {
			if _, err := h.CancelTurn(ctx, connect.NewRequest(&acp.CancelTurnRequest{ConversationId: id})); err != nil {
				return err
			}
		}
		if q.Operation != "stop" {
			var failures []error
			for _, rec := range children {
				if q.Operation == "selected" && !slices.Contains(q.Children, rec.childID) {
					continue
				}
				if !subagentEnded(h.childSnapshot(rec).Status) {
					if err := h.stopSubagent(rec, "Stopped by user"); err != nil {
						failures = append(failures, err)
					}
				}
			}
			if len(failures) > 0 {
				return errors.Join(failures...)
			}
		}
	case "recover":
		if h.conversationBusy(id) {
			return errors.New("会话仍在运行")
		}
		client := rpc.NewDirectPolicyServiceClient(h.env.CapabilityClient("acp.direct."+q.Provider), h.env.KernelURL, transport.DefaultConnectOptions()...)
		_, err := client.Inspect(ctx, connect.NewRequest(&acp.DirectPolicyServiceInspectRequest{ConversationId: id, Recover: true}))
		return err
	default:
		return errors.New("不支持的操作")
	}
	return nil
}

func (h *Handler) managedSnapshot(ctx context.Context, id string, store *config.Store[managedState], children []*subagentRec) (*connect.Response[acp.ManageSessionResponse], error) {
	state, _ := store.Get()
	client := rpc.NewDirectPolicyServiceClient(h.env.CapabilityClient("acp.direct."+state.Provider), h.env.KernelURL, transport.DefaultConnectOptions()...)
	result, err := client.Inspect(ctx, connect.NewRequest(&acp.DirectPolicyServiceInspectRequest{ConversationId: id}))
	if err != nil {
		return nil, err
	}
	queue, err := h.readInbox(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &acp.ManageSessionResponse{Paused: h.paused(id), Queued: uint32(len(queue)), Stage: result.Msg.Stage, InputTokens: result.Msg.InputTokens, OutputTokens: result.Msg.OutputTokens, Requests: result.Msg.Requests}
	for _, child := range children {
		row := h.childSnapshot(child)
		out.Children = append(out.Children, &acp.ManagedChild{ConversationId: row.ConversationID, Title: row.Name, NodeId: row.Machine, Status: row.Status, Batch: child.parentEventID})
	}
	state, _ = store.Get()
	for _, cmd := range state.Commands {
		out.Commands = append(out.Commands, &acp.ManagedCommand{CommandId: cmd.ID, Operation: cmd.Operation, State: cmd.State})
	}
	for _, mail := range state.Mail {
		out.Deliveries = append(out.Deliveries, &acp.ManagedDelivery{MessageId: mail.ID, TargetId: mail.Target, State: mail.State})
	}
	return connect.NewResponse(out), nil
}

// Record the intent before dispatch. A missing response is ambiguous and never causes another write.
func (h *Handler) trackedMail(sender, targetNode, target, source, from, text string) (string, error) {
	store, err := h.managedStore(sender, false)
	if os.IsNotExist(err) {
		return h.mailAgentOnNode(targetNode, target, source, from, text)
	}
	if err != nil {
		return "", err
	}
	var id string
	var seq uint64
	_, _, err = store.Update(0, func(x managedState) (managedState, error) {
		x.Sequence++
		seq = x.Sequence
		id = fmt.Sprintf("mail-%x-%d", sha256.Sum256([]byte(sender)), x.Sequence)
		x.Mail = append(x.Mail, mailReceipt{id, target, "pending"})
		if len(x.Mail) > 128 {
			for i, mail := range x.Mail {
				if mail.State != "pending" && mail.State != "unknown" {
					x.Mail = slices.Delete(x.Mail, i, i+1)
					break
				}
			}
		}
		return x, nil
	})
	if err != nil {
		return "", err
	}
	h.markManaged()
	delivery, sendErr := h.sendMail(targetNode, target, source, from, text, id, sender, seq)
	if sendErr != nil {
		delivery = "unknown"
	}
	_, _, err = store.Update(0, func(x managedState) (managedState, error) {
		for i := range x.Mail {
			if x.Mail[i].ID == id {
				x.Mail[i].State = delivery
				break
			}
		}
		return x, nil
	})
	h.markManaged()
	return delivery, errors.Join(sendErr, err)
}

// Keep the parent-side index even for children running on another node.
// The conversation and dispatch IDs outlive an upstream segment.
func (h *Handler) rememberChild(rec *subagentRec) error {
	store, err := h.managedStore(rec.parentID, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	snapshot := h.childSnapshot(rec)
	_, _, err = store.Update(0, func(state managedState) (managedState, error) {
		if state.Children == nil {
			state.Children = make(map[string]managedChild)
		}
		previous := state.Children[rec.childID]
		if previous.LastSequence > 0 && snapshot.Status == "unknown" {
			return state, nil
		}
		state.Children[rec.childID] = managedChild{Node: snapshot.Machine, Batch: rec.parentEventID, Name: snapshot.Name, Status: snapshot.Status, LastSequence: state.Children[rec.childID].LastSequence}
		return state, nil
	})
	h.markManaged()
	return err
}

func (h *Handler) managedChildren(parent string) []*subagentRec {
	if store, err := h.managedStore(parent, false); err == nil {
		state, _ := store.Get()
		h.subagents.mu.Lock()
		for id, child := range state.Children {
			if h.subagents.byChild[id] != nil {
				continue
			}
			if h.subagents.byChild == nil {
				h.subagents.byChild = make(map[string]*subagentRec)
			}
			h.subagents.byChild[id] = &subagentRec{childID: id, childNode: child.Node, parentID: parent, parentNode: h.env.EffectiveNodeID(), parentEventID: child.Batch, name: child.Name, status: child.Status, lastReportSequence: child.LastSequence}
		}
		h.subagents.mu.Unlock()
	}
	return h.subagents.children(parent)
}

// The terminal push is authoritative for a detached remote child. Match by
// stored relationship, never by display name, and ignore delayed duplicates.
func (h *Handler) recordManagedReport(q *acp.WakeConversationRequest) error {
	status := strings.TrimSpace(extractXMLSection(q.Text, "status"))
	if !subagentEnded(status) || q.SenderSequence == 0 {
		return nil
	}
	store, err := h.managedStore(q.ConversationId, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	saved, _, err := store.Update(0, func(state managedState) (managedState, error) {
		child, exists := state.Children[q.SenderConversationId]
		if !exists || child.LastSequence >= q.SenderSequence {
			return state, nil
		}
		child.LastSequence = q.SenderSequence
		child.Status = status
		state.Children[q.SenderConversationId] = child
		return state, nil
	})
	if err != nil || saved.Children[q.SenderConversationId].LastSequence != q.SenderSequence {
		return err
	}
	// Only publish the outcome after durable commit. Concurrent RPCs can return out of order.
	h.subagents.mu.Lock()
	defer h.subagents.mu.Unlock()
	rec := h.subagents.byChild[q.SenderConversationId]
	if rec != nil && rec.parentID == q.ConversationId && q.SenderSequence > rec.lastReportSequence {
		rec.lastReportSequence = q.SenderSequence
		rec.status = status
		rec.lastOutcome = subagentOutcome{status: status, report: extractXMLSection(q.Text, "report"), note: extractXMLSection(q.Text, "note")}
	}
	return nil
}
