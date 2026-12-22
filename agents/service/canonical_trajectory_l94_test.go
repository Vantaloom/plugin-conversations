package service

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

type stubTurnCtxProvider struct {
	acp_hostv1connect.UnimplementedAgentTurnContextServiceHandler
	calls    int
	text     string
	fp       string
	turnText string
}

func (s *stubTurnCtxProvider) ProvideTurnContext(
	_ context.Context,
	_ *connect.Request[acphostv1.ProvideTurnContextRequest],
) (*connect.Response[acphostv1.ProvideTurnContextResponse], error) {
	s.calls++
	return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{
		Fingerprint: s.fp,
		Text:        s.text,
		TurnText:    s.turnText,
	}), nil
}

func TestLoadCanonicalRounds_PreservesBrowserSubagentToolsAndSkipsDeadFailedRounds(t *testing.T) {
	ctx := context.Background()
	store := newFullRelayConvStore()
	h := relayHandler(t, store)

	convID := "conv-l94-trajectory"
	store.mu.Lock()
	store.convs[convID] = &conversationsv1.ConversationItem{
		Id:      convID,
		Title:   "百度图片与重试回退测试",
		Runtime: "vantaloom",
	}
	store.rounds[convID] = []*conversationsv1.RoundSummary{
		{
			RoundId:       "r1-browser",
			RoundIndex:    0,
			MidEventCount: 3,
			ToolCount:     2,
			LeadEvent: &conversationsv1.ConversationEventItem{
				Id: "u-r1", RoundId: "r1-browser", Seq: 1, Kind: "user", Title: "打开百度图片搜索猫咪",
			},
			FinalReply: &conversationsv1.ConversationEventItem{
				Id: "a-r1", RoundId: "r1-browser", Seq: 5, Kind: "assistant", Title: "你想让我怎么继续？",
			},
		},
		{
			RoundId:    "r2-dead-error-1",
			RoundIndex: 1,
			HasError:   true,
			LeadEvent: &conversationsv1.ConversationEventItem{
				Id: "u-r2", RoundId: "r2-dead-error-1", Seq: 6, Kind: "user", Title: "继续尝试",
			},
			InlineEvents: []*conversationsv1.ConversationEventItem{
				{Id: "err-r2", RoundId: "r2-dead-error-1", Seq: 7, Kind: "error", Title: "upstream connect error"},
			},
		},
		{
			RoundId:    "r3-dead-error-2",
			RoundIndex: 2,
			HasError:   true,
			LeadEvent: &conversationsv1.ConversationEventItem{
				Id: "u-r3", RoundId: "r3-dead-error-2", Seq: 8, Kind: "user", Title: "继续尝试",
			},
			InlineEvents: []*conversationsv1.ConversationEventItem{
				{Id: "err-r3", RoundId: "r3-dead-error-2", Seq: 9, Kind: "error", Title: "proxy dial timeout"},
			},
		},
		{
			RoundId:       "r4-partial-tool-then-error",
			RoundIndex:    3,
			MidEventCount: 2,
			ToolCount:     1,
			HasError:      true,
			LeadEvent: &conversationsv1.ConversationEventItem{
				Id: "u-r4", RoundId: "r4-partial-tool-then-error", Seq: 10, Kind: "user", Title: "记一条记忆再试",
			},
		},
	}
	store.events[convID] = []*conversationsv1.ConversationEventItem{
		{
			Id: "th-1", RoundId: "r1-browser", Seq: 2, Kind: "thought", Detail: "先打开百度图片。",
		},
		{
			Id: "tc-brw-1", RoundId: "r1-browser", Seq: 3, Kind: "browser", Status: "done",
			Title:       "打开百度图片",
			Detail:      "Opened page page-2 https://image.baidu.com",
			PayloadJson: `{"toolMeta":{"callId":"call-brw-1","toolName":"vantaloom_browser_open","acpKind":"fetch","canonicalArgs":"{\"url\":\"https://image.baidu.com\"}"}}`,
		},
		{
			Id: "tc-sub-1", RoundId: "r1-browser", Seq: 4, Kind: "subagent", Status: "done",
			Title:       "派发子代理检查",
			Detail:      "subagent completed",
			PayloadJson: `{"toolMeta":{"callId":"call-sub-1","toolName":"spawn_subagent","acpKind":"other","canonicalArgs":"{\"prompt\":\"check\"}"}}`,
		},
		{Id: "err-r2", RoundId: "r2-dead-error-1", Seq: 7, Kind: "error", Title: "upstream connect error"},
		{Id: "err-r3", RoundId: "r3-dead-error-2", Seq: 9, Kind: "error", Title: "proxy dial timeout"},
		{
			Id: "tc-mem-1", RoundId: "r4-partial-tool-then-error", Seq: 11, Kind: "memory", Status: "done",
			Title:       "保存记忆",
			Detail:      "Saved memory item.",
			PayloadJson: `{"toolMeta":{"callId":"call-mem-1","toolName":"vantaloom_update_memory","acpKind":"edit","canonicalArgs":"{\"content\":\"baidu\"}"}}`,
		},
		{
			Id: "err-r4", RoundId: "r4-partial-tool-then-error", Seq: 12, Kind: "error", Title: "stream reset",
		},
	}
	store.mu.Unlock()

	rounds, _, _, err := h.loadCanonicalRounds(ctx, convID, "")
	if err != nil {
		t.Fatalf("loadCanonicalRounds: %v", err)
	}
	if len(rounds) != 2 {
		t.Fatalf("expected 2 valid rounds (dead error-only rounds r2 & r3 skipped), got %d", len(rounds))
	}
	if rounds[0].GetRoundId() != "r1-browser" || rounds[1].GetRoundId() != "r4-partial-tool-then-error" {
		t.Fatalf("unexpected round IDs: %q, %q", rounds[0].GetRoundId(), rounds[1].GetRoundId())
	}

	var toolNames []string
	for _, it := range rounds[0].GetItems() {
		if it.GetKind() == "tool" {
			toolNames = append(toolNames, it.GetToolName())
		}
	}
	if len(toolNames) != 2 || toolNames[0] != "vantaloom_browser_open" || toolNames[1] != "spawn_subagent" {
		t.Fatalf("expected browser + subagent tools preserved in r1, got %v", toolNames)
	}

	var r4Tools []string
	for _, it := range rounds[1].GetItems() {
		if it.GetKind() == "tool" {
			r4Tools = append(r4Tools, it.GetToolName())
		}
	}
	if len(r4Tools) != 1 || r4Tools[0] != "vantaloom_update_memory" {
		t.Fatalf("expected memory tool preserved in partial-progress round r4, got %v", r4Tools)
	}
}

