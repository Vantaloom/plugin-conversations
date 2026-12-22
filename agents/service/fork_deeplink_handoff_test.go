package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func seedForkHistoryForDeepLinkTest(
	store *fullRelayConvStore,
	convID string,
	totalRounds int,
	forkSpecJSON string,
) {
	store.mu.Lock()
	store.convs[convID] = &conversationsv1.ConversationItem{
		Id:           convID,
		Title:        "Fork · 大上下文接手",
		RoundCount:   uint32(totalRounds),
		TotalVolume:  160 * 1024,
		ForkSpecJson: forkSpecJSON,
	}
	store.mu.Unlock()

	longNoise := strings.Repeat("超长架构讨论与日志片段-0123456789-", 40)
	rounds := make([][]relayEv, 0, totalRounds)
	for i := 1; i <= totalRounds; i++ {
		u := fmt.Sprintf("第 %d 轮指令 %s", i, longNoise)
		a := fmt.Sprintf("第 %d 轮答复 %s", i, longNoise)
		rounds = append(rounds, []relayEv{
			{"user", u, "", ""},
			{"assistant", a, "done", ""},
		})
	}
	seedRounds(store, convID, rounds)

	// Populate LeadEvent / FinalReply on RoundSummary just as conversations store does.
	store.mu.Lock()
	for i, rs := range store.rounds[convID] {
		rs.ToolCount = uint32(i % 4)
		rs.HasError = i == 28
		rs.LeadEvent = &conversationsv1.ConversationEventItem{
			Id: fmt.Sprintf("r%d-e0", i+1), Kind: "user", Seq: uint64(i*2 + 1),
			Title: fmt.Sprintf("第 %d 轮指令 %s", i+1, longNoise),
		}
		rs.FinalReply = &conversationsv1.ConversationEventItem{
			Id: fmt.Sprintf("r%d-e1", i+1), Kind: "assistant", Seq: uint64(i*2 + 2),
			Title: fmt.Sprintf("第 %d 轮答复 %s", i+1, longNoise),
		}
	}
	store.mu.Unlock()
}

