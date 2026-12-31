package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const (
	subagentRunning  = "running"
	subagentWaiting  = "waiting"
	subagentFinished = "finished"
	subagentFailed   = "failed"
	subagentStopped  = "stopped"
)

func subagentEnded(status string) bool {
	return status == subagentFinished || status == subagentFailed || status == subagentStopped
}

type subagentOutcome struct {
	status string
	report string
	note   string
}

type turnReply struct {
	roundID string
	text    string
}

type subagentRec struct {
	childID, childNode, parentID, parentNode, parentEventID, name string

	status             string
	finishCalled       bool
	finishResult       string
	lastOutcome        subagentOutcome
	stopNote           string
	stoppedByCaller    bool
	lastReportSequence uint64
	waiter             chan subagentOutcome
	remoteWatchCancel  context.CancelFunc
}

type subagentRegistry struct {
	mu      sync.Mutex
	byChild map[string]*subagentRec
}

func (r *subagentRegistry) get(childID string) *subagentRec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byChild[childID]
}

func (r *subagentRegistry) put(rec *subagentRec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byChild == nil {
		r.byChild = map[string]*subagentRec{}
	}
	r.byChild[rec.childID] = rec
}

func (r *subagentRegistry) children(parentID string) []*subagentRec {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*subagentRec
	for _, rec := range r.byChild {
		if rec.parentID == parentID {
			out = append(out, rec)
		}
	}
	return out
}

func (h *Handler) setSubagentStatus(childID, status string) {
	h.setSubagentStatusOnNode("local", childID, status)
}

func (h *Handler) setSubagentStatusOnNode(targetNode, childID, status string) {
	if h.convClient == nil {
		return
	}
	selfID := h.env.EffectiveNodeID()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	metaNode := "local"
	if strings.TrimSpace(targetNode) != "" && !node.IsLocal(targetNode, selfID) {
		metaNode = node.NormalizeID(targetNode)
		ctx = node.WithTargetNode(ctx, metaNode)
	}
	_, _ = h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: metaNode},
		ConversationId: childID,
		SubagentStatus: &status,
	}))
}

func (h *Handler) transition(rec *subagentRec, status string) {
	h.subagents.mu.Lock()
	changed := rec.status != status
	rec.status = status
	if status == subagentRunning {
		rec.lastOutcome = subagentOutcome{}
	}
	childNode := rec.childNode
	h.subagents.mu.Unlock()
	if changed {
		if err := h.rememberChild(rec); err != nil {
			log.Print("[acp-host] cannot persist child status")
		}
		h.markManaged()
		h.setSubagentStatusOnNode(childNode, rec.childID, status)
	}
}

func (h *Handler) ensureSubagentRec(ctx context.Context, convID string) *subagentRec {
	if rec := h.subagents.get(convID); rec != nil {
		return rec
	}
	if h.convClient == nil || !inboxEligible(convID) {
		return nil
	}
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"}, ConversationId: convID,
	}))
	if err != nil {
		return nil
	}
	c := res.Msg.GetConversation()
	if strings.TrimSpace(c.GetParentConversationId()) == "" || c.GetReadOnly() {
		return nil
	}
	rec := &subagentRec{
		childID:       convID,
		childNode:     h.env.EffectiveNodeID(),
		parentID:      c.GetParentConversationId(),
		parentNode:    strings.TrimSpace(c.GetParentNodeId()),
		parentEventID: c.GetParentEventId(),
		name:          c.GetTitle(),
		status:        c.GetSubagentStatus(),
	}
	if rec.status == "" {
		rec.status = subagentStopped
	}
	h.subagents.mu.Lock()
	if existing := h.subagents.byChild[convID]; existing != nil {
		h.subagents.mu.Unlock()
		return existing
	}
	if h.subagents.byChild == nil {
		h.subagents.byChild = map[string]*subagentRec{}
	}
	h.subagents.byChild[convID] = rec
	h.subagents.mu.Unlock()
	return rec
}

func (h *Handler) subagentTurnStarted(convID string) {
	h.disarmWatchdog(convID)
	rec := h.subagents.get(convID)
	if rec == nil {
		return
	}
	h.transition(rec, subagentRunning)
}

func (h *Handler) subagentTurnContinues(convID string) {
	rec := h.subagents.get(convID)
	if rec == nil {
		return
	}
	h.subagents.mu.Lock()
	finished, result := rec.finishCalled, rec.finishResult
	rec.finishCalled, rec.finishResult = false, ""
	h.subagents.mu.Unlock()
	if finished {
		h.deliverSubagentEnd(rec, subagentOutcome{status: subagentFinished, report: result}, false)
		h.transition(rec, subagentRunning)
	}
}

