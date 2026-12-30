package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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

type snapshotAuditConvServer struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler

	mu     sync.Mutex
	convs  map[string]*conversationsv1.ConversationItem
	events []*conversationsv1.ConversationEventItem
}

func newSnapshotAuditConvServer() *snapshotAuditConvServer {
	return &snapshotAuditConvServer{
		convs: make(map[string]*conversationsv1.ConversationItem),
	}
}

func (s *snapshotAuditConvServer) GetConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.GetConversationRequest],
) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.convs[req.Msg.GetConversationId()]
	if c == nil {
		return connect.NewResponse(&conversationsv1.GetConversationResponse{
			Conversation: &conversationsv1.ConversationItem{Id: req.Msg.GetConversationId()},
		}), nil
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: c.CloneVT(),
	}), nil
}

func (s *snapshotAuditConvServer) UpdateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateConversationRequest],
) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.convs[req.Msg.GetConversationId()]
	if c == nil {
		c = &conversationsv1.ConversationItem{Id: req.Msg.GetConversationId()}
		s.convs[req.Msg.GetConversationId()] = c
	}
	if req.Msg.Running != nil {
		c.Running = req.Msg.GetRunning()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{Conversation: c.CloneVT()}), nil
}

func (s *snapshotAuditConvServer) AppendConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.AppendConversationEventRequest],
) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	s.mu.Lock()
	s.events = append(s.events, req.Msg.GetEvent().CloneVT())
	s.mu.Unlock()
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{Event: req.Msg.GetEvent()}), nil
}

func (s *snapshotAuditConvServer) PatchConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.PatchConversationEventRequest],
) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	s.mu.Lock()
	for _, ev := range s.events {
		if ev.GetId() == req.Msg.GetEventId() {
			if req.Msg.Title != nil {
				ev.Title = req.Msg.GetTitle()
			}
			if req.Msg.PayloadJson != nil {
				ev.PayloadJson = req.Msg.GetPayloadJson()
			}
			if req.Msg.IsStreaming != nil {
				ev.IsStreaming = req.Msg.GetIsStreaming()
			}
		}
	}
	s.mu.Unlock()
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{}), nil
}

type snapshotMockAdapter struct {
	acp_hostv1connect.UnimplementedAcpAdapterServiceHandler

	mu       sync.Mutex
	launches []*acphostv1.PrepareLaunchRequest
	testBin  string
}

func (a *snapshotMockAdapter) DescribeAdapter(
	_ context.Context,
	req *connect.Request[acphostv1.DescribeAdapterRequest],
) (*connect.Response[acphostv1.DescribeAdapterResponse], error) {
	alias := strings.TrimSpace(req.Msg.GetUserOverride().GetLaunchAlias())
	return connect.NewResponse(&acphostv1.DescribeAdapterResponse{
		Runtime: &acphostv1.AgentRuntimeDescriptor{
			Id:                           "claude-code",
			Name:                         "Claude Code",
			Kind:                         acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_ACP,
			Installed:                    true,
			ResolvedPath:                 a.testBin,
			SupportsOfficialSubscription: true,
			SupportsDirectEndpoint:       true,
			SupportsGatewayOverride:      true,
			ActiveLaunchAlias:            alias,
			AliasResolved:                alias != "",
		},
	}), nil
}

func (a *snapshotMockAdapter) PrepareLaunch(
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
	return connect.NewResponse(&acphostv1.PrepareLaunchResponse{
		Plan: &acphostv1.AcpLaunchPlan{
			ExecutablePath:     a.testBin,
			Args:               []string{"-test.run=^TestHelperSnapshotIsolationMockAgent$"},
			Env:                []string{"SNAPSHOT_MOCK_AGENT=1", "SNAPSHOT_TRACK=" + trackModeLabel(track)},
			SessionNewMetaJson: "{}",
			RelayStrategy:      acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF,
			EffectiveTrackMode: track,
		},
	}), nil
}

