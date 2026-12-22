package service

import (
	"context"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// The stop button stops a running compaction too (Claude Code: Esc during /compact → "Compaction canceled."). The
// compaction call is cancelled (the agent gets `session/cancel` and the request's `$/cancel_request`), the 「压缩中」
// row ends as stopped (status done, tool phase "stopped" — nothing failed), the context stays what it was, and the
// user's stop holds the inbox like any stop.

// stopCompaction cancels the session's running compaction; false when none runs.
func (s *managedACPSession) stopCompaction() bool {
	s.mu.Lock()
	stop := s.stopCompact
	sid := s.acpSessionID
	running := s.compacting && stop != nil
	s.mu.Unlock()
	if !running {
		return false
	}
	if sid != "" && s.peer != nil {
		_ = s.peer.Notify(acp.MethodSessionCancel, acp.SessionCancelParams{SessionID: sid})
	}
	stop()
	return true
}

// stoppedByUser: the compaction's own context was cancelled (the stop button) while the request itself goes on.
func stoppedByUser(requestCtx, compactCtx context.Context) bool {
	return compactCtx.Err() != nil && requestCtx.Err() == nil
}

// compactionStopped closes the compaction row (the one the agent opened, or evID for a host-run compaction) as
// stopped and answers the request: nothing was compacted.
func (h *Handler) compactionStopped(sess *managedACPSession, convID, evID string, preTokens uint64) *connect.Response[acphostv1.CompactSessionResponse] {
	sess.compactEventMu.Lock()
	defer sess.compactEventMu.Unlock()
	var started time.Time
	sess.mu.Lock()
	if evID == "" {
		evID, started = sess.activeCompactEventID, sess.activeCompactStartedAt
		sess.activeCompactEventID = ""
		sess.activeCompactStartedAt = time.Time{}
	}
	sess.mu.Unlock()
	if evID != "" {
		h.patchConvEvent(stoppedCompactionPatch(convID, evID, started))
	}
	return connect.NewResponse(&acphostv1.CompactSessionResponse{ConversationId: convID, Compacted: false, PreTokens: preTokens})
}

func stoppedCompactionPatch(convID, evID string, started time.Time) *conversationsv1.PatchConversationEventRequest {
	title := "压缩已停止"
	status := "done"
	phase := toolPhaseStopped
	streaming := false
	patch := &conversationsv1.PatchConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		EventId:        evID,
		Title:          &title,
		Status:         &status,
		ToolPhase:      &phase,
		IsStreaming:    &streaming,
		FinalFlush:     true,
	}
	if !started.IsZero() {
		d := uint64(time.Since(started).Milliseconds())
		patch.DurationMs = &d
	}
	return patch
}
