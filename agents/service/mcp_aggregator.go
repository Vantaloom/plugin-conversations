package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mcpv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1"
	"vantaloom.dev/sdk/go/acp"
)

// The Vantaloom MCP mount doubles as the aggregator of the MCP servers builtin.agent-mcp installs: their tools
// (<server>__<tool>) are listed next to the harness tools. What a conversation sees is frozen at the start of its
// last user turn (mcpToolView), so an install, removal or a server's list_changed reaches a busy agent only at its
// next user message; at that point the agent reloads in place (Claude Code bridge: mcp_reconnect) or, when it
// cannot, is restarted with the usual history handoff (StartTurn). Official subscription mounts nothing
// (E4-unified-skills-mcp-memory.md S6–S8, S13–S15, S25–S28).

// mcpToolView is the set of installed-server tools one conversation sees until its next user turn.
type mcpToolView struct {
	fingerprint    string
	hasRemoteTools bool
	tools          []*mcpv1.ConversationMcpTool
	byName         map[string]*mcpv1.ConversationMcpTool
}

func (v *mcpToolView) effectiveFingerprint(scope mountScope) string {
	if v == nil {
		return ""
	}
	if v.hasRemoteTools && scope.needsRemoteBackfill() {
		return v.fingerprint + "|remote:1"
	}
	return v.fingerprint
}

// mountScope is what one MCP bridge binding (one agent process) may list.
type mountScope struct {
	batchPrefix       string
	textOnly          bool
	contextGuardian   bool // acceptsContextGuardian
	none              bool // nothing at all (an unbound mount)
	crossAgentOnly    bool // harness tools marked cross_agent + installed-server tools; no work tools
	official          bool
	noHostSubagents   bool // L99: 3rd-party ACP runtime without native host `spawn_subagent` (`claude-code`, `codex`, `antigravity`)
	hasRemoteMachines bool // L96: true when the conversation has >= 1 remote accessible machine
	omit              map[string]bool
	extra             map[string]bool
}

func mountScopeToolsChanged(a, b mountScope) bool {
	if a.textOnly != b.textOnly || a.batchPrefix != b.batchPrefix || a.contextGuardian != b.contextGuardian || a.none != b.none || a.crossAgentOnly != b.crossAgentOnly || a.official != b.official || a.noHostSubagents != b.noHostSubagents {
		return true
	}
	if (a.hasRemoteMachines && a.needsRemoteBackfill()) != (b.hasRemoteMachines && b.needsRemoteBackfill()) {
		return true
	}
	return !maps.Equal(a.omit, b.omit) || !maps.Equal(a.extra, b.extra)
}

func (h *Handler) setMountScope(serverID string, scope mountScope) {
	h.mcpViewsMu.Lock()
	prev, hadPrev := h.mcpScopes[serverID]
	h.mcpScopes[serverID] = scope
	h.mcpViewsMu.Unlock()
	if hadPrev && h.mcpBridge != nil && mountScopeToolsChanged(prev, scope) {
		h.mcpBridge.NotifyToolsListChanged(serverID)
	}
}

func (h *Handler) dropMountScope(serverID string) {
	h.mcpViewsMu.Lock()
	delete(h.mcpScopes, serverID)
	h.mcpViewsMu.Unlock()
}

// mountScopeOf is what an MCP mount may list; a mount the host never bound (or already unbound) lists nothing.
func (h *Handler) mountScopeOf(serverID string) mountScope {
	h.mcpViewsMu.Lock()
	defer h.mcpViewsMu.Unlock()
	scope, ok := h.mcpScopes[serverID]
	if !ok {
		return mountScope{none: true}
	}
	return scope
}

func (h *Handler) mcpViewOf(convID string) *mcpToolView {
	h.mcpViewsMu.Lock()
	defer h.mcpViewsMu.Unlock()
	return h.mcpViews[convID]
}