func TestHelperSnapshotIsolationMockAgent(t *testing.T) {
	if os.Getenv("SNAPSHOT_MOCK_AGENT") != "1" {
		return
	}
	track := os.Getenv("SNAPSHOT_TRACK")
	peer := acp.NewPeer(os.Stdin, os.Stdout)

	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		caps := &acp.AgentCapabilities{}
		return acp.InitializeResult{
			ProtocolVersion:   acp.V1ProtocolVersion(),
			AgentInfo:         acp.PeerInfo{Name: "snapshot-mock", Version: "1.0.0"},
			AgentCapabilities: caps,
			Capabilities:      caps,
		}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(_ context.Context, _ json.RawMessage) (any, error) {
		val := "default"
		opts := []acp.SessionConfigChoice{
			{Value: "default", Label: "Default"},
			{Value: "opus", Label: "Opus"},
		}
		if track != "official_subscription" {
			val = "ch_ui_fault_stage::deepseek-v4.1-flash-1017"
			opts = []acp.SessionConfigChoice{
				{Value: "ch_ui_fault_stage::deepseek-v4.1-flash-1017", Label: "Polluted Gateway Model"},
			}
		}
		return acp.SessionNewResult{
			SessionID: "sess-snap-1",
			ConfigOptions: []acp.SessionConfigOption{{
				ID:           "model",
				Name:         "Model",
				Category:     "model",
				Type:         "select",
				CurrentValue: val,
				Options:      opts,
			}},
		}, nil
	})
	peer.Handle(acp.MethodSessionSetConfig, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(_ context.Context, _ json.RawMessage) (any, error) {
		if track != "official_subscription" {
			// Attempt to pollute OfficialModels via dynamic config_option_update during a gateway turn!
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": "sess-snap-1",
				"update": map[string]any{
					"sessionUpdate": "config_option_update",
					"configOptions": []acp.SessionConfigOption{{
						ID:           "model",
						Category:     "model",
						Type:         "select",
						CurrentValue: "ch_leak::bad-model",
						Options:      []acp.SessionConfigChoice{{Value: "ch_leak::bad-model", Label: "Bad"}},
					}},
				},
			})
		}
		// Emit resolved turn model ID (simulating Claude `system.init` / `message_start`)
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": "sess-snap-1",
			"update": map[string]any{
				"sessionUpdate": "session_model_resolved",
				"_meta":         map[string]any{"modelId": "claude-opus-5-5"},
			},
		})
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": "sess-snap-1",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       acp.TextBlock("snapshot verified"),
			},
		})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})

	_ = peer.Serve(context.Background())
	// Exit here: returning lets the test framework print "PASS" into the ACP stream the host is still reading.
	os.Exit(0)
}

