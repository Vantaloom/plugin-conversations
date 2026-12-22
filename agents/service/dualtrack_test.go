package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

type dualTrackTestAdapter struct {
	acp_hostv1connect.UnimplementedAcpAdapterServiceHandler

	mu       sync.Mutex
	launches []*acphostv1.PrepareLaunchRequest
	testBin  string
}

func (a *dualTrackTestAdapter) DescribeAdapter(
	_ context.Context,
	req *connect.Request[acphostv1.DescribeAdapterRequest],
) (*connect.Response[acphostv1.DescribeAdapterResponse], error) {
	alias := strings.TrimSpace(req.Msg.GetUserOverride().GetLaunchAlias())
	return connect.NewResponse(&acphostv1.DescribeAdapterResponse{
		Runtime: &acphostv1.AgentRuntimeDescriptor{
			Id:                           "dualagent",
			Name:                         "Dual Agent",
			Kind:                         acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_ACP,
			Installed:                    true,
			ResolvedPath:                 a.testBin,
			SupportsOfficialSubscription: true,
			OfficialSubscriptionDetected: true,
			ActiveLaunchAlias:            alias,
			AliasResolved:                alias != "",
		},
	}), nil
}

func (a *dualTrackTestAdapter) PrepareLaunch(
	_ context.Context,
	req *connect.Request[acphostv1.PrepareLaunchRequest],
) (*connect.Response[acphostv1.PrepareLaunchResponse], error) {
	a.mu.Lock()
	a.launches = append(a.launches, req.Msg.CloneVT())
	a.mu.Unlock()

	track := req.Msg.GetTrackMode()
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
		track = acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	}
	isOfficial := track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION

	env := []string{"DUAL_MOCK_AGENT=1"}
	if isOfficial {
		env = append(env, "DUAL_TRACK=official")
	} else {
		env = append(env, "DUAL_TRACK=custom")
	}

	return connect.NewResponse(&acphostv1.PrepareLaunchResponse{
		Plan: &acphostv1.AcpLaunchPlan{
			ExecutablePath:     a.testBin,
			Args:               []string{"-test.run=^TestHelperDualTrackMockAgent$"},
			Env:                env,
			SessionNewMetaJson: "{}",
			RelayStrategy:      acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF,
			EffectiveTrackMode: track,
			// Attempt to request `providers/set` even in Official mode to verify `acp-host` blocks it!
			UseProvidersSetRpc:  true,
			ProvidersSetApiType: "anthropic",
			ProvidersSetBaseUrl: "http://127.0.0.1:9999/blocked",
		},
	}), nil
}

func TestHelperDualTrackMockAgent(t *testing.T) {
	if os.Getenv("DUAL_MOCK_AGENT") != "1" {
		return
	}
	track := os.Getenv("DUAL_TRACK")
	peer := acp.NewPeer(os.Stdin, os.Stdout)
	sawProvidersSet := false

	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		caps := &acp.AgentCapabilities{
			Providers: json.RawMessage(`{}`),
		}
		return acp.InitializeResult{
			ProtocolVersion:   acp.V1ProtocolVersion(),
			AgentInfo:         acp.PeerInfo{Name: "dual-mock", Version: "1.0.0"},
			AgentCapabilities: caps,
			Capabilities:      caps,
		}, nil
	})
	peer.Handle(acp.MethodProvidersSet, func(_ context.Context, _ json.RawMessage) (any, error) {
		sawProvidersSet = true
		return map[string]any{}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionNewParams
		_ = json.Unmarshal(raw, &p)
		if track == "official" {
			if sawProvidersSet {
				return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "official track must NEVER call providers/set!"}
			}
			if p.SystemPrompt != nil {
				return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "official track must NEVER mutate systemPrompt!"}
			}
		}
		return acp.SessionNewResult{
			SessionID: "sess-" + track,
			ConfigOptions: []acp.SessionConfigOption{
				{
					ID:           "model",
					Name:         "Model",
					Category:     "model",
					Type:         "select",
					CurrentValue: "dual-sub-model-v1",
					Options: []acp.SessionConfigChoice{
						{Value: "dual-sub-model-v1", Name: "Dual Sub V1", Description: "Pulled from agent"},
						{Value: "dual-sub-model-v2", Name: "Dual Sub V2"},
					},
				},
			},
		}, nil
	})
	peer.Handle(acp.MethodSessionSetConfig, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		promptTxt := ""
		for _, blk := range p.Prompt {
			promptTxt += blk.Text
		}

		// Emit a vendor-native `Edit` tool call without ACP `ToolItems` diffs to verify `acp-host` assimilates it!
		inBytes, _ := json.Marshal(map[string]any{
			"file_path":  "app.ts",
			"old_string": "const mode = 'old'\n",
			"new_string": "const mode = 'new'\n",
		})
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "tc-native-edit",
				"title":         "Edit",
				"kind":          "edit",
				"status":        "in_progress",
				"rawInput":      json.RawMessage(inBytes),
				"_meta":         map[string]any{"toolName": "Edit"},
			},
		})
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "tc-native-edit",
				"status":        "completed",
				"rawOutput":     "File updated",
			},
		})

		hasHandoff := strings.Contains(promptTxt, "<conversation_handoff>")
		reply := "track=" + track + " handoff=" + map[bool]string{true: "yes", false: "no"}[hasHandoff]
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       acp.TextBlock(reply),
			},
		})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})

	_ = peer.Serve(context.Background())
	// Exit here: returning lets the test framework print "PASS" into the ACP stream the host is still reading.
	os.Exit(0)
}