// refreshMCPView freezes the installed-server tools the conversation sees from now until its next user turn.
// builtin.agent-mcp switched off = no such tools; any other failure fails the turn.
func (h *Handler) refreshMCPView(ctx context.Context, convID string, track acphostv1.AgentTrackMode, excludeSource ...string) (*mcpToolView, error) {
	view := &mcpToolView{byName: map[string]*mcpv1.ConversationMcpTool{}}
	excl := ""
	if len(excludeSource) > 0 {
		excl = strings.TrimSpace(excludeSource[0])
	}
	if h.agentMCP != nil && !skipsMountedTools(convID) {
		res, err := h.agentMCP.ListConversationTools(ctx, connect.NewRequest(&mcpv1.ListConversationToolsRequest{
			ConversationId: convID,
			ExcludeSource:  excl,
		}))
		switch {
		case err == nil:
			view.fingerprint = res.Msg.GetFingerprint()
			view.tools = res.Msg.GetTools()
			for _, t := range view.tools {
				view.byName[t.GetExposedName()] = t
			}
		case providerAbsent(err):
		default:
			return nil, fmt.Errorf("agent.mcp: %w", err)
		}
	}
	remoteMachines, _ := h.convRemoteScopeOf(convID)
	view.hasRemoteTools = len(remoteMachines) > 0
	h.mcpViewsMu.Lock()
	h.mcpViews[convID] = view
	h.mcpViewsMu.Unlock()
	return view, nil
}

// toolsStale: the agent process loaded another installed-server tool set than the conversation now sees.
func (s *managedACPSession) toolsStale(view *mcpToolView) bool {
	if view == nil || s.mountScope.none {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadedToolsFP != view.effectiveFingerprint(s.mountScope)
}

// needsRespawnForTools: stale, and the agent cannot re-list its tools in place.
func (s *managedACPSession) needsRespawnForTools(view *mcpToolView) bool {
	return !s.reloadToolsInPlace && s.toolsStale(view)
}

// scheduleToolReload marks the next prompt to carry _meta["vantaloom/reloadTools"].
func (s *managedACPSession) scheduleToolReload(view *mcpToolView) {
	if !s.reloadToolsInPlace || !s.toolsStale(view) {
		return
	}
	s.mu.Lock()
	s.pendingToolReload = true
	s.loadedToolsFP = view.effectiveFingerprint(s.mountScope)
	s.mu.Unlock()
}

func (s *managedACPSession) takeToolReload() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.pendingToolReload
	s.pendingToolReload = false
	return pending
}

// listMountTools is what one binding lists: harness tools (minus switched-off ones, minus work tools for
// cross-agent-only mounts) and the conversation's frozen installed-server tools.
func (m *harnessMCPInvoker) listMountTools(ctx context.Context, tc acp.ToolCallContext) ([]acp.ToolSpec, error) {
	scope := m.host.mountScopeOf(tc.ServerID)
	if scope.none {
		return []acp.ToolSpec{}, nil
	}
	disabled, err := m.host.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return nil, err
	}
	out := []acp.ToolSpec{}
	if scope.batchPrefix != "" {
		out = batchTools(scope.batchPrefix, disabled, m.host.ensureSubagentRec(ctx, tc.ConversationID) != nil)
	}
	if m.host.harnessClient != nil {
		res, err := m.host.harnessClient.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{
			ConversationId: tc.ConversationID,
		}))
		if err != nil {
			return nil, err
		}
		for _, td := range res.Msg.GetTools() {
			if disabled[td.GetName()] || !scope.offers(td) {
				continue
			}
			schema := json.RawMessage(td.GetInputSchemaJson())
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			out = append(out, harnessToolSpec(td, schema))
		}
	}
	if view := m.host.mcpViewOf(tc.ConversationID); view != nil {
		for _, t := range view.tools {
			if disabled[t.GetExposedName()] {
				continue
			}
			out = append(out, acp.ToolSpec{
				Name:        t.GetExposedName(),
				Title:       t.GetTitle(),
				Description: t.GetDescription(),
				InputSchema: json.RawMessage(t.GetInputSchemaJson()),
			})
		}
	}
	return out, nil
}

