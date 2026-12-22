package service

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

func (r *memConvRecorder) TruncateAfterRound(_ context.Context, req *connect.Request[conversationsv1.TruncateAfterRoundRequest]) (*connect.Response[conversationsv1.TruncateAfterRoundResponse], error) {
	r.mu.Lock()
	r.truncations = append(r.truncations, req.Msg.GetConversationId()+"@"+req.Msg.GetRoundId())
	r.mu.Unlock()
	return connect.NewResponse(&conversationsv1.TruncateAfterRoundResponse{}), nil
}

func fakeLiveSession(h *Handler, convID string, running bool) *managedACPSession {
	_, w := io.Pipe()
	s := &managedACPSession{host: h, conversationID: convID, stdinW: w, approvals: map[string]*pendingApproval{}}
	if running {
		s.activeTurn = &turnState{}
	}
	h.sessMu.Lock()
	h.sessions[convID] = s
	h.sessMu.Unlock()
	return s
}

func TestRollbackContextRefusesWhileRunning(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	fakeLiveSession(h, "c-run", true)
	_, err := h.RollbackContext(context.Background(), connect.NewRequest(&acphostv1.RollbackContextRequest{ConversationId: "c-run", RoundId: "r1", Inclusive: true}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("err = %v", err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.truncations) != 0 {
		t.Fatalf("truncated while running: %v", rec.truncations)
	}
}

func TestRollbackContextTruncatesAndDropsSession(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-idle", false)
	res, err := h.RollbackContext(context.Background(), connect.NewRequest(&acphostv1.RollbackContextRequest{ConversationId: "c-idle", RoundId: "r2", Inclusive: true}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Msg.GetSessionClosed() || !sess.superseded.Load() {
		t.Fatalf("session not dropped: %+v", res.Msg)
	}
	h.sessMu.Lock()
	_, still := h.sessions["c-idle"]
	h.sessMu.Unlock()
	if still {
		t.Fatal("session still registered")
	}
	rec.mu.Lock()
	truncations := append([]string(nil), rec.truncations...)
	rec.mu.Unlock()
	if len(truncations) != 1 || truncations[0] != "c-idle@r2" {
		t.Fatalf("truncations = %v", truncations)
	}

	// No live session: still truncates, nothing to close.
	res2, err := h.RollbackContext(context.Background(), connect.NewRequest(&acphostv1.RollbackContextRequest{ConversationId: "c-none", RoundId: "r1"}))
	if err != nil || res2.Msg.GetSessionClosed() {
		t.Fatalf("no-session rollback = %+v, %v", res2, err)
	}
}

func TestRollbackContextUsesNativeSessionRollback(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()

	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	hostPeer := acp.NewPeer(a2cR, c2aW)
	agentPeer := acp.NewPeer(c2aR, a2cW)

	var gotParams acp.SessionRollbackParams
	agentPeer.Handle(acp.MethodSessionRollback, func(_ context.Context, raw json.RawMessage) (any, error) {
		if err := json.Unmarshal(raw, &gotParams); err != nil {
			return nil, err
		}
		return acp.SessionRollbackResult{Handled: true}, nil
	})
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	go func() { _ = hostPeer.Serve(serveCtx) }()
	go func() { _ = agentPeer.Serve(serveCtx) }()

	sess := fakeLiveSession(h, "c-native", false)
	sess.peer = hostPeer
	sess.acpSessionID = "sess-1"
	sess.agentCaps = &acp.AgentCapabilities{
		SessionCapabilities: map[string]any{"rollback": map[string]any{}},
	}

	res, err := h.RollbackContext(context.Background(), connect.NewRequest(&acphostv1.RollbackContextRequest{
		ConversationId: "c-native",
		RoundId:        "r2",
		Inclusive:      true,
	}))
	if err != nil {
		t.Fatalf("RollbackContext: %v", err)
	}
	if res.Msg.GetSessionClosed() {
		t.Fatal("expected live session to stay open after native rollback")
	}
	if gotParams.SessionID != "sess-1" || gotParams.RoundID != "r2" || !gotParams.Inclusive {
		t.Fatalf("unexpected native rollback params: %+v", gotParams)
	}
	h.sessMu.Lock()
	_, still := h.sessions["c-native"]
	h.sessMu.Unlock()
	if !still {
		t.Fatal("expected native-rolled-back session to remain registered")
	}
}