func (h *Handler) subagentTurnEnded(convID string, turnErr error, cancelled bool, lastReply string) {
	rec := h.subagents.get(convID)
	if rec == nil {
		return
	}
	h.subagents.mu.Lock()
	if subagentEnded(rec.status) {
		h.subagents.mu.Unlock()
		return
	}
	finished, result := rec.finishCalled, rec.finishResult
	rec.finishCalled, rec.finishResult = false, ""
	stopNote := rec.stopNote
	rec.stopNote = ""
	h.subagents.mu.Unlock()

	switch {
	case finished:
		h.endSubagent(rec, subagentOutcome{status: subagentFinished, report: result})
	case cancelled:
		if stopNote == "" {
			stopNote = "Stopped by the user."
		}
		h.endSubagent(rec, subagentOutcome{status: subagentStopped, report: lastReply, note: stopNote})
	case turnErr != nil:
		h.endSubagent(rec, subagentOutcome{status: subagentFailed, report: lastReply, note: "Error: " + turnErr.Error()})
	default:
		pending := h.pendingWakeSources(convID)
		if len(pending) > 0 {
			h.transition(rec, subagentWaiting)
			h.armWatchdog(convID, pending)
			return
		}
		h.endSubagent(rec, subagentOutcome{
			status: subagentFinished, report: lastReply,
			note: "It ended without calling finish_subagent and with nothing left to wait for; its last reply is taken as the report.",
		})
	}
}

func (h *Handler) callerTurnEnded(convID string) {
	if h.subagents.get(convID) != nil {
		return
	}
	var running []string
	for _, rec := range h.subagents.children(convID) {
		h.subagents.mu.Lock()
		st, bg, name := rec.status, rec.waiter == nil, rec.name
		h.subagents.mu.Unlock()
		if bg && (st == subagentRunning || st == subagentWaiting) {
			running = append(running, fmt.Sprintf("sub-agent %q (%s)", name, st))
		}
	}
	if len(running) > 0 {
		h.armWatchdog(convID, running)
	}
}

func (h *Handler) subagentConversationClosing(convID string) {
	if rec := h.ensureSubagentRec(context.Background(), convID); rec != nil {
		h.subagents.mu.Lock()
		ended := subagentEnded(rec.status)
		h.subagents.mu.Unlock()
		if !ended {
			h.endSubagent(rec, subagentOutcome{status: subagentStopped, note: "Its conversation was deleted by the user."})
		}
	}
	h.disarmWatchdog(convID)
	for _, child := range h.subagents.children(convID) {
		_ = h.stopSubagent(child, "Its caller's conversation was deleted.")
	}
}

func (h *Handler) callerTurnCancelled(convID string) {
	h.disarmWatchdog(convID)
	for _, rec := range h.subagents.children(convID) {
		h.subagents.mu.Lock()
		foreground, ended := rec.waiter != nil, subagentEnded(rec.status)
		h.subagents.mu.Unlock()
		if foreground && !ended {
			_ = h.stopSubagent(rec, "Its caller was stopped.")
		}
	}
}

func (h *Handler) stopSubagent(rec *subagentRec, note string) error {
	selfID := h.env.EffectiveNodeID()
	h.subagents.mu.Lock()
	status := rec.status
	childNode := rec.childNode
	remote := childNode != "" && !node.IsLocal(childNode, selfID)
	if !remote && !subagentEnded(status) {
		rec.stoppedByCaller = true
	}
	h.subagents.mu.Unlock()
	if subagentEnded(status) {
		return nil
	}
	if remote {
		rHost := h.remoteHostFor(childNode)
		if rHost == nil {
			return fmt.Errorf("remote host unavailable for %s", childNode)
		}
		cCtx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), childNode), 5*time.Second)
		reply, cancelErr := rHost.CancelTurn(cCtx, connect.NewRequest(&acphostv1.CancelTurnRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: childNode},
			ConversationId: rec.childID,
		}))
		cancel()
		if cancelErr != nil {
			return cancelErr
		}
		h.subagents.mu.Lock()
		if subagentEnded(rec.status) {
			h.subagents.mu.Unlock()
			return nil
		}
		if !reply.Msg.GetCancelled() && status != subagentWaiting {
			h.subagents.mu.Unlock()
			return errors.New("remote cancellation unconfirmed")
		}
		rec.stoppedByCaller = true
		h.subagents.mu.Unlock()
		h.endSubagent(rec, subagentOutcome{status: subagentStopped, note: note})
		return nil
	}
	if status == subagentWaiting || !h.conversationBusy(rec.childID) {
		h.endSubagent(rec, subagentOutcome{status: subagentStopped, note: note})
		return nil
	}
	h.subagents.mu.Lock()
	rec.stopNote = note
	h.subagents.mu.Unlock()
	_, err := h.CancelTurn(context.Background(), connect.NewRequest(&acphostv1.CancelTurnRequest{ConversationId: rec.childID}))
	return err
}

