package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	mcpv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1/agent_mcpv1connect"
	"vantaloom.dev/sdk/go/acp"
)

// ── fakes ─────────────────────────────────────────────────────────────────────────────────────

type fakeTurnContext struct {
	mu   sync.Mutex
	fp   string
	text string
	err  error
	asks int
	// turn: this turn's text it gives; lastPrompt: the message it was handed.
	turn       string
	lastPrompt string
}

func (f *fakeTurnContext) set(fp, text string) {
	f.mu.Lock()
	f.fp, f.text = fp, text
	f.mu.Unlock()
}

func (f *fakeTurnContext) ProvideTurnContext(_ context.Context, req *connect.Request[acphostv1.ProvideTurnContextRequest]) (*connect.Response[acphostv1.ProvideTurnContextResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks++
	f.lastPrompt = req.Msg.GetPromptText()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{Fingerprint: f.fp, Text: f.text, TurnText: f.turn}), nil
}

type fakeAgentMCP struct {
	agent_mcpv1connect.AgentMcpServiceClient
	mu    sync.Mutex
	tools []*mcpv1.ConversationMcpTool
	fp    string
	calls []string
}

func (f *fakeAgentMCP) setTools(fp string, tools ...*mcpv1.ConversationMcpTool) {
	f.mu.Lock()
	f.fp, f.tools = fp, tools
	f.mu.Unlock()
}

func (f *fakeAgentMCP) ListConversationTools(_ context.Context, _ *connect.Request[mcpv1.ListConversationToolsRequest]) (*connect.Response[mcpv1.ListConversationToolsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&mcpv1.ListConversationToolsResponse{Tools: f.tools, Fingerprint: f.fp}), nil
}

func (f *fakeAgentMCP) CallConversationTool(_ context.Context, req *connect.Request[mcpv1.CallConversationToolRequest]) (*connect.Response[mcpv1.CallConversationToolResponse], error) {
	f.mu.Lock()
	f.calls = append(f.calls, req.Msg.GetServerName()+"/"+req.Msg.GetToolName())
	f.mu.Unlock()
	return connect.NewResponse(&mcpv1.CallConversationToolResponse{ContentText: "mcp says hi"}), nil
}

type fakeHarness struct {
	harnessv1connect.HarnessServiceClient
	mu     sync.Mutex
	grants []string
	deny   bool
	// lastCall: the last Vantaloom tool call it ran.
	lastCall *harnessv1.CallCapabilityToolRequest
}

func (f *fakeHarness) ListCapabilityTools(context.Context, *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{Tools: []*harnessv1.CapabilityToolDescriptor{
		{Name: "vantaloom_read_file", InputSchemaJson: `{"type":"object"}`},
		{Name: "vantaloom_update_memory", InputSchemaJson: `{"type":"object"}`, CrossAgent: true},
	}}), nil
}

func (f *fakeHarness) CheckActionGrant(_ context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = append(f.grants, req.Msg.GetScopeKey())
	if f.deny {
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: false, Reason: "user said no"}), nil
	}
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

func (f *fakeHarness) CallCapabilityTool(_ context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	f.mu.Lock()
	f.lastCall = req.Msg
	f.mu.Unlock()
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{ContentText: "harness ran " + req.Msg.GetToolName()}), nil
}

