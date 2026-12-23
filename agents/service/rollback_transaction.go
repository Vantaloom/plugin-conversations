package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"
	ac "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	tm "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/config"
	fh "vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
)

type coordinatorJournal struct {
	ID, Conversation, Timeline, Round, Phase string
	Nodes, Retained, Previous                []string
	Smart                                    bool
}

func (h *Handler) coordinatorPath(id string, pending bool) string {
	ext := ".json"
	if pending {
		ext = ".pending.json"
	}
	return filepath.Join(h.dataDir, "acp-host", "rollback", fh.Digest(id)+ext)
}
func (h *Handler) readCoordinator(id string, pending bool) (*coordinatorJournal, error) {
	raw, e := os.ReadFile(h.coordinatorPath(id, pending))
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var j coordinatorJournal
	if e = json.Unmarshal(raw, &j); e != nil {
		return nil, e
	}
	if j.Conversation != id || j.ID == "" {
		return nil, errors.New("invalid rollback journal")
	}
	return &j, nil
}
func (h *Handler) writeCoordinator(j *coordinatorJournal, pending bool) error {
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	return config.WriteFileAtomic(h.coordinatorPath(j.Conversation, pending), b, 0600)
}
func (h *Handler) dropPending(j *coordinatorJournal) error {
	err := os.Remove(h.coordinatorPath(j.Conversation, true))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
func (h *Handler) applyTransaction(parent context.Context, q *ac.RollbackContextRequest, p *conversationPlan) (*connect.Response[ac.RollbackContextResponse], error) {
	id := q.ConversationId
	old, e := h.readCoordinator(id, false)
	if e != nil {
		return nil, e
	}
	if prev, e := h.readCoordinator(id, true); e != nil || prev != nil {
		return nil, errors.New("unfinished rollback")
	}
	current, e := h.timeline(parent, id, "", "status", "", "", false)
	if e != nil {
		return nil, e
	}
	if current.TimelineDigest != p.timeline.TimelineDigest || fh.Digest(current.Conversation.WorkspaceRoots) != fh.Digest(p.timeline.Conversation.WorkspaceRoots) || fh.Digest(current.Conversation.RemoteWorkspaces) != fh.Digest(p.timeline.Conversation.RemoteWorkspaces) {
		return nil, errors.New("对话或工作区发生变化，请重新预览")
	}
	j := &coordinatorJournal{ID: p.report.OperationId, Round: q.RoundId, Conversation: id, Timeline: current.TimelineDigest, Phase: "applying", Smart: q.Action == "smart"}
	if old != nil {
		j.Previous = slices.Clone(old.Retained)
	}
	j.Retained = append(slices.Clone(j.Previous), p.dropped...)
	var affected uint32
	if j.Smart {
		for _, op := range p.operations {
			op.Choices = nil
		}
		for _, choice := range q.Choices {
			op := p.operations[choice.NodeId]
			if op == nil {
				return nil, errors.New("unknown node")
			}
			op.Choices = append(op.Choices, choice)
		}
		for _, n := range p.nodes {
			op := p.operations[n]
			op.CheckOnly = true
			h.rollbackProgress.Store(id, n)
			_, err := h.historyClient.ApplyFileRollback(node.WithTargetNode(parent, n), connect.NewRequest(&sf.ApplyFileRollbackRequest{Operation: op}))
			op.CheckOnly = false
			if err != nil {
				return nil, fmt.Errorf("%s · %w", n, err)
			}
		}
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if e = h.writeCoordinator(j, true); e != nil {
		return nil, e
	}
	h.rollbackPlans.Delete(id)
	// The browser may close during a restore. After this point the durable
	// transaction owns completion, with an explicit deadline and recovery path.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Minute)
	defer cancel()
	if j.Smart {
		for _, n := range p.nodes {
			j.Nodes = append(j.Nodes, n)
			if e = h.writeCoordinator(j, true); e != nil {
				return nil, h.compensate(ctx, j, e)
			}
			h.rollbackProgress.Store(id, n)
			reply, err := h.historyClient.ApplyFileRollback(node.WithTargetNode(ctx, n), connect.NewRequest(&sf.ApplyFileRollbackRequest{Operation: p.operations[n]}))
			if err != nil {
				return nil, h.compensate(ctx, j, fmt.Errorf("%s · %w", n, err))
			}
			affected += reply.Msg.GetReport().GetAffected()
		}
	}
	out, e := h.timeline(ctx, id, q.RoundId, "checkpoint", j.ID, j.Timeline, j.Smart)
	if e != nil {
		// A timed-out RPC can still have committed. Inspect its durable state before compensation.
		status, probeErr := h.timeline(ctx, id, "", "status", "", "", false)
		if probeErr != nil {
			return nil, errors.Join(e, probeErr)
		}
		if status.OperationId != j.ID {
			return nil, h.compensate(ctx, j, e)
		}
		if !status.CanRestore {
			return nil, e
		}
		out = status
	}
	j.Phase = "committed"
	j.Timeline = out.TimelineDigest
	if e = h.writeCoordinator(j, false); e != nil {
		return nil, e
	}
	if e = h.dropPending(j); e != nil {
		return nil, e
	}
	closed := false
	if !h.rollBackLiveSession(ctx, id, acp.SessionRollbackParams{
		RoundID:         q.RoundId,
		Inclusive:       true,
		RemainingRounds: len(p.kept),
		DroppedTurns:    len(p.dropped),
		KeptRoundIDs:    p.kept,
	}) {
		closed = h.restartAfterRollback(id)
	}
	r := &sf.FileRollbackReport{OperationId: j.ID, Phase: "committed", Affected: affected, Warnings: p.report.Warnings}
	if j.Smart {
		h.reloadTask(ctx, id, r)
	}
	return connect.NewResponse(&ac.RollbackContextResponse{Report: r, CanUndo: true, SessionClosed: closed, DroppedRounds: uint32(len(p.dropped)), DroppedEvents: out.DroppedEvents}), nil
}
func (h *Handler) reloadTask(ctx context.Context, id string, r *sf.FileRollbackReport) {
	if client, ok := h.taskMode.(interface {
		GetTaskMode(context.Context, *connect.Request[tm.GetTaskModeRequest]) (*connect.Response[tm.GetTaskModeResponse], error)
	}); ok {
		q := connect.NewRequest(&tm.GetTaskModeRequest{ConversationId: id})
		q.Header().Set("X-Vantaloom-Reload-Task", "1")
		if _, err := client.GetTaskMode(node.WithTargetNode(ctx, node.LocalID), q); err != nil {
			r.Warnings = append(r.Warnings, "任务状态刷新失败 · "+err.Error())
		}
	}
}
func (h *Handler) undoFiles(ctx context.Context, j *coordinatorJournal, check, partial bool) error {
	for i := len(j.Nodes) - 1; i >= 0; i-- {
		n := j.Nodes[i]
		if h.historyClient == nil {
			return errors.New("file history service disconnected")
		}
		local := node.WithTargetNode(ctx, n)
		h.rollbackProgress.Store(j.Conversation, n)
		if partial {
			r, e := h.historyClient.GetFileRollbackProgress(local, connect.NewRequest(&sf.GetFileRollbackProgressRequest{ConversationId: j.Conversation}))
			if e != nil {
				return fmt.Errorf("待核实 %s · %w", n, e)
			}
			if r.Msg.GetReport().GetOperationId() == "" && (r.Msg.GetReport().GetPhase() == "apply" || r.Msg.GetReport().GetPhase() == "undo" || r.Msg.GetReport().GetPhase() == "inspect" || r.Msg.GetReport().GetPhase() == "ledger") {
				return fmt.Errorf("%s · 节点仍在执行，稍后确认状态", n)
			}
			if r.Msg.GetReport().GetOperationId() != j.ID {
				continue
			}
		}
		_, e := h.historyClient.UndoFileRollback(local, connect.NewRequest(&sf.UndoFileRollbackRequest{Operation: &sf.FileRollbackOperation{ConversationId: j.Conversation, OperationId: j.ID, CheckOnly: check, Remote: n != node.LocalID}}))
		if e != nil {
			return fmt.Errorf("撤销 %s · %w", n, e)
		}
	}
	return nil
}
func (h *Handler) compensate(ctx context.Context, j *coordinatorJournal, cause error) error {
	if e := h.undoFiles(ctx, j, false, true); e != nil {
		return errors.Join(cause, e)
	}
	return errors.Join(cause, h.dropPending(j))
}
func (h *Handler) restoreTransaction(ctx context.Context, q *ac.RollbackContextRequest) (*connect.Response[ac.RollbackContextResponse], error) {
	id := q.ConversationId
	j, e := h.readCoordinator(id, true)
	if e != nil {
		return nil, e
	}
	recovery := j != nil
	if !recovery {
		j, e = h.readCoordinator(id, false)
		if e != nil {
			return nil, e
		}
	}
	out := &ac.RollbackContextResponse{Report: &sf.FileRollbackReport{Phase: "idle"}}
	if j == nil || j.Phase == "undone" {
		return connect.NewResponse(out), nil
	}
	status, e := h.timeline(ctx, id, "", "status", "", "", false)
	if e != nil {
		return nil, e
	}
	out.Report.OperationId = j.ID
	out.CanUndo = status.CanRestore && status.OperationId == j.ID
	if recovery {
		out.Report.Phase = "interrupted"
	}
	if q.Action == "status" {
		return connect.NewResponse(out), nil
	}
	if q.OperationId != j.ID || (!out.CanUndo && (!recovery || status.OperationId == j.ID)) {
		return nil, errors.New("无法撤销，对话已更改或撤销记录已过期")
	}
	if e = h.undoFiles(ctx, j, true, recovery); e != nil {
		return nil, e
	}
	j.Phase = "undoing"
	if e = h.writeCoordinator(j, true); e != nil {
		return nil, e
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
	defer cancel()
	if e = h.undoFiles(c, j, false, recovery); e != nil {
		return nil, e
	}
	if status.OperationId == j.ID {
		if _, e = h.timeline(c, id, "", "restore", j.ID, status.TimelineDigest, j.Smart); e != nil {
			return nil, e
		}
	}
	j.Phase = "undone"
	j.Retained = j.Previous
	if e = h.writeCoordinator(j, false); e != nil {
		return nil, e
	}
	if e = h.dropPending(j); e != nil {
		return nil, e
	}
	h.rollbackPlans.Delete(id)
	out.CanUndo = false
	out.SessionClosed = h.restartAfterRollback(id)
	out.Report.Phase = "undone"
	if j.Smart {
		h.reloadTask(c, id, out.Report)
	}
	return connect.NewResponse(out), nil
}
