package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// agentTurnSession is an idle live session of an agent that declared it reports the turns it starts by itself.
func agentTurnSession(h *Handler, convID string, declared bool) *managedACPSession {
	s := fakeLiveSession(h, convID, false)
	s.agentCaps = &acp.AgentCapabilities{}
	if declared {
		s.agentCaps.Meta = acp.WithAgentInitiatedTurns(nil)
	}
	s.runtimeID = "codex"
	return s
}

func notifyRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func updateOf(t *testing.T, sid string, update map[string]any) acp.NormalizedUpdate {
	t.Helper()
	u, err := acp.ParseSessionUpdate(notifyRaw(t, map[string]any{"sessionId": sid, "update": update}))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func eventsOf(rec *memConvRecorder, convID string) []*conversationsv1.ConversationEventItem {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]*conversationsv1.ConversationEventItem(nil), rec.eventsByConv[convID]...)
}

func runningOf(rec *memConvRecorder, convID string) bool {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.running[convID]
}

func TestAgentInitiatedTurnRecordsEvents(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := agentTurnSession(h, "c-goal", true)

	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{
		SessionID: "sid", TurnID: "turn-9", Trigger: acp.AgentTurnTriggerGoal, Title: "把测试修绿",
	}))
	s.mu.Lock()
	ts := s.activeTurn
	s.mu.Unlock()
	if ts == nil || ts.agent == nil || ts.agent.id != "turn-9" {
		t.Fatalf("no agent turn opened: %+v", ts)
	}
	if !runningOf(rec, "c-goal") || !h.conversationBusy("c-goal") {
		t.Fatal("the conversation must be running during the agent's own turn")
	}

	s.handleSessionUpdate(updateOf(t, "sid", map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "item-1", "title": "go test ./...", "kind": "execute", "status": "completed",
		"rawInput": map[string]any{"command": "go test ./..."}, "_meta": map[string]any{"toolName": "exec_command"},
	}))
	s.handleSessionUpdate(updateOf(t, "sid", map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("全部通过。"),
	}))
	s.handleAgentTurnEnded(context.Background(), notifyRaw(t, acp.AgentTurnEndedParams{SessionID: "sid", TurnID: "turn-9", StopReason: "end_turn"}))

	select {
	case <-ts.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent turn did not settle")
	}
	s.mu.Lock()
	after := s.activeTurn
	s.mu.Unlock()
	if after != nil {
		t.Fatal("the turn must be closed after agentEnded")
	}
	if runningOf(rec, "c-goal") {
		t.Fatal("the conversation must stop running when the agent's turn ends")
	}

	evs := eventsOf(rec, "c-goal")
	if len(evs) < 3 {
		t.Fatalf("events: %d", len(evs))
	}
	lead := evs[0]
	if lead.GetKind() != "system-note" || !lead.GetWakeAnchor() || lead.GetActionLabel() != "目标" || lead.GetTitle() != "把测试修绿" ||
		lead.GetRoundId() != lead.GetId() {
		t.Fatalf("lead note: %+v", lead)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(lead.GetPayloadJson()), &payload)
	if payload["source"] != "agent-turn" || payload["trigger"] != "goal" || payload["noteKind"] != "bg-wake" {
		t.Fatalf("lead payload: %v", payload)
	}
	var sawTool, sawReply bool
	for _, ev := range evs[1:] {
		if ev.GetRoundId() != lead.GetRoundId() {
			t.Fatalf("event %s outside the agent's round: %s", ev.GetId(), ev.GetRoundId())
		}
		switch {
		case ev.GetKind() == "tool" && strings.Contains(ev.GetTitle(), "go test"):
			sawTool = true
		case ev.GetKind() == "assistant" && strings.Contains(ev.GetTitle()+ev.GetDetail(), "全部通过"):
			sawReply = true
		}
	}
	if !sawTool || !sawReply {
		t.Fatalf("tool %v reply %v in %+v", sawTool, sawReply, evs)
	}
}

func TestUserMessageDuringAgentTurnBecomesInterjection(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q1", Kind: inboxKindInterjection, Content: "顺便把 lint 也跑一下"},
	}}
	h := inboxHandler(t, store)
	s := agentTurnSession(h, "c-loop", true)
	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{SessionID: "sid", TurnID: "w1", Trigger: acp.AgentTurnTriggerSchedule}))
	s.mu.Lock()
	ts := s.activeTurn
	s.mu.Unlock()
	if ts == nil {
		t.Fatal("no agent turn")
	}
	delivery, err := h.dispatchIdleInbox("c-loop", []string{"q1"}, false)
	if err != nil || delivery != "next_step" {
		t.Fatalf("a message during the agent's turn goes in at its next step: %q %v", delivery, err)
	}
	res, err := s.handleInboxTake(context.Background(), notifyRaw(t, acp.InboxTakeParams{SessionID: "sid", Moment: "step"}))
	if err != nil {
		t.Fatalf("take: %v", err)
	}
	got, _ := res.(acp.InboxTakeResult)
	if got.Count != 1 || !strings.Contains(got.Text, "顺便把 lint 也跑一下") || !strings.Contains(got.Text, "user interjection") {
		t.Fatalf("the agent's own turn takes the user's message as an interjection: %+v", got)
	}
	if len(store.queuedSnapshot()) != 0 {
		t.Fatal("the interjection must leave the inbox")
	}
	s.handleAgentTurnEnded(context.Background(), notifyRaw(t, acp.AgentTurnEndedParams{SessionID: "sid", TurnID: "w1", StopReason: "end_turn"}))
	<-ts.doneCh
}