func newCapabilityHandler(t *testing.T, skills, memory *fakeTurnContext, mcp *fakeAgentMCP, har *fakeHarness) *Handler {
	t.Helper()
	tc := map[string]acp_hostv1connect.AgentTurnContextServiceClient{}
	if skills != nil {
		tc["skills"] = skills
	}
	if memory != nil {
		tc["memory"] = memory
	}
	opts := Options{SessionFiles: testSessionFiles(t), TurnContexts: tc}
	if mcp != nil {
		opts.AgentMCP = mcp
	}
	if har != nil {
		opts.HarnessClient = har
	}
	h, err := NewHandler(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func toolNames(specs []acp.ToolSpec) []string {
	var out []string
	for _, s := range specs {
		out = append(out, s.Name)
	}
	slices.Sort(out)
	return out
}

// ── turn context ──────────────────────────────────────────────────────────────────────────────

func TestTurnContextInjectedOnlyWhenChangedPerAgentProcess(t *testing.T) {
	skills := &fakeTurnContext{}
	memory := &fakeTurnContext{}
	h := newCapabilityHandler(t, skills, memory, nil, nil)
	sess := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	ctx := context.Background()

	// Nothing installed: nothing appended.
	if text, err := sess.turnContextText(ctx, ""); err != nil || text != "" {
		t.Fatalf("empty: %q %v", text, err)
	}
	skills.set("s1", "<vantaloom_skills>A</vantaloom_skills>")
	memory.set("m1", "<vantaloom_memory>M</vantaloom_memory>")
	text, err := sess.turnContextText(ctx, "")
	if err != nil || !strings.Contains(text, "<vantaloom_skills>A") || !strings.Contains(text, "<vantaloom_memory>M") {
		t.Fatalf("first turn: %q %v", text, err)
	}
	if strings.Index(text, "vantaloom_skills") > strings.Index(text, "vantaloom_memory") {
		t.Fatal("skills come before memory")
	}
	// Unchanged: the same process is not told again.
	if text, _ := sess.turnContextText(ctx, ""); text != "" {
		t.Fatalf("unchanged must not repeat: %q", text)
	}
	// Only memory changed.
	memory.set("m2", "<vantaloom_memory>M2</vantaloom_memory>")
	if text, _ := sess.turnContextText(ctx, ""); strings.Contains(text, "skills") || !strings.Contains(text, "M2") {
		t.Fatalf("only memory: %q", text)
	}
	// Skills removed: the agent is told the earlier list is gone.
	skills.set("", "<vantaloom_skills>none</vantaloom_skills>")
	if text, _ := sess.turnContextText(ctx, ""); !strings.Contains(text, "none") {
		t.Fatalf("emptied: %q", text)
	}
	// A new process (restart, rollback, fork) is told everything non-empty again.
	fresh := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT}
	if text, _ := fresh.turnContextText(ctx, ""); strings.Contains(text, "skills") || !strings.Contains(text, "M2") {
		t.Fatalf("new process: %q", text)
	}
}

func TestTurnContextSkipsOfficialAndProbesAndFailsOnProviderError(t *testing.T) {
	skills := &fakeTurnContext{}
	skills.set("s1", "<vantaloom_skills>A</vantaloom_skills>")
	h := newCapabilityHandler(t, skills, nil, nil, nil)
	official := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION}
	if text, _ := official.turnContextText(context.Background(), ""); text != "" || skills.asks != 0 {
		t.Fatalf("official subscription gets nothing and is not even asked: %q asks=%d", text, skills.asks)
	}
	probe := &managedACPSession{host: h, conversationID: "_probe_models_x", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	if text, _ := probe.turnContextText(context.Background(), ""); text != "" {
		t.Fatalf("model probes get nothing: %q", text)
	}
	skills.err = connect.NewError(connect.CodeInternal, errors.New("disk on fire"))
	sess := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	if _, err := sess.turnContextText(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("a failing provider fails the turn, got %v", err)
	}
	skills.err = connect.NewError(connect.CodeUnavailable, errors.New("capability provider unavailable: agent.turn-context.skills"))
	if text, err := sess.turnContextText(context.Background(), ""); err != nil || text != "" {
		t.Fatalf("a switched-off plugin contributes nothing: %q %v", text, err)
	}
	// An agent that was told the skills hears once that they no longer apply when the plugin is switched off.
	skills.err = nil
	told := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY}
	if text, _ := told.turnContextText(context.Background(), ""); !strings.Contains(text, "<vantaloom_skills>A") {
		t.Fatalf("first turn: %q", text)
	}
	skills.err = connect.NewError(connect.CodeUnavailable, errors.New("capability provider unavailable: agent.turn-context.skills"))
	if text, _ := told.turnContextText(context.Background(), ""); !strings.Contains(text, "No longer provided") {
		t.Fatalf("switched off after telling: %q", text)
	}
	if text, _ := told.turnContextText(context.Background(), ""); text != "" {
		t.Fatalf("said once only: %q", text)
	}
}

