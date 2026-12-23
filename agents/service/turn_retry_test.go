package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// An agent that writes down everything it is sent, and fails when its script says so.

// brittleStep is what one prompt does; the script is consumed across processes, one line a prompt.
type brittleStep struct {
	Tool string `json:"tool,omitempty"` // a tool call that completes
	Fail string `json:"fail,omitempty"` // the error the prompt ends with
	Hang bool   `json:"hang,omitempty"` // works until it is stopped
	Till string `json:"till,omitempty"` // works until this file is there
	Mute bool   `json:"mute,omitempty"` // ends the turn without a word
}

type brittleSeen struct {
	PID    int                       `json:"pid"`
	What   string                    `json:"what"` // launch | prompt | rollback
	Text   string                    `json:"text,omitempty"`
	Round  string                    `json:"round,omitempty"`
	Prior  []string                  `json:"prior,omitempty"`
	Params acp.SessionRollbackParams `json:"params"`
}

func TestHelperBrittleAgent(t *testing.T) {
	dir := os.Getenv("VTL_TEST_BRITTLE_DIR")
	if dir == "" {
		return
	}
	var mu sync.Mutex
	note := func(e brittleSeen) {
		e.PID = os.Getpid()
		raw, _ := json.Marshal(e)
		mu.Lock()
		defer mu.Unlock()
		f, err := os.OpenFile(filepath.Join(dir, "seen.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		defer f.Close()
		_, _ = f.Write(append(raw, '\n'))
	}
	nextStep := func() brittleStep {
		mu.Lock()
		defer mu.Unlock()
		path := filepath.Join(dir, "script.json")
		raw, _ := os.ReadFile(path)
		var steps []brittleStep
		_ = json.Unmarshal(raw, &steps)
		if len(steps) == 0 {
			return brittleStep{}
		}
		rest, _ := json.Marshal(steps[1:])
		_ = os.WriteFile(path, rest, 0o600)
		return steps[0]
	}

	peer := acp.NewPeer(os.Stdin, os.Stdout)
	var known []string
	peer.Handle(acp.MethodInitialize, func(context.Context, json.RawMessage) (any, error) {
		return acp.InitializeResult{
			ProtocolVersion: acp.V1ProtocolVersion(),
			AgentCapabilities: &acp.AgentCapabilities{
				LoadSession:         true,
				McpCapabilities:     &acp.McpCapabilities{HTTP: true},
				SessionCapabilities: map[string]any{"close": map[string]any{}, "rollback": map[string]any{}},
			},
		}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(context.Context, json.RawMessage) (any, error) {
		note(brittleSeen{What: "launch"})
		return acp.SessionNewResult{SessionID: "s1"}, nil
	})
	peer.Handle(acp.MethodSessionLoad, func(context.Context, json.RawMessage) (any, error) {
		var rounds []*acphostv1.CanonicalRound
		raw, _ := os.ReadFile(os.Getenv("VTL_TEST_BRITTLE_PRIOR"))
		_ = json.Unmarshal(raw, &rounds)
		note(brittleSeen{What: "launch", Prior: itemTexts(rounds)})
		return map[string]any{"sessionId": "s1"}, nil
	})
	for _, m := range []string{acp.MethodSessionClose, acp.MethodSessionSetConfig, acp.MethodSessionSetMode, acp.MethodProvidersSet} {
		peer.Handle(m, func(context.Context, json.RawMessage) (any, error) { return map[string]any{}, nil })
	}
	peer.Handle(acp.MethodSessionRollback, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionRollbackParams
		_ = json.Unmarshal(raw, &p)
		note(brittleSeen{What: "rollback", Params: p})
		mu.Lock()
		defer mu.Unlock()
		at := slices.Index(known, p.RoundID)
		if at >= 0 {
			known = known[:at]
		}
		return acp.SessionRollbackResult{Handled: at >= 0}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		round, _ := p.Meta["roundId"].(string)
		var text strings.Builder
		for _, b := range p.Prompt {
			text.WriteString(b.Text)
		}
		note(brittleSeen{What: "prompt", Text: text.String(), Round: round})
		mu.Lock()
		known = append(known, round)
		mu.Unlock()
		update := func(u map[string]any) {
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": u})
		}
		step := nextStep()
		if step.Tool != "" {
			id := fmt.Sprintf("tc-%d", time.Now().UnixNano())
			update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": step.Tool, "kind": "read", "status": "in_progress", "rawInput": map[string]any{"path": step.Tool}})
			update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "rawOutput": "read " + step.Tool})
		}
		for step.Till != "" {
			if _, err := os.Stat(step.Till); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if step.Fail != "" {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: step.Fail}
		}
		if step.Hang {
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Second):
			}
			return acp.SessionPromptResult{StopReason: "cancelled"}, nil
		}
		if step.Mute {
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil
		}
		update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})
	_ = peer.Serve(context.Background())
	os.Exit(0)
}

