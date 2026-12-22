package service

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// L75: the host asks a reflection only of an agent that advertised it, through the live session's agent; it marks
// the tool-call row's phase on the event it wrote.
func TestDangerReflectionGoesThroughTheLiveAgent(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connectAgent := func(convID string, advertises bool) *acp.DangerReflectionParams {
		sess := fakeLiveSession(h, convID, true)
		sess.acpSessionID = "s-" + convID
		sess.baseRuntimeID = "vantaloom"
		if advertises {
			sess.agentCaps = &acp.AgentCapabilities{Meta: map[string]any{acp.AgentMetaDangerReflection: true}}
		}
		hostIn, agentOut := io.Pipe()
		agentIn, hostOut := io.Pipe()
		sess.peer = acp.NewPeer(hostIn, hostOut)
		agent := acp.NewPeer(agentIn, agentOut)
		got := &acp.DangerReflectionParams{}
		agent.Handle(acp.MethodVantaloomDangerReflection, func(_ context.Context, raw json.RawMessage) (any, error) {
			_ = json.Unmarshal(raw, got)
			return acp.DangerReflectionResult{
				Text:      `<DangerDecision>{"action":"cancel","reason":"会删到上级目录"}</DangerDecision>`,
				ToolCalls: []acp.DangerReflectionToolCall{{Name: "danger_decision", Arguments: `{"action":"cancel"}`}},
				Usage:     &acp.TokenUsage{InputTokens: 12000, OutputTokens: 30, CachedReadTokens: 11900},
			}, nil
		})
		go func() { _ = sess.peer.Serve(ctx) }()
		go func() { _ = agent.Serve(ctx) }()
		return got
	}

	got := connectAgent("c-vtl", true)
	res, err := h.AskPendingCallReflection(ctx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
		ConversationId: "c-vtl", ToolCallId: "call_1", Question: "危险反思暂停：…", TimeoutMs: 5000, MaxOutputBytes: 16384,
	}))
	if err != nil || res.Msg.GetUnsupportedReason() != "" || res.Msg.GetCachedReadTokens() != 11900 || len(res.Msg.GetToolCalls()) != 1 ||
		res.Msg.GetReplyText() == "" {
		t.Fatalf("ask: %+v %v", res, err)
	}
	if got.SessionID != "s-c-vtl" || got.ToolCallID != "call_1" || got.Question != "危险反思暂停：…" || got.MaxOutputBytes != 16384 {
		t.Fatalf("agent got %+v", got)
	}

	connectAgent("c-other", false)
	res, err = h.AskPendingCallReflection(ctx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
		ConversationId: "c-other", ToolCallId: "call_1", Question: "q",
	}))
	if err != nil || res.Msg.GetUnsupportedReason() == "" {
		t.Fatalf("an agent without the extension: %+v %v", res, err)
	}
	res, err = h.AskPendingCallReflection(ctx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
		ConversationId: "c-none", ToolCallId: "call_1", Question: "q",
	}))
	if err != nil || res.Msg.GetUnsupportedReason() == "" {
		t.Fatalf("no live agent: %+v %v", res, err)
	}

	// The row: the tool-call event acp-host wrote gets the phase.
	sess := h.liveSession("c-vtl")
	sess.mu.Lock()
	sess.activeTurn.openTools = map[string]*trackedToolEvent{"call_1": {eventID: "tc-r1-1-call_1"}}
	sess.mu.Unlock()
	h.appendConvEvent("c-vtl", &conversationsv1.ConversationEventItem{Id: "tc-r1-1-call_1", Kind: "tool", Status: "running"}, "")
	for _, phase := range []string{"reflecting", "reflected"} {
		mres, err := h.MarkToolCallPhase(ctx, connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{ConversationId: "c-vtl", ToolCallId: "call_1", Phase: phase}))
		if err != nil || !mres.Msg.GetMarked() {
			t.Fatalf("mark %s: %+v %v", phase, mres, err)
		}
		evs := rec.snapshotEvents("c-vtl")
		if len(evs) != 1 || evs[0].GetToolPhase() != phase {
			t.Fatalf("event after %s: %+v", phase, evs)
		}
	}
	if _, err := h.MarkToolCallPhase(ctx, connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{ConversationId: "c-vtl", ToolCallId: "call_1", Phase: "executing"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown phase: %v", err)
	}
	mres, _ := h.MarkToolCallPhase(ctx, connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{ConversationId: "c-vtl", ToolCallId: "call_9", Phase: "reflecting"}))
	if mres.Msg.GetMarked() {
		t.Fatal("marked a call that has no row")
	}
}