func TestTurnContext_BrowserTakeoverReminderRunsAcrossGatewayAndOfficialWithoutTouchingRules(t *testing.T) {
	ctx := context.Background()
	rulesStub := &stubTurnCtxProvider{fp: "fp-rules-1", text: "<vantaloom_rules>strict</vantaloom_rules>"}
	browserStub := &stubTurnCtxProvider{turnText: "<vantaloom_browser_takeover>page-2 held</vantaloom_browser_takeover>"}

	host := &Handler{
		turnContexts: []turnContextSource{
			{key: "rules", client: rulesStub},
			{key: "browser", client: browserStub},
		},
	}

	// 1. Official subscription track: rules must NEVER be called or injected, while live browser takeover TurnText IS delivered.
	offSess := &managedACPSession{
		host:           host,
		conversationID: "conv-off-1",
		runtimeID:      "claude-code",
		trackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	}
	offText, err := offSess.turnContextText(ctx, "看下刚才的测试结论")
	if err != nil {
		t.Fatalf("official turnContextText: %v", err)
	}
	if rulesStub.calls != 0 || strings.Contains(offText, "vantaloom_rules") {
		t.Fatalf("official track must never query or inject static rules, calls=%d text=%q", rulesStub.calls, offText)
	}
	if browserStub.calls != 1 || !strings.Contains(offText, "<vantaloom_browser_takeover>page-2 held</vantaloom_browser_takeover>") {
		t.Fatalf("official track should receive live browser takeover reminder, calls=%d text=%q", browserStub.calls, offText)
	}

	// 2. Gateway track: receives both fingerprinted rules once AND per-turn browser takeover reminder on every turn while held.
	gwSess := &managedACPSession{
		host:           host,
		conversationID: "conv-gw-1",
		runtimeID:      "vantaloom",
		trackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}
	gwTurn1, err := gwSess.turnContextText(ctx, "第一句")
	if err != nil {
		t.Fatalf("gateway turn 1: %v", err)
	}
	if !strings.Contains(gwTurn1, "<vantaloom_rules>") || !strings.Contains(gwTurn1, "<vantaloom_browser_takeover>") {
		t.Fatalf("gateway turn 1 missing rules or browser takeover: %q", gwTurn1)
	}
	gwTurn2, err := gwSess.turnContextText(ctx, "第二句")
	if err != nil {
		t.Fatalf("gateway turn 2: %v", err)
	}
	if strings.Contains(gwTurn2, "<vantaloom_rules>") || !strings.Contains(gwTurn2, "<vantaloom_browser_takeover>") {
		t.Fatalf("gateway turn 2 should deduplicate static rules but still repeat active browser takeover: %q", gwTurn2)
	}
}
