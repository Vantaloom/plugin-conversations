package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
)

type fakeConversations struct {
	mu     sync.Mutex
	items  []*conversationsv1.ConversationItem
	events map[string][]*conversationsv1.ConversationEventItem
}

func newFakeConversations(ids ...string) *fakeConversations {
	fc := &fakeConversations{events: map[string][]*conversationsv1.ConversationEventItem{}}
	for _, id := range ids {
		fc.items = append(fc.items, &conversationsv1.ConversationItem{Id: id})
	}
	return fc
}

func (f *fakeConversations) ListConversations(context.Context, *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{Items: f.items}), nil
}

func (f *fakeConversations) WatchConversations(context.Context, *connect.Request[conversationsv1.WatchConversationsRequest]) (*connect.ServerStreamForClient[conversationsv1.WatchConversationsResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, nil)
}

func (f *fakeConversations) AppendConversationEvent(_ context.Context, req *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ev := req.Msg.GetEvent().CloneVT()
	f.events[req.Msg.GetConversationId()] = append(f.events[req.Msg.GetConversationId()], ev)
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{Event: ev}), nil
}

func (f *fakeConversations) PatchConversationEvent(_ context.Context, req *connect.Request[conversationsv1.PatchConversationEventRequest]) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := f.events[req.Msg.GetConversationId()]
	for _, ev := range list {
		if ev.GetId() == req.Msg.GetEventId() {
			if req.Msg.Title != nil {
				ev.Title = req.Msg.GetTitle()
			}
			if req.Msg.Detail != nil {
				ev.Detail = req.Msg.GetDetail()
			}
			if req.Msg.Status != nil {
				ev.Status = req.Msg.GetStatus()
			}
			if req.Msg.PayloadJson != nil {
				ev.PayloadJson = req.Msg.GetPayloadJson()
			}
			return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{Event: ev.CloneVT()}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, nil)
}

type fakeReflector struct {
	mu      sync.Mutex
	calls   []*acphostv1.AskPendingCallReflectionRequest
	replies []*acphostv1.AskPendingCallReflectionResponse
}

func (r *fakeReflector) AskPendingCallReflection(_ context.Context, req *connect.Request[acphostv1.AskPendingCallReflectionRequest]) (*connect.Response[acphostv1.AskPendingCallReflectionResponse], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, req.Msg.CloneVT())
	if len(r.replies) == 0 {
		return connect.NewResponse(&acphostv1.AskPendingCallReflectionResponse{
			ReplyText: `<TaskContinueDecision>{"action":"stop","reason":"done"}</TaskContinueDecision>`,
		}), nil
	}
	out := r.replies[0]
	r.replies = r.replies[1:]
	return connect.NewResponse(out), nil
}

func callTool(t *testing.T, svc *Service, convID, roundID, tool, args string) (string, bool) {
	t.Helper()
	res, err := svc.Capability().InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: convID,
		RoundId:        roundID,
		ToolName:       tool,
		ArgumentsJson:  args,
	}))
	if err != nil {
		t.Fatalf("InvokeCapabilityTool(%s): %v", tool, err)
	}
	return res.Msg.GetContentText(), res.Msg.GetIsError()
}

