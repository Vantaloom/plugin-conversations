package service

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// The stop button stops a running compaction: the agent's compaction call is cancelled, the 「压缩中」 row ends as
// stopped (not failed, not left spinning), nothing was compacted and the conversation is free again.
func TestStopButtonStopsACompaction(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess := fakeLiveSession(h, "c-cmp", false)
	sess.acpSessionID = "s-1"
	hostIn, agentOut := io.Pipe()
	agentIn, hostOut := io.Pipe()
	sess.peer = acp.NewPeer(hostIn, hostOut)
	agent := acp.NewPeer(agentIn, agentOut)
	agentCancelled := make(chan struct{})
	agent.Handle(acp.MethodSessionCompact, func(reqCtx context.Context, _ json.RawMessage) (any, error) {
		sess.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "context_compaction", Status: "in_progress", Title: "正在压缩上下文…"})
		<-reqCtx.Done() // the host's $/cancel_request
		close(agentCancelled)
		return acp.SessionCompactResult{Compacted: false}, nil
	})
	go func() { _ = sess.peer.Serve(ctx) }()
	go func() { _ = agent.Serve(ctx) }()

	type result struct {
		res *connect.Response[acphostv1.CompactSessionResponse]
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := h.CompactSession(ctx, connect.NewRequest(&acphostv1.CompactSessionRequest{ConversationId: "c-cmp", RuntimeId: "claude-code"}))
		done <- result{res, err}
	}()
	for !h.conversationBusy("c-cmp") {
		time.Sleep(5 * time.Millisecond)
	}
	for {
		sess.mu.Lock()
		opened := sess.activeCompactEventID != ""
		sess.mu.Unlock()
		if opened {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	cRes, err := h.CancelTurn(ctx, connect.NewRequest(&acphostv1.CancelTurnRequest{ConversationId: "c-cmp"}))
	if err != nil || !cRes.Msg.GetCancelled() {
		t.Fatalf("stop during a compaction = %+v, %v; want cancelled", cRes, err)
	}
	r := <-done
	if r.err != nil || r.res.Msg.GetCompacted() {
		t.Fatalf("compaction after the stop = %+v, %v; want not compacted, no error", r.res, r.err)
	}
	select {
	case <-agentCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the agent's compaction was not cancelled")
	}
	if h.conversationBusy("c-cmp") {
		t.Fatal("the conversation must be free after the stop")
	}
	var row bool
	for _, ev := range rec.snapshotEvents("c-cmp") {
		if ev.GetKind() == "compression" {
			row = true
			if ev.GetStatus() != "done" || ev.GetToolPhase() != toolPhaseStopped || ev.GetIsStreaming() {
				t.Fatalf("compaction row = status %q phase %q streaming %v; want stopped", ev.GetStatus(), ev.GetToolPhase(), ev.GetIsStreaming())
			}
		}
	}
	if !row {
		t.Fatal("no compaction row")
	}
}

// Regression test (L82): a completed native `session/compact` must return cleanly without mutex self-deadlock,
// clear `injectedContext` fingerprints so active turn-context blocks (e.g. `<vantaloom_task_mode>`) re-inject on the
// next turn, and clear the conversation running flag immediately.
func TestCompactSessionCompletesClearsInjectedTurnContextAndExitsRunning(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess := fakeLiveSession(h, "c-cmp-done", false)
	sess.acpSessionID = "s-done"
	sess.mu.Lock()
	sess.injectedContext = map[string]string{
		"task-mode": "fp-before-compact",
		"rules":     "fp-rules",
	}
	sess.lastContextUsed = 12000
	sess.lastContextWindow = 128000
	sess.mu.Unlock()

	hostIn, agentOut := io.Pipe()
	agentIn, hostOut := io.Pipe()
	sess.peer = acp.NewPeer(hostIn, hostOut)
	agent := acp.NewPeer(agentIn, agentOut)
	agent.Handle(acp.MethodSessionCompact, func(_ context.Context, _ json.RawMessage) (any, error) {
		sess.handleSessionUpdate(acp.NormalizedUpdate{
			UpdateKind: "context_compaction",
			Status:     "in_progress",
			Title:      "正在压缩上下文…",
		})
		sess.handleSessionUpdate(acp.NormalizedUpdate{
			UpdateKind: "context_compaction",
			Status:     "completed",
			Title:      "上下文已压缩",
			Meta:       map[string]any{"preTokens": float64(12000), "postTokens": float64(2400)},
		})
		return acp.SessionCompactResult{
			Compacted:           true,
			PreTokens:           12000,
			PostTokens:          2400,
			ContextWindowTokens: 128000,
			SummaryMessage:      "12,000 → 2,400 tokens",
		}, nil
	})
	go func() { _ = sess.peer.Serve(ctx) }()
	go func() { _ = agent.Serve(ctx) }()

	res, err := h.CompactSession(ctx, connect.NewRequest(&acphostv1.CompactSessionRequest{
		ConversationId: "c-cmp-done",
		RuntimeId:      "vantaloom",
	}))
	if err != nil {
		t.Fatalf("CompactSession returned error: %v", err)
	}
	if !res.Msg.GetCompacted() || res.Msg.GetPostTokens() != 2400 {
		t.Fatalf("unexpected CompactSession response: %+v", res.Msg)
	}
	if h.conversationBusy("c-cmp-done") {
		t.Fatal("conversation must not stay busy after compaction completes")
	}
	sess.mu.Lock()
	remInjected := len(sess.injectedContext)
	sess.mu.Unlock()
	if remInjected != 0 {
		t.Fatalf("expected injectedContext to be cleared after compaction, got %d entries", remInjected)
	}
	var doneRow bool
	for _, ev := range rec.snapshotEvents("c-cmp-done") {
		if ev.GetKind() == "compression" && ev.GetStatus() == "done" && !ev.GetIsStreaming() {
			doneRow = true
		}
	}
	if !doneRow {
		t.Fatal("expected completed non-streaming compression row")
	}
}

func TestBusyCompactionHasRetryReason(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "busy", false)
	sess.compacting = true
	_, err := h.CompactSession(t.Context(), connect.NewRequest(&acphostv1.CompactSessionRequest{ConversationId: "busy"}))
	e, ok := err.(*connect.Error)
	if !ok || e.Code() != connect.CodeFailedPrecondition || e.Meta().Get("Vantaloom-Compaction-Reason") != "session-busy" {
		t.Fatalf("missing session-busy reason: %v", err)
	}
}

func TestGuardianSkipsMeasurementAlreadyCompactedByRuntime(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "native", false)
	sess.guardianCompactedAt = 2000
	sess.compacting = true
	for _, tc := range []struct {
		when    string
		already bool
	}{
		{"1000", true}, {"2000", true}, {"2001", false}, {"", false}, {"invalid", false},
	} {
		request := connect.NewRequest(&acphostv1.CompactSessionRequest{ConversationId: "native"})
		if tc.when != "" {
			request.Header().Set("Vantaloom-Usage-Measured-At", tc.when)
		}
		response, err := h.CompactSession(t.Context(), request)
		if tc.already {
			if err != nil || !response.Msg.GetCompacted() || response.Msg.GetPostTokens() != 0 {
				t.Fatalf("stale measurement %s: %v %v", tc.when, response, err)
			}
		} else if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("new/manual request %s was lost", tc.when)
		}
	}
}