func TestCrossAgentForkDeepLinkHandoffBudgetAndModes(t *testing.T) {
	ctx := context.Background()
	store := newFullRelayConvStore()
	h := relayHandler(t, store)

	store.mu.Lock()
	store.convs["conv-src"] = &conversationsv1.ConversationItem{Id: "conv-src", Runtime: "claude-code"}
	store.mu.Unlock()

	// Seed 8 source context files to stress-test the < 2 KB UTF-8 envelope budget.
	var ctxSources []*acphostv1.AgentContextSource
	for i := range 8 {
		ctxSources = append(ctxSources, &acphostv1.AgentContextSource{
			Kind: "instructions",
			Path: fmt.Sprintf(`D:\Projects\very-long-workspace-folder-name-%d\CLAUDE.md`, i),
		})
	}
	h.rememberContextSources("conv-src", "claude-code", ctxSources)

	gw := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	official := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION

	// 1. Cross-agent Gateway Fork (claude-code -> vantaloom, standard): PriorRounds must be nil and envelope < 2000 B.
	seedForkHistoryForDeepLinkTest(
		store,
		"conv-fork-std",
		30,
		`{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceRuntimeName":"Claude Code","sourceTrackMode":"official","handoffDepth":"standard","forkedRoundCount":30,"retainContext":true}`,
	)
	prior, envStd, err := h.resolveLaunchHistory(ctx, "conv-fork-std", "", "vantaloom", gw)
	if err != nil {
		t.Fatalf("resolveLaunchHistory standard: %v", err)
	}
	if len(prior) != 0 {
		t.Fatalf("cross-agent Turn 1 must NOT stuff raw PriorRounds, got %d rounds", len(prior))
	}
	if len(envStd) > maxDeepLinkHandoffBytes {
		t.Fatalf("handoff envelope exceeded %d UTF-8 bytes: got %d bytes\n%s", maxDeepLinkHandoffBytes, len(envStd), envStd)
	}
	for _, want := range []string{
		"<vantaloom_fork_handoff>",
		"vantaloom://sessions/conv-fork-std",
		"rounds #1–#30 from Claude Code",
		"Recent rounds TOC:",
		"#30 (round_id=r30)",
		"Reading depth (standard):",
		"vantaloom_session_events",
		"CLAUDE.md",
		"</vantaloom_fork_handoff>",
	} {
		if !strings.Contains(envStd, want) {
			t.Fatalf("standard envelope missing %q:\n%s", want, envStd)
		}
	}

	// 2. link_only omits TOC; deep includes TOC + deep reading directive.
	seedForkHistoryForDeepLinkTest(
		store,
		"conv-fork-link",
		12,
		`{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceRuntimeName":"Claude Code","handoffDepth":"link_only","forkedRoundCount":12,"retainContext":true}`,
	)
	_, envLink, err := h.resolveLaunchHistory(ctx, "conv-fork-link", "", "vantaloom", gw)
	if err != nil {
		t.Fatalf("resolveLaunchHistory link_only: %v", err)
	}
	if strings.Contains(envLink, "Recent rounds TOC:") || !strings.Contains(envLink, "Reading depth (link_only):") || len(envLink) > maxDeepLinkHandoffBytes {
		t.Fatalf("unexpected link_only envelope (%d B):\n%s", len(envLink), envLink)
	}

	seedForkHistoryForDeepLinkTest(
		store,
		"conv-fork-deep",
		12,
		`{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceRuntimeName":"Claude Code","handoffDepth":"deep","forkedRoundCount":12,"retainContext":true}`,
	)
	_, envDeep, err := h.resolveLaunchHistory(ctx, "conv-fork-deep", "", "vantaloom", gw)
	if err != nil {
		t.Fatalf("resolveLaunchHistory deep: %v", err)
	}
	if !strings.Contains(envDeep, "Recent rounds TOC:") || !strings.Contains(envDeep, "Reading depth (deep):") || !strings.Contains(envDeep, `kinds:["user"]`) || len(envDeep) > maxDeepLinkHandoffBytes {
		t.Fatalf("unexpected deep envelope (%d B):\n%s", len(envDeep), envDeep)
	}

	// 3. Official Subscription target (claude-code -> codex official): < 2 KB envelope, zero carryover file injection.
	_, envOfficial, err := h.resolveLaunchHistory(ctx, "conv-fork-std", "", "codex", official)
	if err != nil {
		t.Fatalf("resolveLaunchHistory official: %v", err)
	}
	if len(envOfficial) > maxDeepLinkHandoffBytes || strings.Contains(envOfficial, "CLAUDE.md") {
		t.Fatalf("official subscription envelope must stay < 2 KB and never inject foreign instruction paths:\n%s", envOfficial)
	}

	// 4. Post-fork restart: pre-fork rounds #1..#30 stay behind deep link while post-fork rounds #31..#32 relay natively.
	seedForkHistoryForDeepLinkTest(
		store,
		"conv-fork-post",
		32,
		`{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceRuntimeName":"Claude Code","handoffDepth":"standard","forkedRoundCount":30,"retainContext":true}`,
	)
	postPrior, envPost, err := h.resolveLaunchHistory(ctx, "conv-fork-post", "", "vantaloom", gw)
	if err != nil {
		t.Fatalf("resolveLaunchHistory post-fork: %v", err)
	}
	if len(postPrior) != 2 {
		t.Fatalf("expected only 2 post-fork rounds in PriorRounds, got %d", len(postPrior))
	}
	if !strings.Contains(postPrior[0].GetItems()[0].GetText(), "第 31 轮指令") || !strings.Contains(envPost, "rounds #1–#30") || strings.Contains(envPost, "round_id=r31") {
		t.Fatalf("post-fork split mismatch: prior[0]=%q env=\n%s", postPrior[0].GetItems()[0].GetText(), envPost)
	}

	// 5. Small same-agent / same-track Fork (<= 24 rounds, no explicit handoffDepth) keeps lossless PriorRounds.
	store.mu.Lock()
	store.convs["conv-same-small"] = &conversationsv1.ConversationItem{
		Id:           "conv-same-small",
		RoundCount:   3,
		TotalVolume:  1024,
		ForkSpecJson: `{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceTrackMode":"custom","forkedRoundCount":3,"retainContext":true}`,
	}
	store.mu.Unlock()
	seedRounds(store, "conv-same-small", [][]relayEv{
		{{"user", "u1", "", ""}, {"assistant", "a1", "done", ""}},
		{{"user", "u2", "", ""}, {"assistant", "a2", "done", ""}},
		{{"user", "u3", "", ""}, {"assistant", "a3", "done", ""}},
	})
	samePrior, sameEnv, err := h.resolveLaunchHistory(ctx, "conv-same-small", "", "claude-code", gw)
	if err != nil {
		t.Fatalf("resolveLaunchHistory same-small: %v", err)
	}
	if len(samePrior) != 3 || sameEnv != "" {
		t.Fatalf("expected 3 native PriorRounds and empty deep-link envelope for small same-agent fork, got len=%d env=%q", len(samePrior), sameEnv)
	}
}
