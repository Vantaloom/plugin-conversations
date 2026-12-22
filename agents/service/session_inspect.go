package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mcpv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// What a session runs with, for the 会话数据 page: the agent reports its prompt and tools through
// _vantaloom/session/inspect (Vantaloom and the Claude Code / Codex bridges); for an agent that does not, the host shows
// what it added itself (the appended prompt, the MCP tools). Tools the host serves can be switched off per
// conversation: they leave tools/list, calls to them are refused, and the agent process is restarted so the next
// turn starts without them.

func (h *Handler) InspectSession(ctx context.Context, req *connect.Request[acphostv1.InspectSessionRequest]) (*connect.Response[acphostv1.InspectSessionResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	disabled, err := h.disabledTools(ctx, convID)
	if err != nil {
		return nil, err
	}
	out := &acphostv1.InspectSessionResponse{}

	h.sessMu.Lock()
	sess := h.sessions[convID]
	h.sessMu.Unlock()
	if sess != nil && sess.isClosed() {
		sess = nil
	}
	scope := mountScope{none: true}
	if sess != nil {
		out.Connected = true
		scope = sess.mountScope
		if rep, err := sess.inspectAgent(ctx); err == nil {
			out.AgentReported = true
			for _, p := range rep.Prompt {
				out.Prompt = append(out.Prompt, &acphostv1.SessionPromptPart{Label: p.Label, Text: p.Text, Visible: p.Visible})
			}
			for _, t := range rep.Tools {
				mcp := t.Source == "mcp"
				out.Tools = append(out.Tools, &acphostv1.SessionTool{
					Name: t.Name, Description: t.Description, Source: t.Source,
					Enabled: !disabled[t.Name], Togglable: mcp,
				})
			}
			out.Skills = contextListFromReport(rep.Skills)
			out.Memory = contextListFromReport(rep.Memory)
			if out.Memory.GetKnown() {
				h.rememberContextSources(convID, sess.baseRuntimeID, out.Memory.GetItems())
			}
			out.Tools = withSwitchedOffTools(out.Tools, disabled)
			out.McpServers = h.sessionMcpServerStatuses(ctx, convID, scope, rep.McpServers)
			return connect.NewResponse(out), nil
		}
		// The agent cannot tell: show what the host gave it.
		sess.mu.Lock()
		params := sess.sessionNewParams
		sess.mu.Unlock()
		out.Prompt = append(out.Prompt, &acphostv1.SessionPromptPart{Label: "official", Visible: false})
		if params.SystemPrompt != nil && strings.TrimSpace(params.SystemPrompt.Content) != "" {
			out.Prompt = append(out.Prompt, &acphostv1.SessionPromptPart{Label: "append", Text: params.SystemPrompt.Content, Visible: true})
		}
		if len(params.McpServers) == 0 {
			// The host gave this agent no MCP server (direct mode keeps the vendor's own toolset): no Vantaloom tools.
			out.Tools = withSwitchedOffTools(out.Tools, disabled)
			out.McpServers = h.sessionMcpServerStatuses(ctx, convID, scope, nil)
			return connect.NewResponse(out), nil
		}
	} else if h.convClient != nil {
		if res, err := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{ConversationId: convID})); err == nil {
			scope = h.mountScopeOfRecord(ctx, res.Msg.GetConversation())
		}
	}
	if scope.none || h.harnessClient == nil {
		out.Tools = withSwitchedOffTools(out.Tools, disabled)
		out.McpServers = h.sessionMcpServerStatuses(ctx, convID, scope, nil)
		return connect.NewResponse(out), nil // e.g. official subscription: the host attaches no tools
	}
	res, err := h.harnessClient.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{ConversationId: convID}))
	if err != nil {
		return nil, err
	}
	for _, td := range res.Msg.GetTools() {
		if !scope.offers(td) {
			continue
		}
		out.Tools = append(out.Tools, &acphostv1.SessionTool{
			Name: td.GetName(), Description: td.GetDescription(), Source: "mcp", Enabled: !disabled[td.GetName()], Togglable: true,
		})
	}
	// Tools of the MCP servers installed through builtin.agent-mcp, as frozen at the last user turn.
	if view := h.mcpViewOf(convID); view != nil {
		for _, t := range view.tools {
			out.Tools = append(out.Tools, &acphostv1.SessionTool{
				Name: t.GetExposedName(), Description: t.GetDescription(), Source: "mcp", Enabled: !disabled[t.GetExposedName()], Togglable: true,
			})
		}
	}
	out.Tools = withSwitchedOffTools(out.Tools, disabled)
	out.McpServers = h.sessionMcpServerStatuses(ctx, convID, scope, nil)
	return connect.NewResponse(out), nil
}