// L75 phase 3: a fork-based external agent (it advertises the 「裁决」-tool question) gets that shape of the question,
// its tool-call row turns yellow / back like the Vantaloom agent's, and a second reflection in the same conversation
// waits for the first.
func TestForkBasedAgentReflectionAndRowPhases(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess := fakeLiveSession(h, "c-cc", true)
	sess.acpSessionID = "claude-sess-1"
	sess.baseRuntimeID = "claude-code"
	sess.agentCaps = &acp.AgentCapabilities{Meta: acp.DangerReflectionCaps(nil, true)}
	hostIn, agentOut := io.Pipe()
	agentIn, hostOut := io.Pipe()
	sess.peer = acp.NewPeer(hostIn, hostOut)
	agent := acp.NewPeer(agentIn, agentOut)
	var mu sync.Mutex
	var questions []string
	inFlight, maxInFlight := 0, 0
	agent.Handle(acp.MethodVantaloomDangerReflection, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.DangerReflectionParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		questions = append(questions, p.Question)
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return acp.DangerReflectionResult{ToolCalls: []acp.DangerReflectionToolCall{{Name: "danger_decision", Arguments: `{"action":"confirm"}`}}}, nil
	})
	go func() { _ = sess.peer.Serve(ctx) }()
	go func() { _ = agent.Serve(ctx) }()

	var wg sync.WaitGroup
	for _, id := range []string{"toolu_1", "toolu_2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := h.AskPendingCallReflection(ctx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
				ConversationId: "c-cc", ToolCallId: id, Question: "危险反思暂停：标签版", QuestionVerdictTool: "危险反思暂停：裁决工具版", TimeoutMs: 5000,
			}))
			if err != nil || res.Msg.GetUnsupportedReason() != "" || len(res.Msg.GetToolCalls()) != 1 {
				t.Errorf("ask %s: %+v %v", id, res, err)
			}
		}()
	}
	wg.Wait()
	if len(questions) != 2 || questions[0] != "危险反思暂停：裁决工具版" || questions[1] != "危险反思暂停：裁决工具版" {
		t.Fatalf("questions: %q", questions)
	}
	if maxInFlight != 1 {
		t.Fatalf("two reflections ran at once in one conversation (%d)", maxInFlight)
	}

	// The row of an external agent's call takes the phases (it can reflect now).
	sess.mu.Lock()
	sess.activeTurn.openTools = map[string]*trackedToolEvent{"toolu_1": {eventID: "tc-r1-1-toolu_1"}}
	sess.mu.Unlock()
	h.appendConvEvent("c-cc", &conversationsv1.ConversationEventItem{Id: "tc-r1-1-toolu_1", Kind: "tool", Status: "running"}, "")
	for _, phase := range []string{"reflecting", "reflection-cancelled"} {
		mres, err := h.MarkToolCallPhase(ctx, connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{ConversationId: "c-cc", ToolCallId: "toolu_1", Phase: phase}))
		if err != nil || !mres.Msg.GetMarked() {
			t.Fatalf("mark %s: %+v %v", phase, mres, err)
		}
		if evs := rec.snapshotEvents("c-cc"); len(evs) != 1 || evs[0].GetToolPhase() != phase {
			t.Fatalf("event after %s: %+v", phase, evs)
		}
	}

	// A stop while waiting for the slot is a stop, not an error.
	release, err := sess.reflectionSlot.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stopCtx, stop := context.WithCancel(ctx)
	go func() { time.Sleep(30 * time.Millisecond); stop() }()
	res, err := h.AskPendingCallReflection(stopCtx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
		ConversationId: "c-cc", ToolCallId: "toolu_3", Question: "q", TimeoutMs: 5000,
	}))
	release()
	if err != nil || !res.Msg.GetStopped() {
		t.Fatalf("stopped while waiting: %+v %v", res, err)
	}
}
