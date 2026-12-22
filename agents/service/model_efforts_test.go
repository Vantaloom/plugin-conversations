package service

import (
	"context"
	"encoding/json"
	"fmt"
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

// L87: a fake Antigravity shaped like agy 1.5.x's ACP session config (L87 做法): models are families in an
// `id: "model"` select (grouped here), the thinking level is a `thought_level` select holding the CURRENT family's
// levels — Neon four levels (default high), Carbon three (default medium), Flash Lite none. Switching the model resets
// the level to the new family's default; a level the family does not offer is refused, as agy does. Carbon's switch
// replies `{}` and reports its state with config_option_update instead. Every call is logged to FAKE_AGY_LOG.

type fakeAgyFamily struct {
	id, name string
	levels   []string
	def      string
}

var fakeAgyFamilies = []fakeAgyFamily{
	{id: "gemini-4-neon", name: "Gemini 4 Neon", levels: []string{"low", "medium", "high", "xhigh"}, def: "high"},
	{id: "gemini-4-carbon", name: "Gemini 4 Carbon", levels: []string{"low", "medium", "high"}, def: "medium"},
	{id: "gemini-3.1-flash-lite", name: "Gemini 3.1 Flash Lite"},
}

func fakeAgyFamilyOf(id string) (fakeAgyFamily, bool) {
	for _, f := range fakeAgyFamilies {
		if f.id == id {
			return f, true
		}
	}
	return fakeAgyFamily{}, false
}

func fakeAgyConfigOptions(model, level string) []acp.SessionConfigOption {
	var choices []acp.SessionConfigChoice
	for _, f := range fakeAgyFamilies {
		choices = append(choices, acp.SessionConfigChoice{Value: f.id, Name: f.name})
	}
	opts := []acp.SessionConfigOption{
		{ID: "mode", Name: "Mode", Category: "mode", Type: "select", CurrentValue: "default",
			Options: []acp.SessionConfigChoice{{Value: "default", Name: "Default"}}},
		{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: model,
			Options: []acp.SessionConfigChoice{{Group: "gemini", Name: "Gemini", Options: choices}}},
	}
	if f, _ := fakeAgyFamilyOf(model); len(f.levels) > 0 {
		var lv []acp.SessionConfigChoice
		for _, l := range f.levels {
			lv = append(lv, acp.SessionConfigChoice{Value: l, Name: strings.ToUpper(l[:1]) + l[1:]})
		}
		opts = append(opts, acp.SessionConfigOption{ID: "thought_level", Name: "Thinking Level", Category: "thought_level",
			Type: "select", CurrentValue: level, Options: lv})
	}
	return opts
}

func TestHelperFakeAgyModelFamilies(t *testing.T) {
	if os.Getenv("FAKE_AGY") != "1" {
		return
	}
	logPath := os.Getenv("FAKE_AGY_LOG")
	var logMu sync.Mutex
	logCall := func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
	peer := acp.NewPeer(os.Stdin, os.Stdout)
	var mu sync.Mutex
	model, level := "gemini-4-neon", "high"
	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		caps := &acp.AgentCapabilities{}
		return acp.InitializeResult{ProtocolVersion: acp.V1ProtocolVersion(), AgentInfo: acp.PeerInfo{Name: "fake-agy", Version: "1.5.28"},
			AgentCapabilities: caps, Capabilities: caps}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(_ context.Context, _ json.RawMessage) (any, error) {
		logCall("session/new")
		mu.Lock()
		defer mu.Unlock()
		return acp.SessionNewResult{SessionID: "agy-sess", ConfigOptions: fakeAgyConfigOptions(model, level)}, nil
	})
	peer.Handle(acp.MethodSessionSetConfig, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionSetConfigOptionParams
		_ = json.Unmarshal(raw, &p)
		val, _ := p.Value.(string)
		logCall("set " + p.ConfigID + "=" + val)
		mu.Lock()
		defer mu.Unlock()
		switch p.ConfigID {
		case "model":
			f, ok := fakeAgyFamilyOf(val)
			if !ok {
				return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "unknown model " + val}
			}
			model, level = f.id, f.def
			if f.id == "gemini-4-carbon" {
				_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": "agy-sess", "update": map[string]any{
					"sessionUpdate": "config_option_update", "configOptions": fakeAgyConfigOptions(model, level)}})
				return map[string]any{}, nil
			}
		case "thought_level":
			f, _ := fakeAgyFamilyOf(model)
			if !slices.Contains(f.levels, val) {
				return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: fmt.Sprintf("Thinking level %q is not offered for model %q", val, model)}
			}
			level = val
		default:
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "unknown config option " + p.ConfigID}
		}
		return map[string]any{"configOptions": fakeAgyConfigOptions(model, level)}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		logCall("prompt model=" + model + " level=" + level)
		mu.Unlock()
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")}})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})
	_ = peer.Serve(context.Background())
	os.Exit(0)
}

type fakeAgyAdapter struct {
	acp_hostv1connect.UnimplementedAcpAdapterServiceHandler
	testBin, logPath string
}

