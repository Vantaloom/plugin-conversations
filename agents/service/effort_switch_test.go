package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

type effortTrackStore struct {
	inboxConvStore

	effMu         sync.Mutex
	activeEfforts map[string]string
}

func (s *effortTrackStore) UpdateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateConversationRequest],
) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	if req.Msg.ActiveEffort != nil {
		s.effMu.Lock()
		if s.activeEfforts == nil {
			s.activeEfforts = map[string]string{}
		}
		s.activeEfforts[req.Msg.GetConversationId()] = req.Msg.GetActiveEffort()
		s.effMu.Unlock()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{
		Conversation: &conversationsv1.ConversationItem{Id: req.Msg.GetConversationId()},
	}), nil
}

func effortTrackHandler(t *testing.T, store *effortTrackStore) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h, err := NewHandler(t.TempDir(), Options{ConvClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func (s *effortTrackStore) activeEffortOf(convID string) string {
	s.effMu.Lock()
	defer s.effMu.Unlock()
	return s.activeEfforts[convID]
}

type fakeEffortAgent struct {
	mu      sync.Mutex
	calls   []string
	deferOn string
}

func attachFakeEffortAgent(
	t *testing.T,
	sess *managedACPSession,
	midTurnCapable bool,
	deferOn string,
) *fakeEffortAgent {
	t.Helper()
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	hostPeer := acp.NewPeer(hostIn, hostOut)
	agentPeer := acp.NewPeer(agentIn, agentOut)

	fa := &fakeEffortAgent{deferOn: deferOn}
	agentPeer.Handle(acp.MethodSessionSetConfig, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionSetConfigOptionParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		val, _ := p.Value.(string)
		fa.mu.Lock()
		fa.calls = append(fa.calls, p.ConfigID+"="+val)
		deferVal := fa.deferOn
		fa.mu.Unlock()
		if deferVal != "" && val == deferVal {
			return nil, &acp.RPCError{Code: acp.CodeEffortDeferredToNextTurn, Message: "deferred to turn boundary"}
		}
		return map[string]any{}, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = agentIn.Close()
		_ = hostOut.Close()
		_ = hostIn.Close()
		_ = agentOut.Close()
	})
	go func() { _ = hostPeer.Serve(ctx) }()
	go func() { _ = agentPeer.Serve(ctx) }()

	sess.peer = hostPeer
	sess.acpSessionID = "s1"
	sess.agentCaps = &acp.AgentCapabilities{
		Meta: acp.WithEffortCapabilities(nil, "effort", midTurnCapable),
	}
	return fa
}

func (fa *fakeEffortAgent) snapshotCalls() []string {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	return slices.Clone(fa.calls)
}

// L92 matrix: mid-turn user interjection switches effort immediately on mid-turn-capable agents, ignores empty polls
// and background notices, and atomically rolls back if `_vantaloom/inbox/return` hands the undelivered take back.
func TestL92MidTurnUserInterjectionSwitchesEffortAndRollsBackOnReturn(t *testing.T) {
	store := &effortTrackStore{}
	h := effortTrackHandler(t, store)
	sess := fakeLiveSession(h, "c1", true)
	sess.activeTurn.roundID = "r1"
	sess.setAppliedEffort("medium")
	sess.noteTurnModelApplied("ch1::m1")
	store.activeEfforts = map[string]string{"c1": "medium"}
	h.inbox.lastReq["c1"] = &acphostv1.StartTurnRequest{
		ConversationId: "c1",
		RuntimeId:      "vantaloom",
		ModelId:        "ch1::m1",
		ModeId:         "acceptEdits",
		Effort:         "medium",
	}
	agent := attachFakeEffortAgent(t, sess, true, "")
	ctx := context.Background()

	// User preselects "high" while the turn runs (SetNextTurnSettings).
	if _, err := h.SetNextTurnSettings(ctx, connect.NewRequest(&acphostv1.SetNextTurnSettingsRequest{
		ConversationId: "c1", ModelId: "ch1::m1", ModeId: "acceptEdits", Effort: "high",
	})); err != nil {
		t.Fatal(err)
	}

	// 1. Empty `_vantaloom/inbox/take` poll MUST NOT switch effort early.
	rawTake, _ := json.Marshal(acp.InboxTakeParams{SessionID: "s1", Moment: "step"})
	if _, err := sess.handleInboxTake(ctx, rawTake); err != nil {
		t.Fatal(err)
	}
	if len(agent.snapshotCalls()) != 0 || store.activeEffortOf("c1") != "medium" {
		t.Fatalf("empty inbox poll must not switch effort: calls=%v active=%q", agent.snapshotCalls(), store.activeEffortOf("c1"))
	}

	// 2. Background notice mid-turn MUST NOT switch effort (only user interjections do mid-turn; notices switch on idle wake).
	store.mu.Lock()
	store.queued = []*conversationsv1.QueuedPromptItem{{Id: "n1", Kind: inboxKindNotice, Source: "background-process", Content: "build ok"}}
	store.mu.Unlock()
	if _, err := sess.handleInboxTake(ctx, rawTake); err != nil {
		t.Fatal(err)
	}
	if len(agent.snapshotCalls()) != 0 || store.activeEffortOf("c1") != "medium" {
		t.Fatalf("mid-turn background notice must not switch effort: calls=%v active=%q", agent.snapshotCalls(), store.activeEffortOf("c1"))
	}

	// 3. User interjection arrives -> `_vantaloom/inbox/take` switches effort to "high", spends nextTurn, records activeEffort="high".
	store.mu.Lock()
	store.queued = []*conversationsv1.QueuedPromptItem{{Id: "u1", Kind: inboxKindInterjection, Content: "also check edge cases"}}
	store.mu.Unlock()
	out, err := sess.handleInboxTake(ctx, rawTake)
	if err != nil {
		t.Fatal(err)
	}
	took := out.(acp.InboxTakeResult)
	if !slices.Equal(agent.snapshotCalls(), []string{"effort=high"}) {
		t.Fatalf("expected effort=high on interjection take, got %v", agent.snapshotCalls())
	}
	if sess.currentAppliedEffort() != "high" || store.activeEffortOf("c1") != "high" {
		t.Fatalf("applied=%q active=%q, want high", sess.currentAppliedEffort(), store.activeEffortOf("c1"))
	}
	if _, pending := h.nextTurn.peek("c1"); pending {
		t.Fatal("nextTurn should be cleared once effort switched and model/mode matched")
	}

	// 4. If the agent could not deliver the steered message (`_vantaloom/inbox/return`), effort and pending state roll back!
	rawRet, _ := json.Marshal(acp.InboxReturnParams{SessionID: "s1", TakeID: took.TakeID, Reason: "turn just ended"})
	if _, err := sess.handleInboxReturn(ctx, rawRet); err != nil {
		t.Fatal(err)
	}
	if sess.currentAppliedEffort() != "medium" || store.activeEffortOf("c1") != "medium" {
		t.Fatalf("after return rollback: applied=%q active=%q, want medium", sess.currentAppliedEffort(), store.activeEffortOf("c1"))
	}
	if pend, ok := h.nextTurn.peek("c1"); !ok || pend.effort != "high" {
		t.Fatalf("after return rollback: nextTurn = %+v (ok=%v), want pending high", pend, ok)
	}
}

// L92 matrix: agents without mid-turn effort support (Codex `turn/steer`) or dynamically deferring (`CodeEffortDeferredToNextTurn`,
// e.g. Claude `max` mid-turn) truthfully keep `pending_effort` until the next turn boundary, and reverting `A -> B -> A` sends nothing.
func TestL92DeferredMidTurnEffortAndRevertAndResetToDefault(t *testing.T) {
	store := &effortTrackStore{activeEfforts: map[string]string{"c1": "low"}}
	h := effortTrackHandler(t, store)
	sess := fakeLiveSession(h, "c1", true)
	sess.activeTurn.roundID = "r1"
	sess.setAppliedEffort("low")
	sess.noteTurnModelApplied("ch1::m1")
	h.inbox.lastReq["c1"] = &acphostv1.StartTurnRequest{
		ConversationId: "c1", RuntimeId: "codex", ModelId: "ch1::m1", ModeId: "acceptEdits", Effort: "low",
	}
	// midTurnCapable = false (Codex)
	agent := attachFakeEffortAgent(t, sess, false, "")
	ctx := context.Background()

	_, _ = h.SetNextTurnSettings(ctx, connect.NewRequest(&acphostv1.SetNextTurnSettingsRequest{
		ConversationId: "c1", ModelId: "ch1::m1", ModeId: "acceptEdits", Effort: "xhigh",
	}))
	store.mu.Lock()
	store.queued = []*conversationsv1.QueuedPromptItem{{Id: "u1", Kind: inboxKindInterjection, Content: "keep going"}}
	store.mu.Unlock()
	rawTake, _ := json.Marshal(acp.InboxTakeParams{SessionID: "s1", Moment: "step"})
	if _, err := sess.handleInboxTake(ctx, rawTake); err != nil {
		t.Fatal(err)
	}
	if len(agent.snapshotCalls()) != 0 || store.activeEffortOf("c1") != "low" {
		t.Fatalf("Codex mid-turn interjection must not pretend effort switched: calls=%v active=%q", agent.snapshotCalls(), store.activeEffortOf("c1"))
	}
	if pend, ok := h.nextTurn.peek("c1"); !ok || pend.effort != "xhigh" {
		t.Fatalf("pending xhigh must remain for next turn: %+v (ok=%v)", pend, ok)
	}

	// Next turn boundary (e.g. WakeConversation / turnTemplate -> applyTurnEffort) applies xhigh;
	// then reverting xhigh -> high -> xhigh does 0 RPCs; then resetting to "default" sends "default"!
	tpl, err := h.turnTemplate("c1")
	if err != nil || tpl.GetEffort() != "xhigh" {
		t.Fatalf("turnTemplate effort = %q (err=%v), want xhigh", tpl.GetEffort(), err)
	}
	gotEff, deferred, err := sess.applyTurnEffort(ctx, "ch1::m1", tpl.GetEffort())
	if err != nil || deferred || gotEff != "xhigh" {
		t.Fatalf("applyTurnEffort xhigh: %q deferred=%v err=%v", gotEff, deferred, err)
	}
	// Revert A -> B -> A before boundary: calling applyTurnEffort with "xhigh" again sends 0 extra RPCs.
	gotEff, deferred, err = sess.applyTurnEffort(ctx, "ch1::m1", "xhigh")
	if err != nil || deferred || gotEff != "xhigh" || len(agent.snapshotCalls()) != 1 {
		t.Fatalf("same effort must not re-send RPC: calls=%v", agent.snapshotCalls())
	}
	// Resetting back to default ("") explicitly sends "effort=default".
	gotEff, deferred, err = sess.applyTurnEffort(ctx, "ch1::m1", "default")
	if err != nil || deferred || gotEff != "" {
		t.Fatalf("reset to default: got=%q deferred=%v err=%v", gotEff, deferred, err)
	}
	if !slices.Equal(agent.snapshotCalls(), []string{"effort=xhigh", "effort=default"}) {
		t.Fatalf("calls = %v, want [effort=xhigh effort=default]", agent.snapshotCalls())
	}

	// Dynamic CodeEffortDeferredToNextTurn (Claude `max` mid-turn): stays pending without failing.
	sess2 := fakeLiveSession(h, "c2", true)
	sess2.activeTurn.roundID = "r2"
	sess2.setAppliedEffort("medium")
	sess2.noteTurnModelApplied("ch1::claude")
	store.activeEfforts["c2"] = "medium"
	_ = attachFakeEffortAgent(t, sess2, true, "max")
	_, _ = h.SetNextTurnSettings(ctx, connect.NewRequest(&acphostv1.SetNextTurnSettingsRequest{
		ConversationId: "c2", ModelId: "ch1::claude", ModeId: "acceptEdits", Effort: "max",
	}))
	store.mu.Lock()
	store.queued = []*conversationsv1.QueuedPromptItem{{Id: "u2", Kind: inboxKindInterjection, Content: "push harder"}}
	store.mu.Unlock()
	if _, err := sess2.handleInboxTake(ctx, rawTake); err != nil {
		t.Fatal(err)
	}
	if sess2.currentAppliedEffort() != "medium" || store.activeEffortOf("c2") != "medium" {
		t.Fatalf("deferred max must keep active=medium, got applied=%q active=%q", sess2.currentAppliedEffort(), store.activeEffortOf("c2"))
	}
	if pend, ok := h.nextTurn.peek("c2"); !ok || pend.effort != "max" {
		t.Fatalf("deferred max must stay pending in nextTurn: %+v (ok=%v)", pend, ok)
	}
}

// L92 R10: pending effort survives `acp-host` restart (`next-turn-settings.json`) and feeds idle wake (`turnTemplate`).
func TestL92PendingEffortSurvivesHostRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "next-turn-settings.json")
	nt1, err := openNextTurnSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := nt1.set("conv-persist", turnSettings{modelID: "ch::m", modeID: "acceptEdits", effort: "high"}); err != nil {
		t.Fatal(err)
	}
	// Simulate acp-host restarting and reopening next-turn-settings.json before idle WakeConversation arrives.
	var nt2 nextTurnSettings
	deadline := time.Now().Add(2 * time.Second)
	for {
		nt2, err = openNextTurnSettings(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := nt2.peek("conv-persist"); ok && got.effort == "high" {
			break
		}
		if time.Now().After(deadline) {
			got, ok := nt2.peek("conv-persist")
			t.Fatalf("persisted nextTurn not found after reopen: got=%+v ok=%v", got, ok)
		}
		time.Sleep(15 * time.Millisecond)
	}
}