type brittleHost struct {
	t     *testing.T
	h     *Handler
	store *fullRelayConvStore
	dir   string
	plan  func(*adapterkit.LaunchDraft) // what else the adapter puts into its launch plan
}

func newBrittleHost(t *testing.T, relay acphostv1.HistoryRelayStrategy) *brittleHost {
	t.Helper()
	b := &brittleHost{t: t, store: newFullRelayConvStore(), dir: t.TempDir()}
	spec := adapterkit.Spec{
		PluginID: "builtin.acp-brittle", RuntimeID: "brittle", DisplayName: "Brittle",
		GovernanceTier: acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_L1_STRIPPABLE, SupportsHistoryRelay: true,
		ResolveExecutable: func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return os.Args[0], true },
		CustomizeLaunch: func(_ context.Context, req *acphostv1.PrepareLaunchRequest, draft *adapterkit.LaunchDraft) error {
			draft.ExecutablePath, draft.Args = os.Args[0], []string{"-test.run=^TestHelperBrittleAgent$"}
			draft.Env = append(draft.Env, "VTL_TEST_BRITTLE_DIR="+b.dir)
			draft.RelayStrategy = relay
			if b.plan != nil {
				b.plan(draft)
			}
			if len(req.GetPriorRounds()) > 0 && relay == acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_NATIVE_IN_MEMORY {
				raw, err := json.Marshal(req.GetPriorRounds())
				if err != nil {
					return err
				}
				prior := filepath.Join(b.dir, fmt.Sprintf("prior-%d.json", time.Now().UnixNano()))
				draft.Env = append(draft.Env, "VTL_TEST_BRITTLE_PRIOR="+prior)
				draft.ResumeAcpSessionID = "s1"
				return os.WriteFile(prior, raw, 0o600)
			}
			return nil
		},
	}
	_, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(spec))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	b.h = relayHandlerWith(t, b.store, map[string]acp_hostv1connect.AcpAdapterServiceClient{
		"brittle": acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL),
	})
	b.store.convs["c"] = &conversationsv1.ConversationItem{Id: "c", Runtime: "brittle", WorkspaceRoots: []string{t.TempDir()}}
	return b
}