func (a *fakeAgyAdapter) DescribeAdapter(context.Context, *connect.Request[acphostv1.DescribeAdapterRequest]) (*connect.Response[acphostv1.DescribeAdapterResponse], error) {
	return connect.NewResponse(&acphostv1.DescribeAdapterResponse{Runtime: &acphostv1.AgentRuntimeDescriptor{
		Id: "fakeagy", Name: "Fake agy", Kind: acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_ACP, Installed: true,
		ResolvedPath: a.testBin, SupportsOfficialSubscription: true, OfficialSubscriptionDetected: true,
	}}), nil
}

func (a *fakeAgyAdapter) PrepareLaunch(context.Context, *connect.Request[acphostv1.PrepareLaunchRequest]) (*connect.Response[acphostv1.PrepareLaunchResponse], error) {
	return connect.NewResponse(&acphostv1.PrepareLaunchResponse{Plan: &acphostv1.AcpLaunchPlan{
		ExecutablePath:     a.testBin,
		Args:               []string{"-test.run=^TestHelperFakeAgyModelFamilies$"},
		Env:                []string{"FAKE_AGY=1", "FAKE_AGY_LOG=" + a.logPath},
		SessionNewMetaJson: "{}",
		RelayStrategy:      acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF,
		EffectiveTrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	}}), nil
}

func newFakeAgyHost(t *testing.T) (*Handler, *fullRelayConvStore, string) {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "agy-calls.log")
	store := newFullRelayConvStore()
	mux := http.NewServeMux()
	cPath, cHandler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(cPath, cHandler)
	hPath, hHandler := harnessv1connect.NewHarnessServiceHandler(newTestHarnessStub())
	mux.Handle(hPath, hHandler)
	aPath, aHandler := acp_hostv1connect.NewAcpAdapterServiceHandler(&fakeAgyAdapter{testBin: selfExe, logPath: logPath})
	mux.Handle(aPath, aHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	host, err := NewHandler(t.TempDir(), Options{
		SessionFiles:  testSessionFiles(t),
		ConvClient:    conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		HarnessClient: harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"fakeagy": acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host, store, logPath
}

func readFakeAgyLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func officialModelByID(models []*acphostv1.OfficialModelOption, id string) *acphostv1.OfficialModelOption {
	for _, m := range models {
		if m.GetId() == id {
			return m
		}
	}
	return nil
}

func TestProbeRuntimeModels_SwitchesThroughAgyFamiliesForTheirLevels(t *testing.T) {
	ctx := agentTestContext(t)
	host, _, logPath := newFakeAgyHost(t)

	res, err := host.ProbeRuntimeModels(ctx, connect.NewRequest(&acphostv1.ProbeRuntimeModelsRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, RuntimeId: "fakeagy",
		TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	}))
	if err != nil {
		t.Fatalf("ProbeRuntimeModels: %v", err)
	}
	if w := res.Msg.GetWarningMessage(); w != "" {
		t.Fatalf("every switch worked, no warning expected: %q", w)
	}
	models := res.Msg.GetOfficialModels()
	want := map[string]struct {
		levels []string
		def    string
	}{
		"gemini-4-neon":         {[]string{"low", "medium", "high", "xhigh"}, "high"},
		"gemini-4-carbon":       {[]string{"low", "medium", "high"}, "medium"},
		"gemini-3.1-flash-lite": {nil, ""},
	}
	if len(models) != len(want) {
		t.Fatalf("models: %+v", models)
	}
	for id, w := range want {
		m := officialModelByID(models, id)
		if m == nil || !m.GetEffortsReported() || !slices.Equal(m.GetSupportedEfforts(), w.levels) || m.GetDefaultEffort() != w.def {
			t.Fatalf("%s: want levels %v default %q reported, got %+v", id, w.levels, w.def, m)
		}
	}
	if !officialModelByID(models, "gemini-4-neon").GetIsDefault() {
		t.Fatal("the model the agent started on stays the default model")
	}

	calls := readFakeAgyLog(t, logPath)
	wantCalls := []string{
		"session/new",
		"set model=gemini-4-carbon",
		"set model=gemini-3.1-flash-lite",
		"set model=gemini-4-neon",
		"set thought_level=high",
	}
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("config calls only, each other model once, then back to the start:\n got %q\nwant %q", calls, wantCalls)
	}

	// The runtime list carries the same levels (persisted).
	rtList, err := host.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{Target: &commonv1.NodeTarget{NodeId: "local"}}))
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(rtList.Msg.GetRuntimes(), func(r *acphostv1.AgentRuntimeDescriptor) bool { return r.GetId() == "fakeagy" })
	if idx < 0 {
		t.Fatal("fakeagy not listed")
	}
	carbon := officialModelByID(rtList.Msg.GetRuntimes()[idx].GetOfficialModels(), "gemini-4-carbon")
	if carbon == nil || carbon.GetDefaultEffort() != "medium" || len(carbon.GetSupportedEfforts()) != 3 {
		t.Fatalf("ListAgentRuntimes carbon: %+v", carbon)
	}
}

