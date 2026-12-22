package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

func TestEffectiveToolProfileNeverReturnsNil(t *testing.T) {
	sess := &managedACPSession{}
	prof := sess.effectiveToolProfile()
	if prof == nil {
		t.Fatal("effectiveToolProfile() must return a non-nil sentinel (*emptyToolProfile) so AssimilateToolDisplayWithProfile never falls back to hardcoded defaults (P0-07)")
	}
	if prof != emptyToolProfile {
		t.Fatalf("expected emptyToolProfile sentinel when toolProfile is unset, got %+v", prof)
	}
}

func TestStreamedToolCallUpdateRefreshesDispatchRecord(t *testing.T) {
	h := newCapabilityHandler(t, nil, nil, nil, nil)
	prof := harness.NewToolAssimilationProfile(nil, []harness.ToolAssimilationRule{
		{
			NativeNames:      []string{"Agent"},
			SubagentDispatch: harness.SubagentDispatchCallBound,
		},
	})
	sess := &managedACPSession{
		host:           h,
		conversationID: "conv-streamed-subagent",
		runtimeID:      "claude-code",
		baseRuntimeID:  "claude-code",
		toolProfile:    prof,
		approvals:      make(map[string]*pendingApproval),
	}
	ts := &turnState{
		seq:       1,
		runID:     "run-1",
		roundID:   "round-1",
		openTools: make(map[string]*trackedToolEvent),
	}
	sess.activeTurn = ts

	// 1. Initial tool_call arrives before input JSON finishes streaming (Claude Code / Codex streaming tool_use)
	sess.handleSessionUpdate(acp.NormalizedUpdate{
		UpdateKind: "tool_call",
		ToolCallID: "toolu_sub_1",
		Title:      "Agent",
		Meta:       map[string]any{"toolName": "Agent"},
		RawInput:   json.RawMessage(`{}`),
	})
	sess.mu.Lock()
	initialRec := sess.dispatches["toolu_sub_1"]
	sess.mu.Unlock()
	if strings.Contains(initialRec.rawInput, "audit Go plugins") {
		t.Fatalf("expected initial empty input before streaming update, got %+v", initialRec)
	}

	// 2. Follow-up tool_call_update carries the complete input JSON (P0-06)
	sess.handleSessionUpdate(acp.NormalizedUpdate{
		UpdateKind: "tool_call_update",
		ToolCallID: "toolu_sub_1",
		Title:      "Agent",
		Meta:       map[string]any{"toolName": "Agent"},
		Status:     "in_progress",
		RawInput:   json.RawMessage(`{"subagent_type":"Explore","description":"Audit Go plugins","prompt":"audit Go plugins"}`),
	})
	sess.mu.Lock()
	rec, ok := sess.dispatches["toolu_sub_1"]
	sess.mu.Unlock()
	if !ok {
		t.Fatal("expected handleSessionUpdate(tool_call_update) with streamed RawInput to update s.dispatches[toolCallId] (P0-06)")
	}
	if !strings.Contains(rec.rawInput, "audit Go plugins") {
		t.Fatalf("expected updated streamed rawInput on dispatch record, got %+v", rec)
	}
}

func TestResolveEffectiveTrackForTurnHonorsOverrideBeforeDescriptor(t *testing.T) {
	h := newCapabilityHandler(t, nil, nil, nil, nil)
	ctx := context.Background()

	// Explicit request track wins
	got := h.resolveEffectiveTrackForTurn(
		ctx,
		acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT,
		persistedRuntimeOverride{DefaultTrackMode: int32(acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)},
		true,
		"claude-code",
	)
	if got != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		t.Fatalf("expected explicit DIRECT_ENDPOINT, got %v", got)
	}

	// Unspecified request track resolves override DefaultTrackMode
	got = h.resolveEffectiveTrackForTurn(
		ctx,
		acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED,
		persistedRuntimeOverride{DefaultTrackMode: int32(acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)},
		true,
		"claude-code",
	)
	if got != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY {
		t.Fatalf("expected override DefaultTrackMode CUSTOM_GATEWAY, got %v", got)
	}
}