// sessionMcpServerStatuses combines Vantaloom's managed MCP servers active for this conversation with any live MCP
// connection statuses reported directly by the agent subprocess (Claude Code mcp_status, Codex mcpServerStatus/list).
func (h *Handler) sessionMcpServerStatuses(ctx context.Context, convID string, scope mountScope, agentReported []acp.InspectMcpServer) []*acphostv1.SessionMcpServerStatus {
	var out []*acphostv1.SessionMcpServerStatus
	if !scope.none && h.agentMCP != nil {
		mCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		res, err := h.agentMCP.ListMcpServers(mCtx, connect.NewRequest(&mcpv1.ListMcpServersRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
		}))
		cancel()
		if err == nil {
			mapState := func(st mcpv1.McpServerState) string {
				switch st {
				case mcpv1.McpServerState_MCP_SERVER_STATE_RUNNING:
					return "connected"
				case mcpv1.McpServerState_MCP_SERVER_STATE_FAILED:
					return "failed"
				case mcpv1.McpServerState_MCP_SERVER_STATE_DISABLED:
					return "disabled"
				case mcpv1.McpServerState_MCP_SERVER_STATE_NEEDS_SECRETS:
					return "needs_secrets"
				default:
					return "idle"
				}
			}
			appendProto := func(srv *mcpv1.McpServer, defaultSrc string) {
				if srv.GetShadowed() {
					return
				}
				detail := srv.GetUrl()
				if detail == "" {
					detail = strings.TrimSpace(strings.Join(append([]string{srv.GetCommand()}, srv.GetArgs()...), " "))
				}
				src := srv.GetSource()
				if src == "" {
					src = defaultSrc
				}
				out = append(out, &acphostv1.SessionMcpServerStatus{
					Name:      srv.GetName(),
					Manager:   "vantaloom",
					Source:    src,
					Status:    mapState(srv.GetState()),
					ToolCount: uint32(len(srv.GetTools())),
					Detail:    detail,
					Error:     srv.GetError(),
				})
			}
			for _, srv := range res.Msg.GetSession() {
				appendProto(srv, "session")
			}
			for _, srv := range res.Msg.GetSystem() {
				appendProto(srv, "vantaloom")
			}
		}
	}
	for _, rep := range agentReported {
		if strings.TrimSpace(rep.Name) == "" {
			continue
		}
		out = append(out, &acphostv1.SessionMcpServerStatus{
			Name:      strings.TrimSpace(rep.Name),
			Manager:   "agent",
			Source:    "agent",
			Status:    rep.Status,
			ToolCount: uint32(rep.ToolCount),
			Detail:    rep.Detail,
			Error:     rep.Error,
		})
	}
	return out
}

// withSwitchedOffTools keeps every tool the user switched off on the page, off, so it can be switched back on: an
// agent lists its tools at session start, and one switched off is no longer in what it (or tools/list) reports.
func withSwitchedOffTools(tools []*acphostv1.SessionTool, disabled map[string]bool) []*acphostv1.SessionTool {
	listed := make(map[string]bool, len(tools))
	for _, t := range tools {
		listed[t.GetName()] = true
	}
	var missing []string
	for name, off := range disabled {
		if off && !listed[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	for _, name := range missing {
		tools = append(tools, &acphostv1.SessionTool{Name: name, Source: "mcp", Enabled: false, Togglable: true})
	}
	return tools
}

// contextListFromReport maps one kind of the agent's report; nil (the agent did not report it) stays unknown.
func contextListFromReport(rep *acp.InspectContextList) *acphostv1.SessionContextList {
	if rep == nil {
		return &acphostv1.SessionContextList{}
	}
	out := &acphostv1.SessionContextList{Known: true, Items: make([]*acphostv1.AgentContextSource, 0, len(rep.Items))}
	for _, it := range rep.Items {
		out.Items = append(out.Items, &acphostv1.AgentContextSource{
			Kind: it.Kind, Name: it.Name, Path: it.Path, Scope: it.Scope, Description: it.Description,
			Tokens: it.Tokens, Status: it.Status,
		})
	}
	return out
}

// inspectAgent asks the agent about its session; method-not-found (or a slow agent) means it cannot tell.
func (s *managedACPSession) inspectAgent(ctx context.Context) (acp.SessionInspectResult, error) {
	var res acp.SessionInspectResult
	s.mu.Lock()
	sid := s.acpSessionID
	s.mu.Unlock()
	if sid == "" {
		return res, errors.New("no acp session")
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second) // Claude Code's get_context_usage can take a few seconds
	defer cancel()
	err := s.peer.Call(cctx, acp.MethodVantaloomSessionInspect, acp.SessionInspectParams{SessionID: sid}, &res)
	return res, err
}

func (h *Handler) SetSessionToolEnabled(ctx context.Context, req *connect.Request[acphostv1.SetSessionToolEnabledRequest]) (*connect.Response[acphostv1.SetSessionToolEnabledResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	name := strings.TrimSpace(req.Msg.GetToolName())
	if convID == "" || name == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and tool_name are required"))
	}
	if h.conversationBusy(convID) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the agent is working in this conversation; stop it first"))
	}
	changed, err := h.setToolDisabled(ctx, convID, name, !req.Msg.GetEnabled())
	if err != nil {
		return nil, err
	}
	out := &acphostv1.SetSessionToolEnabledResponse{}
	if changed {
		out.SessionClosed = h.dropSessionForRestart(convID, restartForTools) // the agent lists its tools at session start
	}
	return connect.NewResponse(out), nil
}

// toolDisabledResult is what a call to a tool the user switched off gets.
func toolDisabledResult(name string) acp.ToolCallResult {
	return acp.ToolCallResult{
		Content: []acp.ContentBlock{acp.TextBlock("The tool " + name + " is switched off for this conversation by the user.")},
		IsError: true,
	}
}