func TestAgentStartedIgnoredWithoutCapability(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := agentTurnSession(h, "c-undeclared", false)
	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{SessionID: "sid", TurnID: "x", Trigger: acp.AgentTurnTriggerGoal}))
	s.mu.Lock()
	ts := s.activeTurn
	s.mu.Unlock()
	if ts != nil || len(eventsOf(rec, "c-undeclared")) != 0 {
		t.Fatal("an agent that did not declare agent-initiated turns gets none")
	}
}

func TestAgentStartedDuringOwnTurnIsIgnored(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := agentTurnSession(h, "c-busy", true)
	mine := &turnState{seq: 1, openTools: map[string]*trackedToolEvent{}}
	s.activeTurn = mine
	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{SessionID: "sid", TurnID: "x", Trigger: acp.AgentTurnTriggerAgent}))
	if s.activeTurn != mine || len(eventsOf(rec, "c-busy")) != 0 {
		t.Fatal("a prompted turn keeps the agent's updates; no second turn is opened")
	}
	// It ended before the prompted turn settled: nothing opens later, and the prompted turn is not closed by it.
	s.handleAgentTurnEnded(context.Background(), notifyRaw(t, acp.AgentTurnEndedParams{SessionID: "sid", TurnID: "x", StopReason: "end_turn"}))
	if s.activeTurn != mine || s.pendingAgentTurn != nil {
		t.Fatal("agentEnded must not close a prompted turn, and forgets the pending one")
	}
	s.activeTurn = nil
}

// The agent goes on by itself right after a prompted turn, before that turn's answer arrived: its turn opens as soon as
// the prompted one has settled, so nothing of it is dropped.
func TestAgentTurnRightAfterPromptedTurnOpensWhenItSettles(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := agentTurnSession(h, "c-next", true)
	prompted := &turnState{seq: 41, roundID: "u-1", openTools: map[string]*trackedToolEvent{}, doneCh: make(chan struct{})}
	s.activeTurn = prompted
	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{SessionID: "sid", TurnID: "g2", Trigger: acp.AgentTurnTriggerGoal, Title: "继续"}))
	if s.pendingAgentTurn == nil {
		t.Fatal("the agent's turn must wait for the prompted one")
	}
	s.finalizeTurn(41, nil)
	s.mu.Lock()
	ts := s.activeTurn
	s.mu.Unlock()
	if ts == nil || ts.agent == nil || ts.agent.id != "g2" {
		t.Fatalf("the agent's turn must open once the prompted one settled: %+v", ts)
	}
	if evs := eventsOf(rec, "c-next"); len(evs) == 0 || evs[len(evs)-1].GetActionLabel() != "目标" {
		t.Fatalf("lead note: %+v", evs)
	}
	s.handleAgentTurnEnded(context.Background(), notifyRaw(t, acp.AgentTurnEndedParams{SessionID: "sid", TurnID: "g2", StopReason: "end_turn"}))
	<-ts.doneCh
}

func TestStopDuringAgentTurnSettlesIt(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := agentTurnSession(h, "c-stop", true)
	s.handleAgentTurnStarted(context.Background(), notifyRaw(t, acp.AgentTurnStartedParams{SessionID: "sid", TurnID: "m1", Trigger: acp.AgentTurnTriggerMonitor, Detail: "ERROR in app.log"}))
	s.mu.Lock()
	ts := s.activeTurn
	s.mu.Unlock()
	if _, err := h.CancelTurn(context.Background(), connect.NewRequest(&acphostv1.CancelTurnRequest{ConversationId: "c-stop"})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ts.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("a stopped agent turn did not settle")
	}
	if runningOf(rec, "c-stop") {
		t.Fatal("stopped turn still running")
	}
	evs := eventsOf(rec, "c-stop")
	if len(evs) == 0 || evs[0].GetActionLabel() != "监视" || evs[0].GetDetail() != "ERROR in app.log" {
		t.Fatalf("lead: %+v", evs)
	}
	for _, ev := range evs {
		if ev.GetKind() == "error" {
			t.Fatalf("a stop is not an error: %+v", ev)
		}
	}
	// The agent's own end arriving after the stop changes nothing.
	s.handleAgentTurnEnded(context.Background(), notifyRaw(t, acp.AgentTurnEndedParams{SessionID: "sid", TurnID: "m1", StopReason: "cancelled"}))
}

func TestCurrentModeUpdateIsRecorded(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := fakeLiveSession(h, "c-mode", false)
	s.handleSessionUpdate(updateOf(t, "sid", map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"}))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agentModeID != "plan" {
		t.Fatalf("agent mode = %q", s.agentModeID)
	}
}
