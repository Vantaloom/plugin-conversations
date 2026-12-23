package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1/model_gatewayv1connect"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

func scopeFor(inherit bool) subagentModelScope {
	return subagentModelScope{
		Inherit: inherit,
		Options: []subagentModelOption{
			{ID: "ch1::gpt-5", Label: "GPT-5 · 渠道 1", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
			{ID: "ch2::haiku", Label: "Haiku · 渠道 2", Efforts: []string{"low", "high"}, DefaultEffort: "low"},
		},
		Unavailable: []string{"ch3::gone"},
		levels: map[string][]string{
			"ch1::gpt-5": {"low", "medium", "high"},
			"ch2::haiku": {"low", "high"},
			"ch9::main":  {"low", "medium", "high", "xhigh"},
		},
	}
}

// E6 B1–B6: the sub-agent's model and effort, or a refusal the agent can act on.
func TestResolveSubagentModel(t *testing.T) {
	cases := []struct {
		name                string
		inherit             bool
		caller, callerEff   string
		reqModel, reqEffort string
		wantModel, wantEff  string
		wantErr             string
	}{
		{"B1 inherit on, nothing named", true, "ch9::main", "high", "", "", "ch9::main", "high", ""},
		{"B1 inherit keyword with effort", true, "ch9::main", "high", "inherit", "xhigh", "ch9::main", "xhigh", ""},
		{"B1 effort not a level of the caller's model", true, "ch9::main", "high", "", "max", "", "", "not one of ch9::main's levels"},
		{"B2 inherit off, caller listed", false, "ch1::gpt-5", "high", "", "", "ch1::gpt-5", "high", ""},
		{"B3 inherit off, caller not listed: first allowed", false, "ch9::main", "high", "", "", "ch1::gpt-5", "medium", ""},
		{"B4 named allowed model, its default", true, "ch9::main", "high", "CH2::HAIKU", "", "ch2::haiku", "low", ""},
		{"B4 named allowed model with effort", true, "ch9::main", "high", "ch1::gpt-5", "high", "ch1::gpt-5", "high", ""},
		{"B5 not a sub-agent model", true, "ch9::main", "high", "ch7::other", "", "", "", "is not one of this conversation's sub-agent models"},
		{"B5 cannot run now", true, "ch9::main", "high", "ch3::gone", "", "", "", "cannot run now"},
		{"B5 naming your own model with inheriting off", false, "ch9::main", "high", "ch9::main", "", "", "", "inheriting it is turned off"},
		{"B2 naming your own listed model with inheriting off", false, "ch1::gpt-5", "high", "ch1::gpt-5", "", "ch1::gpt-5", "high", ""},
		{"B6 effort outside the model's levels", true, "ch9::main", "high", "ch2::haiku", "medium", "", "", "not one of ch2::haiku's levels: low, high"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			model, effort, err := resolveSubagentModel(scopeFor(c.inherit), c.caller, c.callerEff, c.reqModel, c.reqEffort)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("want error containing %q, got model=%q effort=%q err=%v", c.wantErr, model, effort, err)
				}
				return
			}
			if err != nil || model != c.wantModel || effort != c.wantEff {
				t.Fatalf("got %q / %q / %v, want %q / %q", model, effort, err, c.wantModel, c.wantEff)
			}
		})
	}

	// B3 with nothing allowed: refused, saying how to get out of it.
	empty := subagentModelScope{Inherit: false}
	if _, _, err := resolveSubagentModel(empty, "ch9::main", "high", "", ""); err == nil || !strings.Contains(err.Error(), "turn inheriting back on") {
		t.Fatalf("nothing allowed and no inherit: %v", err)
	}
	// B5 refusal lists the options and says inherit is possible.
	if _, _, err := resolveSubagentModel(scopeFor(true), "ch9::main", "", "ch7::other", ""); err == nil ||
		!strings.Contains(err.Error(), "ch1::gpt-5, ch2::haiku") || !strings.Contains(err.Error(), "omit model") {
		t.Fatalf("refusal must list the options: %v", err)
	}
}