// ── MCP aggregation ───────────────────────────────────────────────────────────────────────────

func mcpTool(server, tool string, readOnly bool) *mcpv1.ConversationMcpTool {
	return &mcpv1.ConversationMcpTool{
		ExposedName: server + "__" + tool, Scope: mcpv1.McpScope_MCP_SCOPE_SYSTEM, ServerName: server, ToolName: tool,
		InputSchemaJson: `{"type":"object"}`, ReadOnly: readOnly,
	}
}

func TestMountListsByScopeAndViewIsFrozenUntilNextTurn(t *testing.T) {
	mcp := &fakeAgentMCP{}
	mcp.setTools("v1", mcpTool("gh", "search", true))
	h := newCapabilityHandler(t, nil, nil, mcp, &fakeHarness{})
	ctx := context.Background()
	if _, err := h.refreshMCPView(ctx, "c1", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY); err != nil {
		t.Fatal(err)
	}
	inv := &harnessMCPInvoker{host: h}
	h.setMountScope("gw", mountScope{})
	h.setMountScope("direct", mountScope{crossAgentOnly: true})
	h.setMountScope("official", mountScope{none: true})

	list := func(server string) []string {
		specs, err := inv.ListTools(ctx, acp.ToolCallContext{ServerID: server, ConversationID: "c1"})
		if err != nil {
			t.Fatal(err)
		}
		return toolNames(specs)
	}
	if got := strings.Join(list("gw"), ","); got != "gh__search,vantaloom_read_file,vantaloom_update_memory" {
		t.Fatalf("gateway mount: %s", got)
	}
	if got := strings.Join(list("direct"), ","); got != "gh__search,vantaloom_update_memory" {
		t.Fatalf("direct mount (cross-agent only): %s", got)
	}
	if got := list("official"); len(got) != 0 {
		t.Fatalf("official mount lists nothing: %v", got)
	}

	// A server installed meanwhile does not show up until the conversation's next user turn.
	mcp.setTools("v2", mcpTool("gh", "search", true), mcpTool("db", "query", false))
	if got := strings.Join(list("gw"), ","); strings.Contains(got, "db__query") {
		t.Fatalf("view must stay frozen mid-turn: %s", got)
	}
	if _, err := h.refreshMCPView(ctx, "c1", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(list("gw"), ","); !strings.Contains(got, "db__query") {
		t.Fatalf("next turn sees the new server: %s", got)
	}
	// Official subscription mounts the installed servers too (G6: like an MCP server the user adds); model probes
	// do not even ask builtin.agent-mcp.
	view, _ := h.refreshMCPView(ctx, "c2", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION)
	if view.fingerprint == "" || len(view.tools) == 0 {
		t.Fatalf("official view: %+v", view)
	}
	probe, _ := h.refreshMCPView(ctx, "_probe_models_x", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if probe.fingerprint != "" || len(probe.tools) != 0 {
		t.Fatalf("probe view: %+v", probe)
	}
}

// Like Claude Code, every installed-server tool call goes through approval (readOnlyHint does not skip it).
func TestInstalledToolCallsGoThroughApproval(t *testing.T) {
	mcp := &fakeAgentMCP{}
	mcp.setTools("v1", mcpTool("gh", "search", true), mcpTool("gh", "create_issue", false))
	har := &fakeHarness{}
	h := newCapabilityHandler(t, nil, nil, mcp, har)
	ctx := context.Background()
	if _, err := h.refreshMCPView(ctx, "c1", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY); err != nil {
		t.Fatal(err)
	}
	inv := &harnessMCPInvoker{host: h}
	h.setMountScope("gw", mountScope{}) // a gateway mount (an unbound one lists and runs nothing)
	tc := acp.ToolCallContext{ServerID: "gw", ConversationID: "c1"}

	res, err := inv.CallTool(ctx, tc, "gh__search", json.RawMessage(`{"q":"x"}`))
	if err != nil || res.IsError || strings.Join(har.grants, ",") != "mcp:gh__search" {
		t.Fatalf("read-only call still asks: %+v %v grants=%v", res, err, har.grants)
	}
	if _, err := inv.CallTool(ctx, tc, "gh__create_issue", nil); err != nil || len(har.grants) != 2 || har.grants[1] != "mcp:gh__create_issue" {
		t.Fatalf("write call asks: %v grants=%v", err, har.grants)
	}
	har.deny = true
	res, err = inv.CallTool(ctx, tc, "gh__create_issue", nil)
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].Text, "user said no") {
		t.Fatalf("denied call: %+v %v", res, err)
	}
	if strings.Join(mcp.calls, ",") != "gh/search,gh/create_issue" {
		t.Fatalf("calls reaching builtin.agent-mcp: %v", mcp.calls)
	}

	// Official mounts refuse everything; cross-agent-only mounts refuse work tools.
	h.setMountScope("official", mountScope{none: true})
	if _, err := inv.CallTool(ctx, acp.ToolCallContext{ServerID: "official", ConversationID: "c1"}, "gh__search", nil); err == nil {
		t.Fatal("official mount must refuse")
	}
	h.setMountScope("direct", mountScope{crossAgentOnly: true})
	if _, err := inv.CallTool(ctx, acp.ToolCallContext{ServerID: "direct", ConversationID: "c1"}, "vantaloom_read_file", nil); err == nil {
		t.Fatal("a direct-mode mount must refuse work tools")
	}
	if res, err := inv.CallTool(ctx, acp.ToolCallContext{ServerID: "direct", ConversationID: "c1"}, "vantaloom_update_memory", nil); err != nil || res.IsError {
		t.Fatalf("cross-agent tool through a direct mount: %+v %v", res, err)
	}
}