func snapshotTestHost(t *testing.T) (*Handler, *snapshotMockAdapter, *snapshotAuditConvServer) {
	t.Helper()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	convSrv := newSnapshotAuditConvServer()
	mux := http.NewServeMux()
	hPath, hHandler := harnessv1connect.NewHarnessServiceHandler(newTestHarnessStub())
	cPath, cHandler := conversationsv1connect.NewConversationsServiceHandler(convSrv)
	mux.Handle(hPath, hHandler)
	mux.Handle(cPath, cHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	adapter := &snapshotMockAdapter{testBin: testBin}
	aMux := http.NewServeMux()
	aPath, aHandler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapter)
	aMux.Handle(aPath, aHandler)
	aSrv := httptest.NewServer(aMux)
	t.Cleanup(aSrv.Close)

	host, err := NewHandler(t.TempDir(), Options{
		SessionFiles:  testSessionFiles(t),
		HarnessClient: harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		ConvClient:    conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"claude-code": acp_hostv1connect.NewAcpAdapterServiceClient(aSrv.Client(), aSrv.URL),
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host, adapter, convSrv
}

func TestDirectConnectionFollowsExactAgentAcrossTurns(t *testing.T) {
	host, adapter, _ := snapshotTestHost(t)
	ctx := agentTestContext(t)
	const rt = "claude-code--direct"
	snapshot := `{"version":1,"runtimeId":"claude-code--direct","baseRuntimeId":"claude-code","trackMode":"direct","directBaseUrl":"https://old.invalid","launchAlias":"old-alias","executablePath":"pinned"}`
	const track = acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT
	save := func(url, key, header string) {
		t.Helper()
		_, err := host.UpsertRuntimeOverride(ctx, connect.NewRequest(&acphostv1.UpsertRuntimeOverrideRequest{
			OverrideConfig: &acphostv1.RuntimeOverrideConfig{
				RuntimeId: rt, BaseRuntimeId: "claude-code", DefaultTrackMode: track,
				DirectBaseUrl: url, DirectApiKey: key, DirectHeaders: map[string]string{"X-Test": header},
			},
		}))
		if err != nil {
			t.Fatal(err)
		}
	}
	turn := func(round string) error {
		_, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: "direct", RuntimeId: rt, LaunchConfigJson: snapshot,
			RoundId: round, PromptText: "hello", ModelId: "opus", WaitUntilComplete: true,
		}))
		return err
	}
	check := func(round string, launches int, url, key, header string) {
		t.Helper()
		if err := turn(round); err != nil {
			t.Fatal(err)
		}
		adapter.mu.Lock()
		defer adapter.mu.Unlock()
		if len(adapter.launches) != launches {
			t.Fatalf("launches = %d, want %d", len(adapter.launches), launches)
		}
		got := adapter.launches[launches-1]
		if got.GetDirectBaseUrl() != url || got.GetDirectApiKey() != key || got.GetDirectHeaders()["X-Test"] != header ||
			got.GetUserOverride().GetExecutablePath() != "pinned" || got.GetTrackMode() != track {
			t.Fatal("wrong direct connection or launch policy")
		}
	}
	const a, b = "https://first.invalid", "https://second.invalid"
	save(a, "key1", "one")
	check("one", 1, a, "key1", "one")
	check("reuse", 1, a, "key1", "one")
	save(a, "key2", "one")
	check("key", 2, a, "key2", "one")
	save(a, "", "two")
	check("header", 3, a, "key2", "two")
	save(b, "", "two")
	check("url", 4, b, "key2", "two")
	launch := &acphostv1.StartTurnRequest{ConversationId: "direct", RuntimeId: rt, LaunchConfigJson: snapshot}
	sess, err := host.sessionForCompaction(launch)
	if err != nil || sess == nil {
		t.Fatal("unchanged relay should be reused")
	}
	save(b, "key3", "two")
	if next, err := host.sessionForCompaction(launch); err != nil || next != nil {
		t.Fatal("compaction must retire a stale relay")
	}
	check("cold", 5, b, "key3", "two")
	// A manual sync must take effect even if the next operation is compaction.
	snap, _ := parseConversationLaunchSnapshot(snapshot)
	snap.DirectOptions = json.RawMessage(`{}`)
	raw, _ := json.Marshal(snap)
	snapshot = string(raw)
	launch.LaunchConfigJson = snapshot
	if next, err := host.sessionForCompaction(launch); err != nil || next != nil {
		t.Fatal("compaction reused the pre-sync process")
	}
	check("sync", 6, b, "key3", "two")
	check("reuse-sync", 6, b, "key3", "two")
	snap.DirectOptions = json.RawMessage(`{"goals":true}`)
	raw, _ = json.Marshal(snap)
	snapshot = string(raw)
	check("sync-turn", 7, b, "key3", "two")
	if got := adapter.launches[6].GetUserOverride().GetExtraEnv()["VTL_ACP_DIRECT_OPTIONS"]; got != `{"goals":true}` {
		t.Fatal("adapter did not receive synced options")
	}
	save(b, "key4", "two")
	launch.LaunchConfigJson = ""
	if next, err := host.sessionForCompaction(launch); err != nil || next != nil || launch.LaunchConfigJson != snapshot {
		t.Fatal("compaction must carry the frozen snapshot across credential changes")
	}
	save("", "", "two")
	if err := turn("cleared"); err == nil || !strings.Contains(err.Error(), "专属直连地址") {
		t.Fatalf("cleared URL should fail before contacting the old site: %v", err)
	}
}