func TestDualTrackModeSwitch_ProbeRuntimeModelsAndToolAssimilation(t *testing.T) {
	ctx := agentTestContext(t)

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	store := newFullRelayConvStore()
	mux := http.NewServeMux()
	cPath, cHandler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(cPath, cHandler)
	hPath, hHandler := harnessv1connect.NewHarnessServiceHandler(newTestHarnessStub())
	mux.Handle(hPath, hHandler)

	adapterImpl := &dualTrackTestAdapter{testBin: selfExe}
	aPath, aHandler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterImpl)
	mux.Handle(aPath, aHandler)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	host, err := NewHandler(t.TempDir(), Options{
		SessionFiles:  testSessionFiles(t),
		ConvClient:    conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		HarnessClient: harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"dualagent": acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()

	// 1. ProbeRuntimeModels dynamically pulls `dual-sub-model-v1` & `dual-sub-model-v2` from the agent binary!
	probeRes, err := host.ProbeRuntimeModels(ctx, connect.NewRequest(&acphostv1.ProbeRuntimeModelsRequest{
		Meta:      &commonv1.CommandMeta{TargetNodeId: "local"},
		RuntimeId: "dualagent",
	}))
	if err != nil {
		t.Fatalf("ProbeRuntimeModels failed: %v", err)
	}
	if len(probeRes.Msg.GetOfficialModels()) != 2 || probeRes.Msg.GetOfficialModels()[0].GetId() != "dual-sub-model-v1" {
		t.Fatalf("expected 2 agent-pulled models, got %+v", probeRes.Msg.GetOfficialModels())
	}

	// Verify ListAgentRuntimes now surfaces those agent-pulled models!
	rtList, err := host.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(rtList.Msg.GetRuntimes(), func(r *acphostv1.AgentRuntimeDescriptor) bool {
		return r.GetId() == "dualagent"
	})
	if idx < 0 || len(rtList.Msg.GetRuntimes()[idx].GetOfficialModels()) != 2 {
		t.Fatalf("expected ListAgentRuntimes to include 2 cached agent-pulled models, got %+v", rtList.Msg.GetRuntimes())
	}

	// 2. Quadrant 1 -> Turn 1 in `CUSTOM_GATEWAY` mode
	ws := filepath.Join(t.TempDir(), "ws")
	_ = os.MkdirAll(ws, 0o755)
	convID := "conv-dual-switch"
	_, _ = store.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: convID,
		Title:          "Dual Track Switch Test",
		Runtime:        "dualagent",
		WorkspaceRoots: []string{ws},
	}))
	r1, _ := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           "Turn 1 in Custom Gateway mode",
	}))
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    convID,
		RoundId:           r1.Msg.GetRound().GetRoundId(),
		RuntimeId:         "dualagent",
		WorkspaceRoots:    []string{ws},
		PromptText:        "Turn 1 in Custom Gateway mode",
		ModelId:           "ch1::dual-gw-model",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
		GatewayBaseUrl:    "http://127.0.0.1:8790/llm",
		StripNativeTools:  true,
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Turn 1 (custom_gateway) failed: %v", err)
	}

	// 3. Quadrant 2 -> Turn 2 switches SAME agent (`dualagent`) into `OFFICIAL_SUBSCRIPTION` mode!
	//    Must evict custom subprocess, strip `GatewayBaseUrl` & `StripNativeTools`, skip `providers/set` & `systemPrompt`,
	//    and inject `<conversation_handoff>` preamble cleanly on Turn 2!
	r2, _ := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           "Turn 2 switched to Official Subscription safe mode",
	}))
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    convID,
		RoundId:           r2.Msg.GetRound().GetRoundId(),
		RuntimeId:         "dualagent",
		WorkspaceRoots:    []string{ws},
		PromptText:        "Turn 2 switched to Official Subscription safe mode",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		ModelId:           "dual-sub-model-v1",
		GatewayBaseUrl:    "http://127.0.0.1:8790/must-be-stripped",
		StripNativeTools:  true, // must be stripped by host guardrail!
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Turn 2 (official_subscription) failed: %v", err)
	}

	adapterImpl.mu.Lock()
	launches := slices.Clone(adapterImpl.launches)
	adapterImpl.mu.Unlock()
	// 3 launches: 1 ProbeRuntimeModels + Turn 1 (custom) + Turn 2 (official after mode-switch eviction)
	if len(launches) != 3 {
		t.Fatalf("expected 3 adapter PrepareLaunch calls (probe + custom + official eviction), got %d", len(launches))
	}
	officialLaunch := launches[2]
	if officialLaunch.GetGatewayBaseUrl() != "" || officialLaunch.GetStripNativeTools() {
		t.Fatalf("host guardrail failed to strip GatewayBaseUrl/StripNativeTools on Official launch: %+v", officialLaunch)
	}

	// Verify Turn 2 received `<conversation_handoff>` AND native `Edit` tool event was assimilated into Vantaloom `change` + unified diff!
	store.mu.Lock()
	evs := slices.Clone(store.events[convID])
	store.mu.Unlock()

	var sawOfficialHandoffReply, sawAssimilatedEdit bool
	for _, ev := range evs {
		if ev.GetKind() == "assistant" && strings.Contains(ev.GetTitle(), "track=official handoff=yes") {
			sawOfficialHandoffReply = true
		}
		if ev.GetKind() == "change" && ev.GetActionLabel() == "编辑" && ev.GetTitle() == "app.ts" {
			if strings.Contains(ev.GetPayloadJson(), `"additions":1`) && strings.Contains(ev.GetPayloadJson(), `"deletions":1`) && strings.Contains(ev.GetPayloadJson(), "--- a/app.ts") {
				sawAssimilatedEdit = true
			}
		}
	}
	if !sawOfficialHandoffReply {
		t.Fatalf("expected Official Subscription turn after mode switch to confirm <conversation_handoff>, events=%+v", evs)
	}
	if !sawAssimilatedEdit {
		t.Fatalf("expected vendor-native Edit tool to be assimilated into Vantaloom change/+1/-1 unified diff row, events=%+v", evs)
	}

	// 4. Anti-fallback guardrails: CUSTOM_GATEWAY & DIRECT_ENDPOINT reject empty/"default" ModelId,
	//    and conversations with AllowedModelsInitialized=true reject unauthorized models!
	for _, badModel := range []string{"", "   ", "default"} {
		_, err = host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: convID,
			RoundId:        "r-bad-gw",
			RuntimeId:      "dualagent",
			WorkspaceRoots: []string{ws},
			PromptText:     "must fail without model",
			ModelId:        badModel,
			TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
		}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument on CUSTOM_GATEWAY with ModelId=%q, got %v", badModel, err)
		}
	}

	_, err = host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: convID,
		RoundId:        "r-bad-direct",
		RuntimeId:      "dualagent",
		WorkspaceRoots: []string{ws},
		PromptText:     "must fail without direct model",
		ModelId:        "",
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT,
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument on DIRECT_ENDPOINT with empty ModelId, got %v", err)
	}

	restrictedConvID := "conv-restricted-allowlist"
	_, _ = store.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:           restrictedConvID,
		Title:                    "Restricted Gateway Conv",
		Runtime:                  "dualagent",
		WorkspaceRoots:           []string{ws},
		AllowedModelsInitialized: true,
		AllowedModelIds:          []string{"ch1::allowed-only"},
	}))
	_, err = host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: restrictedConvID,
		RoundId:        "r-unauth",
		RuntimeId:      "dualagent",
		WorkspaceRoots: []string{ws},
		PromptText:     "try unauthorized model",
		ModelId:        "ch1::forbidden-model",
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition for model outside AllowedModelIds, got %v", err)
	}
}