func TestOfficialTurn_SendsTheAgentsThoughtLevelOnlyWhenOffered(t *testing.T) {
	ctx := agentTestContext(t)
	host, store, logPath := newFakeAgyHost(t)
	if _, err := host.ProbeRuntimeModels(ctx, connect.NewRequest(&acphostv1.ProbeRuntimeModelsRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, RuntimeId: "fakeagy",
		TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	})); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(logPath)

	ws := filepath.Join(t.TempDir(), "ws")
	_ = os.MkdirAll(ws, 0o755)
	convID := "conv-agy-levels"
	_, _ = store.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: convID, Title: "agy levels", Runtime: "fakeagy", WorkspaceRoots: []string{ws},
	}))
	turn := func(model, effort string) {
		t.Helper()
		r, _ := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{ConversationId: convID, Text: "hi"}))
		if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: convID, RoundId: r.Msg.GetRound().GetRoundId(), RuntimeId: "fakeagy",
			WorkspaceRoots: []string{ws}, PromptText: "hi", ModelId: model, Effort: effort,
			TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION, WaitUntilComplete: true,
		})); err != nil {
			t.Fatalf("turn %s/%s: %v", model, effort, err)
		}
	}
	// Carbon has no xhigh (stale composer state): not sent — agy would refuse it and fail the turn.
	turn("gemini-4-carbon", "xhigh")
	// Neon offers xhigh: sent on agy's own option id.
	turn("gemini-4-neon", "xhigh")

	calls := readFakeAgyLog(t, logPath)
	wantCalls := []string{
		"session/new",
		"set model=gemini-4-carbon",
		"prompt model=gemini-4-carbon level=medium",
		"set model=gemini-4-neon",
		"set thought_level=xhigh",
		"prompt model=gemini-4-neon level=xhigh",
	}
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("turn config calls:\n got %q\nwant %q", calls, wantCalls)
	}
	// The session's own choice (xhigh) does not become Neon's default.
	neon, ok := host.officialModelEntry("fakeagy", "", "gemini-4-neon")
	if !ok || neon.DefaultEffort != "high" || len(neon.Efforts) != 4 {
		t.Fatalf("neon after a live xhigh: %+v", neon)
	}
}

func TestDiscoveredModels_PersistRoundTripAndMerge(t *testing.T) {
	dir := t.TempDir()
	open := func() *Handler {
		h, err := NewHandler(dir, Options{SessionFiles: testSessionFiles(t)})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	h.recordDiscoveredModels("rt", []acp.DiscoveredModel{
		{ID: "neon", Label: "Neon", IsDefault: true, Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high", EffortsReported: true},
		{ID: "lite", Label: "Lite", EffortsReported: true},
		{ID: "old", Label: "Old"},
	})
	_ = h.Close()

	h = open()
	defer func() { _ = h.Close() }()
	got := h.getCachedOfficialModels("rt")
	if len(got) != 3 {
		t.Fatalf("reopened: %+v", got)
	}
	if n := got[0]; !n.GetEffortsReported() || !slices.Equal(n.GetSupportedEfforts(), []string{"low", "medium", "high", "xhigh"}) || n.GetDefaultEffort() != "high" {
		t.Fatalf("neon round trip: %+v", n)
	}
	if l := got[1]; !l.GetEffortsReported() || len(l.GetSupportedEfforts()) != 0 {
		t.Fatalf("reported without levels survives as reported: %+v", l)
	}
	if o := got[2]; o.GetEffortsReported() {
		t.Fatalf("unknown stays unknown: %+v", o)
	}
	// Proto -> persisted -> proto (the direct-endpoint list goes this way) keeps the fields.
	back := persistedModelsToProto(protoModelsToPersisted(got))
	for i := range got {
		if !slices.Equal(back[i].GetSupportedEfforts(), got[i].GetSupportedEfforts()) || back[i].GetDefaultEffort() != got[i].GetDefaultEffort() || back[i].GetEffortsReported() != got[i].GetEffortsReported() {
			t.Fatalf("proto round trip %d: %+v vs %+v", i, back[i], got[i])
		}
	}

	// A mid-session snapshot (levels, no default) and a list that says nothing about a model keep what was learned.
	h.recordDiscoveredModels("rt", []acp.DiscoveredModel{
		{ID: "neon", Label: "Neon", Efforts: []string{"low", "medium", "high", "xhigh", "max"}, EffortsReported: true},
		{ID: "lite", Label: "Lite"},
		{ID: "old", Label: "Old"},
	})
	got = h.getCachedOfficialModels("rt")
	if n := got[0]; len(n.GetSupportedEfforts()) != 5 || n.GetDefaultEffort() != "high" {
		t.Fatalf("new levels, old default kept while offered: %+v", n)
	}
	if l := got[1]; !l.GetEffortsReported() {
		t.Fatalf("an unreported model keeps its earlier report: %+v", l)
	}
	h.recordDiscoveredModels("rt", []acp.DiscoveredModel{{ID: "neon", Label: "Neon", Efforts: []string{"low", "medium"}, EffortsReported: true}})
	if n := h.getCachedOfficialModels("rt")[0]; n.GetDefaultEffort() != "" {
		t.Fatalf("a default no longer offered is dropped: %+v", n)
	}
}