func (b *brittleHost) script(steps ...brittleStep) {
	b.t.Helper()
	raw, _ := json.Marshal(steps)
	if err := os.WriteFile(filepath.Join(b.dir, "script.json"), raw, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *brittleHost) seen() []brittleSeen {
	b.t.Helper()
	raw, _ := os.ReadFile(filepath.Join(b.dir, "seen.jsonl"))
	var out []brittleSeen
	for line := range strings.Lines(string(raw)) {
		var e brittleSeen
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func (b *brittleHost) last() brittleSeen {
	b.t.Helper()
	all := b.seen()
	if len(all) == 0 {
		b.t.Fatal("the agent was sent nothing")
	}
	return all[len(all)-1]
}

func (b *brittleHost) message(round, text string) {
	b.t.Helper()
	if _, err := b.store.SendMessage(context.Background(), connect.NewRequest(&conversationsv1.SendMessageRequest{ConversationId: "c", Text: text, ClientEventId: round})); err != nil {
		b.t.Fatal(err)
	}
}

func (b *brittleHost) turn(round, text string) {
	b.t.Helper()
	b.turnWith(&acphostv1.StartTurnRequest{RoundId: round, PromptText: text})
}

func (b *brittleHost) turnWith(req *acphostv1.StartTurnRequest) {
	b.t.Helper()
	req.ConversationId, req.RuntimeId, req.ModelId, req.WaitUntilComplete = "c", "brittle", "m", true
	if _, err := b.h.StartTurn(context.Background(), connect.NewRequest(req)); err != nil {
		b.t.Logf("turn %s: %v", req.GetRoundId(), err)
	}
}

func (b *brittleHost) kinds() string {
	var out []string
	for _, ev := range eventKinds(b.store, "c") {
		kind, _, _ := strings.Cut(ev, ":")
		out = append(out, kind)
	}
	return strings.Join(out, " ")
}

const nativeRelay = acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_NATIVE_IN_MEMORY

// The agent broke off half way: the retry goes on in the same round and the same process.
func TestRetryGoesOnInTheFailedRound(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{}, brittleStep{Tool: "a.txt", Fail: "HTTP 503 overloaded"}, brittleStep{})
	b.message("r1", "first")
	b.turn("r1", "first")
	b.message("r2", "the task")
	b.turn("r2", "the task")
	if got := b.kinds(); got != "user assistant user read error" {
		t.Fatalf("after the failure: %s", got)
	}
	b.turn("r2", "the task")
	if got := b.kinds(); got != "user assistant user read assistant" {
		t.Fatalf("after the retry: %s", got)
	}
	seen := b.seen()
	if len(seen) != 4 || seen[0].What != "launch" || seen[3].PID != seen[0].PID {
		t.Fatalf("the retry restarted the agent: %+v", seen)
	}
	retry := seen[3]
	if !strings.HasPrefix(retry.Text, "the task") || !strings.Contains(retry.Text, "Your work on this message broke off (") || !strings.Contains(retry.Text, "503") {
		t.Fatalf("retry prompt = %q", retry.Text)
	}
	if retry.Round != "r2#2" {
		t.Fatalf("the second attempt went out as %q", retry.Round)
	}
}

// The process died with the round: the new one gets the round's work back and goes on from it.
func TestRetryAfterTheProcessIsGoneBringsTheRoundBack(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{Tool: "a.txt", Fail: "HTTP 503 overloaded"}, brittleStep{}, brittleStep{})
	b.message("r1", "the task")
	b.turn("r1", "the task")
	b.h.dropSession("c")
	b.turn("r1", "the task")
	seen := b.seen()
	launch, retry := seen[len(seen)-2], seen[len(seen)-1]
	if got := strings.Join(launch.Prior, " | "); got != "user:the task | tool:" {
		t.Fatalf("the new process was given %q", got)
	}
	if retry.Round != "r1#2" || !strings.Contains(retry.Text, "Your work on this message broke off (") {
		t.Fatalf("retry = %+v", retry)
	}
}

// The agent never got anywhere: the message simply goes again, with what had been handed over with it.
func TestRetryOfADeadRoundSendsTheMessageAgain(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{Fail: "HTTP 429 slow down"}, brittleStep{})
	b.message("r1", "the task")
	if _, err := b.store.AppendConversationEvent(context.Background(), connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "c",
		Event:          &conversationsv1.ConversationEventItem{Id: "n1", RoundId: "r1", Kind: "system-note", Title: "后台命令", Detail: "build finished", PayloadJson: `{"notice":true}`},
	})); err != nil {
		t.Fatal(err)
	}
	b.turn("r1", "the task")
	b.turn("r1", "the task")
	last := b.last()
	if last.Text != "the task\n\n"+formatNoticeText("后台命令", "build finished") {
		t.Fatalf("retry prompt = %q", last.Text)
	}
	if got := b.kinds(); got != "user system-note assistant" {
		t.Fatalf("events: %s", got)
	}
}

// A request the service refuses as such would be refused again: that agent starts over from the conversation.
func TestRetryOfARefusedRequestRebuildsTheAgent(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{Tool: "a.txt", Fail: "HTTP 400 invalid signature"}, brittleStep{})
	b.message("r1", "the task")
	b.turn("r1", "the task")
	b.turn("r1", "the task")
	seen := b.seen()
	if seen[0].PID == seen[len(seen)-1].PID {
		t.Fatal("the refused context was sent again by the same process")
	}
}