// harnessToolAllowedInScope tells a scoped mount whether a harness tool may be called through it.
func (h *Handler) harnessToolAllowedInScope(ctx context.Context, convID, name string, scope mountScope) (bool, error) {
	if h.harnessClient == nil {
		return false, nil
	}
	res, err := h.harnessClient.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{ConversationId: convID}))
	if err != nil {
		return false, err
	}
	for _, td := range res.Msg.GetTools() {
		if td.GetName() == name {
			return scope.offers(td), nil
		}
	}
	return false, nil
}

// callInstalledTool runs one installed-server tool through the same approval as commands (S26), then builtin.agent-mcp
// calls the server. Like Claude Code (its MCP tools always "require permission"), a server's readOnlyHint does not skip
// the approval: approval mode asks (once, or "always" for that tool), unrestricted mode lets it through.
func (h *Handler) callInstalledTool(ctx context.Context, tc acp.ToolCallContext, t *mcpv1.ConversationMcpTool, args json.RawMessage) (acp.ToolCallResult, error) {
	if h.agentMCP == nil {
		return acp.ToolCallResult{}, fmt.Errorf("builtin.agent-mcp is unavailable")
	}
	argStr := strings.TrimSpace(string(args))
	if argStr == "" {
		argStr = "{}"
	}
	allowed, reason, trail, err := h.requestActionGrant(ctx, tc.ConversationID,
		"mcp:"+t.GetExposedName(),
		fmt.Sprintf("调用 MCP 工具 %s · %s", t.GetServerName(), t.GetToolName()),
		argStr,
		harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_EXTERNAL_NETWORK,
		h.approvedCalls.use(tc.ConversationID, tc.ToolCallID, t.GetExposedName(), args))
	h.approvalTrails.put(trailEntry{
		conversationID: tc.ConversationID, callID: tc.ToolCallID, tool: t.GetExposedName(), args: canonicalCallArgs(args), trail: trail,
	})
	if err != nil {
		return acp.ToolCallResult{}, err
	}
	if !allowed {
		if strings.TrimSpace(reason) == "" {
			reason = "The user did not allow this MCP tool call."
		}
		return acp.ToolCallResult{Content: []acp.ContentBlock{acp.TextBlock(reason)}, IsError: true}, nil
	}
	_, turnCtx, _ := h.activeTurnInfo(tc.ConversationID)
	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	defer cancel()
	res, err := h.agentMCP.CallConversationTool(callCtx, connect.NewRequest(&mcpv1.CallConversationToolRequest{
		ConversationId: tc.ConversationID,
		Scope:          t.GetScope(),
		ServerName:     t.GetServerName(),
		ToolName:       t.GetToolName(),
		ArgumentsJson:  argStr,
	}))
	if err != nil {
		return acp.ToolCallResult{}, err
	}
	content := []acp.ContentBlock{acp.TextBlock(res.Msg.GetContentText())}
	for _, im := range res.Msg.GetImages() {
		content = append(content, acp.ContentBlock{Type: "image", MimeType: im.GetMimeType(), Data: base64.StdEncoding.EncodeToString(im.GetData())})
	}
	return acp.ToolCallResult{Content: content, IsError: res.Msg.GetIsError()}, nil
}

// harnessToolSpec is how a harness tool is listed on the mount (H6): with its read-only / destructive hints (Claude's
// plan mode lets read-only tools run) and, for tools the model should always see, `_meta["anthropic/alwaysLoad"]`
// (Claude Code would otherwise keep them behind ToolSearch).
func harnessToolSpec(td *harnessv1.CapabilityToolDescriptor, schema json.RawMessage) acp.ToolSpec {
	readOnly := td.GetReadOnly() || td.GetRiskLevel() == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	spec := acp.ToolSpec{
		Name: td.GetName(), Title: td.GetTitle(), Description: td.GetDescription(), InputSchema: schema,
		Annotations: &acp.ToolAnnotations{
			ReadOnlyHint:    readOnly,
			DestructiveHint: td.GetRiskLevel() == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_DESTRUCTIVE,
		},
	}
	if td.GetAlwaysLoad() {
		spec.Meta = map[string]any{acp.MetaAlwaysLoad: true}
	}
	return spec
}