func (h *Handler) killBackgroundCommands(convID string) []string {
	if h.procClient == nil {
		return nil
	}
	meta := &commonv1.CommandMeta{TargetNodeId: "local"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := h.procClient.ListAgentProcesses(ctx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{Meta: meta, ConversationId: convID}))
	if err != nil {
		return nil
	}
	var killed []string
	for _, p := range res.Msg.GetProcesses() {
		if !p.GetRunning() || !p.GetBackground() {
			continue
		}
		if _, err := h.procClient.KillAgentProcess(ctx, connect.NewRequest(&agentprocessesv1.KillAgentProcessRequest{
			Meta: meta, ConversationId: convID, ShellId: p.GetShellId(),
		})); err == nil {
			killed = append(killed, fmt.Sprintf("%s (%s)", p.GetShellId(), firstNonBlank(p.GetPurpose(), p.GetCommand())))
		}
	}
	return killed
}

func (h *Handler) endSubagent(rec *subagentRec, out subagentOutcome) {
	selfID := h.env.EffectiveNodeID()
	h.subagents.mu.Lock()
	if rec.remoteWatchCancel != nil {
		rec.remoteWatchCancel()
		rec.remoteWatchCancel = nil
	}
	childNode := rec.childNode
	rec.lastOutcome = out
	byCaller := rec.stoppedByCaller
	rec.stoppedByCaller = false
	h.subagents.mu.Unlock()

	isRemoteChild := childNode != "" && !node.IsLocal(childNode, selfID)
	if !isRemoteChild {
		h.disarmWatchdog(rec.childID)
		h.holdWakes(rec.childID)
		if killed := h.killBackgroundCommands(rec.childID); len(killed) > 0 {
			note := "Its background commands were stopped with it: " + strings.Join(killed, "; ") + "."
			out.note = strings.TrimSpace(out.note + " " + note)
		}
	}
	h.transition(rec, out.status)
	h.deliverSubagentEnd(rec, out, byCaller)
	if !isRemoteChild {
		go h.dropSession(rec.childID)
	}
}

func (h *Handler) deliverSubagentEnd(rec *subagentRec, out subagentOutcome, byCaller bool) {
	h.subagents.mu.Lock()
	waiter := rec.waiter
	rec.waiter = nil
	parentNode := rec.parentNode
	h.subagents.mu.Unlock()
	if waiter != nil {
		waiter <- out
		return
	}
	if byCaller {
		return
	}
	if _, err := h.trackedMail(rec.childID, parentNode, rec.parentID, "subagent-report", rec.name, subagentNotification(rec.name, out)); err != nil {
		log.Print("[acp-host] subagent report delivery unconfirmed")
	}
}

func subagentNotification(name string, out subagentOutcome) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<subagent-notification>\n<name>%s</name>\n<status>%s</status>\n", name, out.status)
	if r := strings.TrimSpace(out.report); r != "" {
		fmt.Fprintf(&b, "<report>\n%s\n</report>\n", r)
	}
	if n := strings.TrimSpace(out.note); n != "" {
		fmt.Fprintf(&b, "<note>%s</note>\n", n)
	}
	b.WriteString("</subagent-notification>")
	switch out.status {
	case subagentFailed:
		fmt.Fprintf(&b, "\nResume it with send_message (to: %q) if you still need it, or carry on without it.", name)
	case subagentFinished:
		fmt.Fprintf(&b, "\nIt has ended; message it (send_message to %q) only if you need more from it.", name)
	}
	return b.String()
}

func (h *Handler) mailAgent(convID, source, from, text string) (string, error) {
	return h.mailAgentOnNode("", convID, source, from, text)
}

func (h *Handler) mailAgentOnNode(targetNode, convID, source, from, text string) (string, error) {
	return h.sendMail(targetNode, convID, source, from, text, "", "", 0)
}

func (h *Handler) sendMail(targetNode, convID, source, from, text, id, sender string, sequence uint64) (string, error) {
	selfID := h.env.EffectiveNodeID()
	if strings.TrimSpace(targetNode) == "" || node.IsLocal(targetNode, selfID) {
		res, err := h.WakeConversation(context.Background(), connect.NewRequest(&acphostv1.WakeConversationRequest{MessageId: id, SenderConversationId: sender, SenderSequence: sequence,
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
			Source:         source,
			SourceLabel:    from,
			Text:           text,
		}))
		if err != nil {
			return "", err
		}
		return res.Msg.GetDelivery(), nil
	}
	cleanNode := node.NormalizeID(targetNode)
	rHost := h.remoteHostFor(cleanNode)
	if rHost == nil {
		return "", fmt.Errorf("remote acp-host unavailable for machine %q", cleanNode)
	}
	ctx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), cleanNode), 10*time.Second)
	defer cancel()
	res, err := rHost.WakeConversation(ctx, connect.NewRequest(&acphostv1.WakeConversationRequest{MessageId: id, SenderConversationId: sender, SenderSequence: sequence,
		Meta:           &commonv1.CommandMeta{TargetNodeId: cleanNode},
		ConversationId: convID,
		Source:         source,
		SourceLabel:    from,
		Text:           text,
	}))
	if err != nil {
		return "", err
	}
	return res.Msg.GetDelivery(), nil
}