// The first prompt after a restart carries the earlier conversation; when it comes to nothing, the next one does.
func TestHistoryIsHandedOverAgainWhenThePromptCarryingItFails(t *testing.T) {
	b := newBrittleHost(t, acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF)
	b.script(brittleStep{}, brittleStep{Fail: "HTTP 429 slow down"}, brittleStep{}, brittleStep{})
	b.message("r1", "remember LIME")
	b.turn("r1", "remember LIME")
	b.h.dropSession("c")
	b.message("r2", "which fruit?")
	b.turn("r2", "which fruit?")
	b.turn("r2", "which fruit?")
	if last := b.last(); !strings.Contains(last.Text, "remember LIME") || !strings.HasSuffix(last.Text, "which fruit?") {
		t.Fatalf("the retry lost the conversation: %q", last.Text)
	}
	b.message("r3", "sure?")
	b.turn("r3", "sure?")
	if last := b.last(); last.Text != "sure?" {
		t.Fatalf("handed over once more: %q", last.Text)
	}
}

// Rolling back a retried round takes all of its attempts back, and the agent does it in its live session.
func TestRollbackOfARetriedRoundNamesItsFirstAttempt(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{}, brittleStep{Tool: "a.txt", Fail: "HTTP 503 overloaded"}, brittleStep{}, brittleStep{})
	b.message("r1", "first")
	b.turn("r1", "first")
	b.message("r2", "second")
	b.turn("r2", "second")
	b.turn("r2", "second")
	b.message("r3", "third")
	b.turn("r3", "third")
	ctx := context.Background()
	if !b.h.rollBackLiveSession(ctx, "c", acp.SessionRollbackParams{RoundID: "r3", Inclusive: true, KeptRoundIDs: []string{"r1", "r2"}}) {
		t.Fatal("not rolled back")
	}
	if got := b.last().Params; got.RoundID != "r3" || strings.Join(got.KeptRoundIDs, " ") != "r1 r2#2" {
		t.Fatalf("params = %+v", got)
	}
	if !b.h.rollBackLiveSession(ctx, "c", acp.SessionRollbackParams{RoundID: "r2", Inclusive: true, KeptRoundIDs: []string{"r1"}}) {
		t.Fatal("not rolled back")
	}
	if got := b.last().Params.RoundID; got != "r2" {
		t.Fatalf("rolled back to %q, not to the first attempt", got)
	}
	// The same round again is its first attempt again.
	b.script(brittleStep{})
	b.turn("r2", "second")
	if got := b.last(); got.Round != "r2" || got.PID != b.seen()[0].PID {
		t.Fatalf("after the rollback: %+v", got)
	}
}

func (b *brittleHost) rollBack(round string) *acphostv1.RollbackContextResponse {
	b.t.Helper()
	q := &acphostv1.RollbackContextRequest{ConversationId: "c", RoundId: round, Inclusive: true, Action: "preview"}
	plan, err := b.h.coordinateRollback(context.Background(), q)
	if err != nil {
		b.t.Fatal(err)
	}
	q.Action, q.PlanDigest = "context", plan.Msg.GetReport().GetPlanDigest()
	res, err := b.h.coordinateRollback(context.Background(), q)
	if err != nil {
		b.t.Fatal(err)
	}
	return res.Msg
}

// The rollback button: the agent goes back in its live session; only one that cannot is started over.
func TestTimelineRollbackKeepsTheLiveAgent(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	for _, r := range []string{"r1", "r2", "r3"} {
		b.message(r, "message "+r)
		b.turn(r, "message "+r)
	}
	if res := b.rollBack("r2"); res.GetSessionClosed() || res.GetDroppedRounds() != 2 {
		t.Fatalf("rollback = %+v", res)
	}
	if p := b.last().Params; p.RoundID != "r2" || !p.Inclusive || p.RemainingRounds != 1 || p.DroppedTurns != 2 || strings.Join(p.KeptRoundIDs, " ") != "r1" {
		t.Fatalf("params = %+v", p)
	}
	b.message("r4", "message r4")
	b.turn("r4", "message r4")
	if last := b.last(); last.PID != b.seen()[0].PID || last.Text != "message r4" {
		t.Fatalf("the agent did not go on: %+v", last)
	}

	// A process started since then never saw r1 as a round of its own.
	b.h.dropSession("c")
	b.message("r5", "message r5")
	b.turn("r5", "message r5")
	if res := b.rollBack("r1"); !res.GetSessionClosed() {
		t.Fatal("an agent that cannot go back must not go on with the old context")
	}
	b.message("r6", "message r6")
	b.turn("r6", "message r6")
	seen := b.seen()
	if launch := seen[len(seen)-2]; launch.What != "launch" || len(launch.Prior) != 0 {
		t.Fatalf("started over with %+v", launch)
	}
}