func TestPlanAndShouldHierarchyEvidenceAndArchive(t *testing.T) {
	dir := t.TempDir()
	convs := newFakeConversations("c1")
	svc, err := New(Options{DataDir: dir, Conversations: convs, Now: func() time.Time { return time.UnixMilli(1700000000000) }})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Record two-part plan -> auto-activates Task Mode and writes one Plan Card + one Goal snapshot event.
	out, isErr := callTool(t, svc, "c1", "r1", ToolTaskPlan, `{
		"objective": "构建任务模式插件",
		"framework": "Go 后端插件 + Cordis 前端插件",
		"decisions_and_notes": "不写假大空长清单；遇用户专属决策停下询问"
	}`)
	if isErr {
		t.Fatalf("plan failed: %s", out)
	}
	// Updating plan again in the same round patches in place (still 1 task-mode-plan card + 1 goal row).
	_, isErr = callTool(t, svc, "c1", "r1", ToolTaskPlan, `{"decisions_and_notes": "严守 500 行单文件限制"}`)
	if isErr {
		t.Fatal("second plan update failed")
	}
	if got := len(convs.events["c1"]); got != 2 {
		t.Fatalf("expected 2 events (plan card + goal row) updated in place, got %d", got)
	}

	// 2. Add hierarchical should items (missing origin rejected; valid parent S1 -> child S2 accepted; cycle rejected).
	if msg, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"add","statement":"计划卡片应该可点击"}`); !bad || !strings.Contains(msg, "origin") {
		t.Fatalf("expected missing origin rejection, got isErr=%v msg=%s", bad, msg)
	}
	out, isErr = callTool(t, svc, "c1", "r1", ToolTaskShould, `{
		"action": "add",
		"items": [
			{"statement": "计划页应该支持切换计划与 should 表", "origin": "user", "origin_note": "用户明确要求"},
			{"statement": "子层级 should 应该支持缩进与折叠", "origin": "agent", "origin_note": "从层级要求拆出"}
		]
	}`)
	if isErr {
		t.Fatalf("batch add failed: %s", out)
	}
	// Make S2 a child of S1; verify cycle S1 -> S2 is rejected.
	if msg, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"update","id":"S2","parent_id":"S1","status":"in_progress"}`); bad {
		t.Fatalf("set parent S1 failed: %s", msg)
	}
	if msg, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"update","id":"S1","parent_id":"S2"}`); !bad || !strings.Contains(msg, "cycle") {
		t.Fatalf("expected cycle rejection, got isErr=%v msg=%s", bad, msg)
	}

	// 3. Cannot mark finished via update, cannot finish without evidence, and cannot finish parent S1 before child S2!
	if _, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"update","id":"S2","status":"finished"}`); !bad {
		t.Fatal("expected update status=finished to be rejected")
	}
	if msg, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"finish","id":"S2"}`); !bad || !strings.Contains(msg, "evidence") {
		t.Fatalf("expected empty evidence rejection, got isErr=%v msg=%s", bad, msg)
	}
	if msg, bad := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"finish","id":"S1","evidence":"tested"}`); !bad || !strings.Contains(msg, "S2") {
		t.Fatalf("expected unfinished child S2 rejection on finishing S1, got isErr=%v msg=%s", bad, msg)
	}

	// 4. Finish S2 with evidence -> S2 disappears from agent's active list immediately!
	out, isErr = callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"finish","id":"S2","evidence":"单测与 ui-audit 截图核对折叠树"}`)
	if isErr {
		t.Fatalf("finish S2 failed: %s", out)
	}
	if strings.Contains(out, "S2:") || !strings.Contains(out, "S1:") {
		t.Fatalf("expected S2 hidden and S1 still visible in agent output:\n%s", out)
	}

	// 5. Unarchive S2 from UI -> S2 becomes pending and visible to agent again (L82 §7)!
	_, err = svc.ArchiveShould(context.Background(), connect.NewRequest(&tmv1.ArchiveShouldRequest{
		ConversationId: "c1",
		ShouldId:       "S2",
		Archived:       false,
	}))
	if err != nil {
		t.Fatalf("unarchive S2: %v", err)
	}
	listOut, _ := callTool(t, svc, "c1", "r1", ToolTaskShould, `{"action":"list"}`)
	if !strings.Contains(listOut, "S2:") {
		t.Fatalf("expected unarchived S2 to be visible to agent again:\n%s", listOut)
	}

	// 6. Conversation deletion removes persisted task-mode file on disk (L82 §12).
	recFile := filepath.Join(dir, "task-mode", "c1.json")
	if _, statErr := os.Stat(recFile); statErr != nil {
		t.Fatalf("expected persisted file %s: %v", recFile, statErr)
	}
	svc.OnDirectoryDelta(context.Background(), &conversationsv1.WatchConversationsResponse{
		Kind:           conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE,
		ConversationId: "c1",
	})
	if _, statErr := os.Stat(recFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s deleted with conversation, got %v", recFile, statErr)
	}
}

func TestSlashGoalActivationAndTurnContextFingerprinting(t *testing.T) {
	svc, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tc := svc.TurnContext()

	// Official track never injects Task Mode.
	offRes, err := tc.ProvideTurnContext(context.Background(), connect.NewRequest(&acphostv1.ProvideTurnContextRequest{
		ConversationId: "c-off",
		PromptText:     "/goal build everything",
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	}))
	if err != nil || offRes.Msg.GetFingerprint() != "" || offRes.Msg.GetTurnText() != "" {
		t.Fatalf("official track must not activate task mode: %+v err=%v", offRes, err)
	}

	// Gateway track "/goal 实现 L82" activates Task Mode, emits bootstrap TurnText + stable fingerprinted Text.
	res1, err := tc.ProvideTurnContext(context.Background(), connect.NewRequest(&acphostv1.ProvideTurnContextRequest{
		ConversationId: "c-gw",
		PromptText:     "/goal 实现 L82",
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}))
	if err != nil {
		t.Fatal(err)
	}
	fp1 := res1.Msg.GetFingerprint()
	if fp1 == "" || !strings.Contains(res1.Msg.GetText(), "【总目标】实现 L82") || res1.Msg.GetTurnText() == "" {
		t.Fatalf("unexpected initial turn context: %+v", res1.Msg)
	}

	// Next turn (or post-compaction re-fetch) with unchanged state returns the EXACT byte-identical fingerprint & text.
	res2, err := tc.ProvideTurnContext(context.Background(), connect.NewRequest(&acphostv1.ProvideTurnContextRequest{
		ConversationId: "c-gw",
		PromptText:     "继续推进",
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res2.Msg.GetFingerprint() != fp1 || res2.Msg.GetText() != res1.Msg.GetText() || res2.Msg.GetTurnText() != "" {
		t.Fatalf("expected stable prefix fingerprint %s, got %s", fp1, res2.Msg.GetFingerprint())
	}
}

func TestContinuationReflectionRetryVerdictToolAndExitGuards(t *testing.T) {
	convs := newFakeConversations("c-ref")
	refl := &fakeReflector{}
	svc, err := New(Options{DataDir: t.TempDir(), Conversations: convs, Agents: refl})
	if err != nil {
		t.Fatal(err)
	}

	_, _ = callTool(t, svc, "c-ref", "r1", ToolTaskPlan, `{"objective":"测试续跑","framework":"架构","decisions_and_notes":"决策"}`)
	_, _ = callTool(t, svc, "c-ref", "r1", ToolTaskShould, `{"action":"add","statement":"功能应该通过验证","origin":"user"}`)

	// Turn 1: reflection returns malformed reply on attempt 1, then verdict tool call `task_continue_decision` on attempt 2 -> continues!
	refl.replies = []*acphostv1.AskPendingCallReflectionResponse{
		{ReplyText: "我还在想一想，没有标签"},
		{ToolCalls: []*acphostv1.ReflectionToolCall{{
			Name:          ContinueVerdictToolName,
			ArgumentsJson: `{"action":"continue","reason":"S1 尚未完成实测，下一轮执行测试并补证据"}`,
		}}},
	}
	_, _ = svc.NotifyTurnStarted(context.Background(), connect.NewRequest(&tmv1.NotifyTurnStartedRequest{ConversationId: "c-ref", RoundId: "r1"}))
	ev1, err := svc.EvaluateTurnEnd(context.Background(), connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
		ConversationId: "c-ref",
		RoundId:        "r1",
		RuntimeId:      "vantaloom",
		TurnDurationMs: 4200,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !ev1.Msg.GetShouldContinue() || !strings.Contains(ev1.Msg.GetReflectionReason(), "S1") || ev1.Msg.GetNextRoundId() == "" {
		t.Fatalf("expected continuation after verdict tool call, got %+v", ev1.Msg)
	}
	if len(refl.calls) != 2 {
		t.Fatalf("expected 1 retry after malformed reply (2 calls total), got %d", len(refl.calls))
	}

	// Simulate 3 consecutive auto-continued turns with ZERO progress on plan/should -> hard exit guard stops & blocks!
	for turn := 1; turn <= 3; turn++ {
		refl.replies = []*acphostv1.AskPendingCallReflectionResponse{
			{ReplyText: `<TaskContinueDecision>{"action":"continue","reason":"try again"}</TaskContinueDecision>`},
		}
		_, _ = svc.NotifyTurnStarted(context.Background(), connect.NewRequest(&tmv1.NotifyTurnStartedRequest{
			ConversationId: "c-ref",
			RoundId:        "r-auto",
			AutoContinued:  true,
		}))
		res, err := svc.EvaluateTurnEnd(context.Background(), connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
			ConversationId: "c-ref",
			RoundId:        "r-auto",
			TurnDurationMs: 1000,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if turn < 3 && !res.Msg.GetShouldContinue() {
			t.Fatalf("turn %d should have continued", turn)
		}
		if turn == 3 {
			if res.Msg.GetShouldContinue() || res.Msg.GetState().GetStatus() != StatusBlocked {
				t.Fatalf("expected 3rd no-progress auto-continued turn to halt as blocked, got %+v", res.Msg)
			}
		}
	}

	// Re-activate, finish S1 with evidence, and let reflection say "stop" -> status transitions to "complete"!
	boolTrue := true
	_, _ = svc.SetTaskMode(context.Background(), connect.NewRequest(&tmv1.SetTaskModeRequest{
		ConversationId: "c-ref",
		Active:         &boolTrue,
	}))
	_, _ = callTool(t, svc, "c-ref", "r-final", ToolTaskShould, `{"action":"finish","id":"S1","evidence":"已全部通过"}`)
	refl.replies = []*acphostv1.AskPendingCallReflectionResponse{
		{ReplyText: `<TaskContinueDecision>{"action":"stop","reason":"全部 should 已验证归档"}</TaskContinueDecision>`},
	}
	_, _ = svc.NotifyTurnStarted(context.Background(), connect.NewRequest(&tmv1.NotifyTurnStartedRequest{ConversationId: "c-ref", RoundId: "r-final"}))
	doneRes, err := svc.EvaluateTurnEnd(context.Background(), connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
		ConversationId: "c-ref",
		RoundId:        "r-final",
		TurnDurationMs: 1500,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if doneRes.Msg.GetShouldContinue() || doneRes.Msg.GetState().GetStatus() != StatusComplete {
		t.Fatalf("expected status=complete when all should items finished and reflection says stop, got %+v", doneRes.Msg)
	}

	// User stop during active task mode immediately pauses auto-continuation.
	_, _ = svc.SetTaskMode(context.Background(), connect.NewRequest(&tmv1.SetTaskModeRequest{ConversationId: "c-ref", Active: &boolTrue}))
	stopRes, err := svc.EvaluateTurnEnd(context.Background(), connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
		ConversationId: "c-ref",
		RoundId:        "r-stop",
		Cancelled:      true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if stopRes.Msg.GetShouldContinue() || stopRes.Msg.GetState().GetStatus() != StatusPaused {
		t.Fatalf("expected user stop to pause task mode, got %+v", stopRes.Msg)
	}
}