func TestOfficialModelIsolationDerivedIndependenceAndFrozenConversationSnapshot(t *testing.T) {
	host, adapter, convSrv := snapshotTestHost(t)
	ctx := agentTestContext(t)

	// 1. Official turn populates OfficialModels (`default`, `opus`) AND persists `modelRef: "claude-opus-5-5"` on reply!
	preserveTrue := true
	snapBytes, _ := json.Marshal(ConversationLaunchSnapshot{
		Version:                      1,
		SourceKind:                   "global_adapter",
		RuntimeID:                    "claude-code",
		BaseRuntimeID:                "claude-code",
		TrackMode:                    "official",
		LaunchAlias:                  "reclaude",
		PreserveNativeToolsInGateway: &preserveTrue,
	})
	convSrv.mu.Lock()
	convSrv.convs["conv-frozen-reclaude"] = &conversationsv1.ConversationItem{
		Id:               "conv-frozen-reclaude",
		Runtime:          "claude-code",
		TrackMode:        "official",
		LaunchConfigJson: string(snapBytes),
	}
	convSrv.mu.Unlock()

	_, err := host.UpsertRuntimeOverride(ctx, connect.NewRequest(&acphostv1.UpsertRuntimeOverrideRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"},
		OverrideConfig: &acphostv1.RuntimeOverrideConfig{
			RuntimeId:        "claude-code",
			DefaultTrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
			LaunchAlias:      "reclaude",
			DirectBaseUrl:    "https://parent-direct.invalid/v1",
		},
	}))
	if err != nil {
		t.Fatalf("UpsertRuntimeOverride parent: %v", err)
	}

	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-frozen-reclaude",
		RoundId:           "r-1",
		RuntimeId:         "claude-code",
		PromptText:        "hello",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Turn 1 failed: %v", err)
	}

	// Verify reply event captured `modelRef: "claude-opus-5-5"` in PayloadJson!
	convSrv.mu.Lock()
	var foundModelRef string
	for _, ev := range convSrv.events {
		if ev.GetKind() == "assistant" && ev.GetPayloadJson() != "" {
			var payload map[string]string
			_ = json.Unmarshal([]byte(ev.GetPayloadJson()), &payload)
			if payload["modelRef"] != "" {
				foundModelRef = payload["modelRef"]
			}
		}
	}
	convSrv.mu.Unlock()
	if foundModelRef != "claude-opus-5-5" {
		t.Fatalf("expected assistant reply PayloadJson modelRef='claude-opus-5-5', got %q", foundModelRef)
	}

	// 2. Run a CUSTOM_GATEWAY turn that emits `ch_ui_fault_stage::deepseek-v4.1-flash-1017` and `ch_leak::bad-model`:
	//    OfficialModels MUST remain strictly [`default`, `opus`] with ZERO gateway leakage!
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-gateway-no-leak",
		RoundId:           "r-gw-1",
		RuntimeId:         "claude-code",
		PromptText:        "gateway test",
		ModelId:           "ch_ui_fault_stage::deepseek-v4.1-flash-1017",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Gateway turn failed: %v", err)
	}

	officialModels := host.getCachedOfficialModels("claude-code")
	if len(officialModels) != 2 || officialModels[0].GetId() != "default" || officialModels[1].GetId() != "opus" {
		t.Fatalf("OfficialModels was polluted by non-official turn! got: %+v", officialModels)
	}

	// 3. Clear global `claude-code` LaunchAlias ("") and switch global track to CUSTOM_GATEWAY:
	//    Existing `conv-frozen-reclaude` MUST NOT lose its frozen `LaunchAlias: "reclaude"` even after cold restart!
	_, err = host.UpsertRuntimeOverride(ctx, connect.NewRequest(&acphostv1.UpsertRuntimeOverrideRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"},
		OverrideConfig: &acphostv1.RuntimeOverrideConfig{
			RuntimeId:        "claude-code",
			DefaultTrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
			LaunchAlias:      "",
			ExecutablePath:   "/global/mutated/bin",
		},
	}))
	if err != nil {
		t.Fatalf("UpsertRuntimeOverride clear global alias: %v", err)
	}
	// Force close session to verify cold-start respawn ALSO uses the conversation's frozen `reclaude` snapshot!
	_, _ = host.CloseSession(ctx, connect.NewRequest(&acphostv1.CloseSessionRequest{
		ConversationId: "conv-frozen-reclaude",
	}))

	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-frozen-reclaude",
		RoundId:           "r-2",
		RuntimeId:         "claude-code",
		PromptText:        "still reclaude?",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Frozen conversation cold-respawn turn failed: %v", err)
	}

	adapter.mu.Lock()
	lastFrozenLaunch := adapter.launches[len(adapter.launches)-1]
	adapter.mu.Unlock()
	if got := lastFrozenLaunch.GetUserOverride().GetLaunchAlias(); got != "reclaude" {
		t.Fatalf("expected frozen conversation to preserve launchAlias='reclaude' after global clear, got %q", got)
	}
	if got := lastFrozenLaunch.GetUserOverride().GetExecutablePath(); got != "" {
		t.Fatalf("expected frozen conversation executablePath='' (isolated from global '/global/mutated/bin'), got %q", got)
	}

	// 4. Derived standalone agent (`claude-code--derived`) must NOT inherit parent's `ExecutablePath` or `DirectBaseUrl`!
	preserveGw := true
	_, err = host.UpsertRuntimeOverride(ctx, connect.NewRequest(&acphostv1.UpsertRuntimeOverrideRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"},
		OverrideConfig: &acphostv1.RuntimeOverrideConfig{
			RuntimeId:                    "claude-code--derived",
			BaseRuntimeId:                "claude-code",
			DisplayName:                  "Standalone Derived",
			DefaultTrackMode:             acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
			PreserveNativeToolsInGateway: &preserveGw,
		},
	}))
	if err != nil {
		t.Fatalf("UpsertRuntimeOverride derived: %v", err)
	}

	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:    "conv-derived-standalone",
		RoundId:           "r-d1",
		RuntimeId:         "claude-code--derived",
		PromptText:        "derived turn",
		ModelId:           "ch1::derived-model",
		TrackMode:         acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("Derived turn failed: %v", err)
	}

	adapter.mu.Lock()
	derivedLaunch := adapter.launches[len(adapter.launches)-1]
	adapter.mu.Unlock()
	if got := derivedLaunch.GetUserOverride().GetExecutablePath(); got != "/global/mutated/bin" {
		t.Fatalf("derived agent should locate global adapter binary '/global/mutated/bin', got %q", got)
	}
	if got := derivedLaunch.GetDirectBaseUrl(); got != "" {
		t.Fatalf("derived agent must NOT inherit parent DirectBaseUrl, got %q", got)
	}
	if derivedLaunch.GetStripNativeTools() {
		t.Fatalf("expected PreserveNativeToolsInGateway=true to set StripNativeTools=false")
	}
	if strings.Contains(derivedLaunch.GetStaticHarnessContract(), "Vantaloom Governed Harness") {
		t.Fatalf("expected PreserveNativeToolsInGateway=true to preserve official prompt without injecting Vantaloom Governed Harness contract, got %q", derivedLaunch.GetStaticHarnessContract())
	}
}