// What the agent was told in the rounds it still has is not told again after a failure, a retry or a rollback; what
// went away with them is.
func TestTurnContextIsRepeatedOnlyWhenItIsGone(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.store.convs["c"].RemoteWorkspaces = []*commonv1.MachinePath{{NodeId: "node-lab", Path: "/srv/work"}}
	b.script(brittleStep{Fail: "HTTP 503 overloaded"}, brittleStep{}, brittleStep{Fail: "HTTP 503 overloaded"}, brittleStep{})
	told := func(when string, want bool) {
		t.Helper()
		if got := strings.Contains(b.last().Text, "<vantaloom_machines>"); got != want {
			t.Fatalf("%s: told the machines = %v, want %v", when, got, want)
		}
	}
	b.message("r1", "first")
	b.turn("r1", "first")
	told("the first prompt", true)
	b.turn("r1", "first")
	told("the prompt that told it failed whole", true)
	b.message("r2", "second")
	b.turn("r2", "second")
	told("nothing changed", false)
	b.turn("r2", "second")
	told("a later prompt failed whole", false)
	b.message("r3", "third")
	b.turn("r3", "third")
	b.rollBack("r2")
	b.message("r4", "fourth")
	b.turn("r4", "fourth")
	told("rolled back to a round after it", false)
	b.rollBack("r1")
	b.message("r5", "fifth")
	b.turn("r5", "fifth")
	told("rolled back to before it", true)
	if last := b.last(); last.PID != b.seen()[0].PID {
		t.Fatal("the agent was started over")
	}
}

// A model that answers with nothing leaves a failed round that can be retried, not a conversation that just stops.
func TestAnEmptyReplyIsAFailure(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{Mute: true}, brittleStep{}, brittleStep{Tool: "a.txt", Mute: true}, brittleStep{Mute: true}, brittleStep{Mute: true})
	b.message("r1", "first")
	b.turn("r1", "first")
	if got := eventKinds(b.store, "c"); strings.Join(got, " ") != "user:first error:模型没有返回内容" {
		t.Fatalf("an empty reply: %v", got)
	}
	b.turn("r1", "first")
	if got := b.kinds(); got != "user assistant" {
		t.Fatalf("retried: %s", got)
	}
	b.message("r2", "second")
	b.turn("r2", "second")
	b.message("r3", "/quiet")
	b.turn("r3", "/quiet")
	if got := b.kinds(); got != "user assistant user read user" {
		t.Fatalf("work without words and a command: %s", got)
	}
	if _, err := b.h.StartTurn(hostStartedTurn(context.Background()), connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "c", RuntimeId: "brittle", ModelId: "m", RoundId: "r4", PromptText: "a notice", WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("an agent may have nothing to say to a notice: %v", err)
	}
}

type turnStarts struct {
	TaskModeContinuation
	auto chan bool
}

func (s *turnStarts) NotifyTurnStarted(_ context.Context, req *connect.Request[tmv1.NotifyTurnStartedRequest]) (*connect.Response[tmv1.NotifyTurnStartedResponse], error) {
	s.auto <- req.Msg.GetAutoContinued()
	return connect.NewResponse(&tmv1.NotifyTurnStartedResponse{}), nil
}

func (s *turnStarts) EvaluateTurnEnd(context.Context, *connect.Request[tmv1.EvaluateTurnEndRequest]) (*connect.Response[tmv1.EvaluateTurnEndResponse], error) {
	return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{}), nil
}

// Task mode stops after three continuations that got nowhere: it has to be told which turns are continuations, also
// when StartTurn does not wait for them.
func TestTaskModeIsToldOfItsContinuations(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	starts := &turnStarts{auto: make(chan bool, 4)}
	b.h.taskMode = starts
	for round, ctx := range map[string]context.Context{"r1": context.Background(), "r2": autoContinuedTurn(hostStartedTurn(context.Background()))} {
		if _, err := b.h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: "c", RuntimeId: "brittle", ModelId: "m", RoundId: round, PromptText: "go on",
		})); err != nil {
			t.Fatal(err)
		}
		if got := <-starts.auto; got != (round == "r2") {
			t.Fatalf("%s: auto-continued = %v", round, got)
		}
	}
}