func TestStaleToolsRespawnOrReloadInPlace(t *testing.T) {
	mcp := &fakeAgentMCP{}
	mcp.setTools("v1", mcpTool("gh", "search", true))
	h := newCapabilityHandler(t, nil, nil, mcp, nil)
	ctx := context.Background()
	view1, _ := h.refreshMCPView(ctx, "c1", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)

	restarting := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, loadedToolsFP: view1.fingerprint}
	inPlace := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, loadedToolsFP: view1.fingerprint, reloadToolsInPlace: true}
	officialMounted := &managedACPSession{host: h, conversationID: "c1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION, loadedToolsFP: view1.fingerprint, mountScope: mountScope{official: true}}
	unboundProbe := &managedACPSession{host: h, conversationID: "_probe_models_1", trackMode: acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION, mountScope: mountScope{none: true}}
	if restarting.needsRespawnForTools(view1) || inPlace.needsRespawnForTools(view1) || officialMounted.needsRespawnForTools(view1) {
		t.Fatal("same tool set: nothing to do")
	}
	inPlace.scheduleToolReload(view1)
	if inPlace.takeToolReload() {
		t.Fatal("same tool set: no reload")
	}

	mcp.setTools("v2", mcpTool("gh", "search", true), mcpTool("db", "query", false))
	view2, _ := h.refreshMCPView(ctx, "c1", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if !restarting.needsRespawnForTools(view2) {
		t.Fatal("an agent that cannot re-list is restarted at the next user turn")
	}
	if !officialMounted.needsRespawnForTools(view2) {
		t.Fatal("official subscription with active Vantaloom MCP mount must detect stale installed MCP tools (P0-03)")
	}
	if inPlace.needsRespawnForTools(view2) {
		t.Fatal("an agent that re-lists in place is not restarted")
	}
	inPlace.scheduleToolReload(view2)
	if !inPlace.takeToolReload() || inPlace.takeToolReload() {
		t.Fatal("the reload flag goes on exactly one prompt")
	}
	if inPlace.toolsStale(view2) {
		t.Fatal("after the reload the process has the new set")
	}
	if unboundProbe.needsRespawnForTools(view2) {
		t.Fatal("an unbound mount (mountScope.none) never restarts for tool changes")
	}
}