// E6 C1/C3/C5: the notice lists the models with their levels, never the caller's current model, and changes only when
// the conversation's settings or the models' availability change.
func TestSubagentModelsNotice(t *testing.T) {
	text := subagentModelsNotice(scopeFor(true))
	for _, want := range []string{"<vantaloom_subagent_models>", "ch1::gpt-5 (GPT-5 · 渠道 1) — effort: low, medium, high (default medium)", "ch2::haiku", "Omit `model`", "1 more allowed model(s) cannot run now"} {
		if !strings.Contains(text, want) {
			t.Fatalf("notice lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "ch9::main") {
		t.Fatal("the notice must not name the caller's model: switching models would change it")
	}
	if noticeFingerprint(text) != noticeFingerprint(subagentModelsNotice(scopeFor(true))) {
		t.Fatal("same settings, same fingerprint")
	}
	if noticeFingerprint(text) == noticeFingerprint(subagentModelsNotice(scopeFor(false))) {
		t.Fatal("turning inheriting off must change the notice")
	}
	off := subagentModelsNotice(subagentModelScope{Inherit: false})
	if !strings.Contains(off, "spawn_subagent will be refused") {
		t.Fatalf("nothing allowed: %s", off)
	}
}

type fakeGateway struct {
	model_gatewayv1connect.ModelGatewayServiceClient
	channels []*mgv1.ModelChannel
}

func (f *fakeGateway) ListModelChannels(context.Context, *connect.Request[mgv1.ListModelChannelsRequest]) (*connect.Response[mgv1.ListModelChannelsResponse], error) {
	return connect.NewResponse(&mgv1.ListModelChannelsResponse{Channels: f.channels}), nil
}

// E6 through the dispatch path: a refused model creates no child and tells the agent why; an allowed one is what
// the child conversation runs on.
func TestSubagentDispatchUsesTheConversationsSubagentModels(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	h.gatewayClient = &fakeGateway{channels: []*mgv1.ModelChannel{{
		ChannelId: "ch1", Name: "渠道 1", Enabled: true,
		UsableModels: []*mgv1.ChannelUsableModel{
			{ModelId: "main", ReasoningMode: "levels", ReasoningEffortLevels: []string{"low", "high"}, DefaultReasoningEffort: "high"},
			{ModelId: "small", ReasoningMode: "levels", ReasoningEffortLevels: []string{"low", "medium"}, DefaultReasoningEffort: "low"},
		},
	}}}
	store.convs["top"] = &conversationsv1.ConversationItem{
		Id: "top", Runtime: "vantaloom--x", TrackMode: "custom",
		AllowedModelIds: []string{"ch1::main", "ch1::small"}, AllowedModelsInitialized: true,
		SubagentModelIds: []string{"ch1::small"}, SubagentInheritDisabled: true,
	}
	tmpl := &acphostv1.StartTurnRequest{ModelId: "ch1::main", Effort: "high"}

	_, err := h.runSubagent(context.Background(), subagentSpec{parentID: "top", parentEventID: "tc-1", template: tmpl, title: "x", prompt: "y", model: "ch1::main"})
	var refused *subagentModelRefusal
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "ch1::small") {
		t.Fatalf("inherit off, caller not a sub-agent model, named it: want a refusal listing ch1::small, got %v", err)
	}
	if childOf(store, "top") != nil {
		t.Fatal("a refused dispatch must not create a child conversation")
	}

	// Omitted model with inheriting off: the first allowed sub-agent model with its default effort.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = h.runSubagent(ctx, subagentSpec{parentID: "top", parentEventID: "tc-2", template: tmpl, title: "x", prompt: "y", background: true})
	child := childOf(store, "top")
	if child == nil {
		t.Fatal("no child conversation")
	}
	if child.GetActiveModelId() != "ch1::small" || child.GetActiveEffort() != "low" {
		t.Fatalf("child runs on %q / %q, want ch1::small / low", child.GetActiveModelId(), child.GetActiveEffort())
	}
	if !child.GetAllowedModelsInitialized() || child.GetSubagentInheritDisabled() != true {
		t.Fatalf("the child carries the parent's model settings: %+v", child)
	}
}

// E6 D: an external agent's launch gets the conversation's sub-agent models only on the gateway track, for top-level
// conversations with sub-agent models, and never for the Vantaloom agent; the notice states the launched mapping.
func TestSubagentLaunchForExternalAgents(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	mountBuiltinAdapter(t, h)
	h.gatewayClient = &fakeGateway{channels: []*mgv1.ModelChannel{{
		ChannelId: "ch1", Name: "渠道 1", Enabled: true,
		UsableModels: []*mgv1.ChannelUsableModel{{ModelId: "small", DisplayName: "Small"}, {ModelId: "main"}},
	}}}
	store.convs["cc"] = &conversationsv1.ConversationItem{
		Id: "cc", Runtime: "claude-code--x", AllowedModelIds: []string{"ch1::main", "ch1::small"}, AllowedModelsInitialized: true,
		SubagentModelIds: []string{"ch1::small"}, SubagentInheritDisabled: true,
	}
	store.convs["plain"] = &conversationsv1.ConversationItem{Id: "plain", Runtime: "claude-code--x"}
	gateway := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	ov := persistedOverridesState{}

	sub, err := h.conversationLaunchFor(context.Background(), &acphostv1.StartTurnRequest{ConversationId: "cc", RuntimeId: "claude-code", TrackMode: gateway}, ov)
	if err != nil || len(sub.ids) != 1 || sub.ids[0] != "ch1::small" || !sub.inheritOff || sub.key == "" {
		t.Fatalf("gateway CC conversation: %+v %v", sub, err)
	}
	for name, req := range map[string]*acphostv1.StartTurnRequest{
		"official track":      {ConversationId: "cc", RuntimeId: "claude-code", TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION},
		"direct track":        {ConversationId: "cc", RuntimeId: "claude-code", TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT},
		"vantaloom agent":     {ConversationId: "cc", RuntimeId: "vantaloom", TrackMode: gateway},
		"no sub-agent models": {ConversationId: "plain", RuntimeId: "claude-code", TrackMode: gateway},
	} {
		if sub, err := h.conversationLaunchFor(context.Background(), req, ov); err != nil || sub.key != "" {
			t.Fatalf("%s: nothing wired, got %+v %v", name, sub, err)
		}
	}

	s := &managedACPSession{host: h, conversationID: "cc", runtimeID: "claude-code--x",
		subagentAliases: []*acphostv1.SubagentModelAlias{{Alias: "opus", ModelId: "ch1::small"}}, subagentDefault: "ch1::small"}
	text, ok, err := s.subagentModelsTurnContext(context.Background())
	if err != nil || !ok || !strings.Contains(text, "opus = Small · 渠道 1 (ch1::small)") || !strings.Contains(text, "turned off") {
		t.Fatalf("alias notice: ok=%v err=%v\n%s", ok, err, text)
	}
}

// E6: the launch carries the conversation's own model list on the gateway and direct tracks (an adapter that writes a
// model list into the agent's config uses only these); an older conversation without a list is not limited, and the
// official track gets nothing.
func TestConversationModelsLaunch(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	store.convs["own"] = &conversationsv1.ConversationItem{Id: "own", Runtime: "antigravity--x",
		AllowedModelIds: []string{"ch2::b", " ch1::a ", "ch2::b"}, AllowedModelsInitialized: true}
	store.convs["none"] = &conversationsv1.ConversationItem{Id: "none", Runtime: "antigravity--x", AllowedModelsInitialized: true}
	store.convs["old"] = &conversationsv1.ConversationItem{Id: "old", Runtime: "antigravity--x"}
	ov := persistedOverridesState{}
	launch := func(conv string, track acphostv1.AgentTrackMode) conversationModels {
		t.Helper()
		cl, err := h.conversationLaunchFor(context.Background(), &acphostv1.StartTurnRequest{ConversationId: conv, RuntimeId: "antigravity", TrackMode: track}, ov)
		if err != nil {
			t.Fatal(err)
		}
		return cl.models
	}
	gateway, direct := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT
	for _, track := range []acphostv1.AgentTrackMode{gateway, direct} {
		m := launch("own", track)
		if !m.restricted || !slices.Equal(m.ids, []string{"ch1::a", "ch2::b"}) || m.key != "only|ch1::a,ch2::b" {
			t.Fatalf("%v: %+v", track, m)
		}
	}
	if m := launch("none", gateway); !m.restricted || len(m.ids) != 0 || m.key == "" {
		t.Fatalf("an empty list is a list (no models): %+v", m)
	}
	if m := launch("old", gateway); m.restricted || m.key != "" {
		t.Fatalf("an older conversation without a list is not limited: %+v", m)
	}
	if m := launch("own", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION); m.restricted || m.key != "" {
		t.Fatalf("the official track gets nothing: %+v", m)
	}
}

// E6 D: the conversation's named sub-agent slots (Antigravity tiers) reach the launch only for sub-agent models that
// can run now, and a change to them changes the launch key (the agent restarts before its next turn).
func TestSubagentSlotsReachTheLaunch(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	h.gatewayClient = &fakeGateway{channels: []*mgv1.ModelChannel{{
		ChannelId: "ch1", Name: "渠道 1", Enabled: true,
		UsableModels: []*mgv1.ChannelUsableModel{{ModelId: "big"}, {ModelId: "small"}},
	}}}
	store.convs["agy"] = &conversationsv1.ConversationItem{
		Id: "agy", Runtime: "antigravity--x", AllowedModelIds: []string{"ch1::big", "ch1::small", "ch9::gone"}, AllowedModelsInitialized: true,
		SubagentModelIds:   []string{"ch1::big", "ch1::small", "ch9::gone"},
		SubagentModelSlots: map[string]string{"pro": "ch1::big", "flash": "ch9::gone"},
	}
	req := &acphostv1.StartTurnRequest{ConversationId: "agy", RuntimeId: "antigravity", TrackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	first, err := h.conversationLaunchFor(context.Background(), req, persistedOverridesState{})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.slots) != 1 || first.slots["pro"] != "ch1::big" {
		t.Fatalf("slots for models that can run now only: %v", first.slots)
	}
	if len(first.infos) != 2 || first.infos[0].GetId() != "ch1::big" {
		t.Fatalf("model details in id order: %v", first.infos)
	}
	store.convs["agy"].SubagentModelSlots = map[string]string{"pro": "ch1::small"}
	second, err := h.conversationLaunchFor(context.Background(), req, persistedOverridesState{})
	if err != nil {
		t.Fatal(err)
	}
	if second.key == first.key {
		t.Fatal("a slot change changes the launch key")
	}
}

// L40: an external agent whose sub-agents are Vantaloom's own (spawn_subagent run by the host — pi) gets the notice
// like the Vantaloom agent and nothing wired into its config; and every launch carries the details of the
// conversation's models (or of the turn's model for a conversation without a list) for adapters that write them.
func TestHostSubagentAgentsAndModelDetails(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	mux := http.NewServeMux()
	path, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID: "builtin.acp-pi", RuntimeID: "pi", DisplayName: "pi", DispatchesHostSubagents: true,
		ResolveExecutable: func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return "", false },
	}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h.SetDirectAdapter("pi", acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL))
	h.gatewayClient = &fakeGateway{channels: []*mgv1.ModelChannel{{
		ChannelId: "ch1", Name: "渠道 1", Enabled: true,
		UsableModels: []*mgv1.ChannelUsableModel{
			{ModelId: "big", DisplayName: "Big", ContextWindow: 200000, MaxOutputTokens: 32000, SupportsVision: true,
				ReasoningMode: "levels", ReasoningEffortLevels: []string{"low", "high"}, DefaultReasoningEffort: "high"},
			{ModelId: "small"},
		},
	}}}
	store.convs["pi"] = &conversationsv1.ConversationItem{Id: "pi", Runtime: "pi--x",
		AllowedModelIds: []string{"ch1::big", "ch1::small", "ch9::gone"}, AllowedModelsInitialized: true, SubagentModelIds: []string{"ch1::small"}}
	store.convs["old"] = &conversationsv1.ConversationItem{Id: "old", Runtime: "pi--x"}
	gateway := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY

	cl, err := h.conversationLaunchFor(context.Background(), &acphostv1.StartTurnRequest{ConversationId: "pi", RuntimeId: "pi", TrackMode: gateway}, persistedOverridesState{})
	if err != nil {
		t.Fatal(err)
	}
	if cl.key != "" || len(cl.ids) != 0 {
		t.Fatalf("nothing is wired into the config of an agent whose sub-agents the host runs: %+v", cl)
	}
	infos := cl.models.infos
	if len(infos) != 3 || infos[0].GetId() != "ch1::big" || infos[0].GetContextWindow() != 200000 || infos[0].GetMaxOutputTokens() != 32000 ||
		!infos[0].GetSupportsVision() || !slices.Equal(infos[0].GetEfforts(), []string{"low", "high"}) || infos[0].GetLabel() != "Big · 渠道 1" {
		t.Fatalf("details %+v", infos)
	}
	if infos[2].GetId() != "ch9::gone" || infos[2].GetContextWindow() != 0 {
		t.Fatalf("a model the gateway no longer has keeps only its id: %+v", infos[2])
	}
	old, err := h.conversationLaunchFor(context.Background(), &acphostv1.StartTurnRequest{ConversationId: "old", RuntimeId: "pi", TrackMode: gateway, ModelId: "ch1::small"}, persistedOverridesState{})
	if err != nil || len(old.models.infos) != 1 || old.models.infos[0].GetId() != "ch1::small" {
		t.Fatalf("a conversation without a list gets its turn's model: %+v %v", old.models.infos, err)
	}

	s := &managedACPSession{host: h, conversationID: "pi", runtimeID: "pi--x", hostSubagents: h.dispatchesHostSubagents(context.Background(), "pi", nil)}
	text, ok, err := s.subagentModelsTurnContext(context.Background())
	if err != nil || !ok || !strings.Contains(text, "ch1::small") {
		t.Fatalf("notice: ok=%v err=%v\n%s", ok, err, text)
	}
}
