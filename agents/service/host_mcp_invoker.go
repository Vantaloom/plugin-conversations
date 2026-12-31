package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// ── MCPBridge -> HarnessService Delegation ───────────────────────────────────

type harnessMCPInvoker struct {
	host *Handler
}

func (m *harnessMCPInvoker) ListTools(ctx context.Context, tc acp.ToolCallContext) ([]acp.ToolSpec, error) {
	return m.listMountTools(ctx, tc) // mcp_aggregator.go
}

func (m *harnessMCPInvoker) ServerInstructions(ctx context.Context, tc acp.ToolCallContext) string {
	if m.host == nil || strings.TrimSpace(tc.ConversationID) == "" {
		return ""
	}
	scope := m.host.mountScopeOf(tc.ServerID)
	if scope.none {
		return ""
	}
	return m.host.renderAuthorizedMachinesBrief(ctx, tc.ConversationID, scope)
}

func (h *Handler) activeTurnModeAndContext(conversationID string) (string, context.Context) {
	mode, ctx, _ := h.activeTurnInfo(conversationID)
	return mode, ctx
}

// activeTurnInfo is the running turn's permission mode, prompt context and round id. When idle there is only the mode,
// the last turn's (a background task that calls a tool is still under what the user picked).
func (h *Handler) activeTurnInfo(conversationID string) (string, context.Context, string) {
	if strings.TrimSpace(conversationID) == "" {
		return "", nil, ""
	}
	h.sessMu.Lock()
	sess := h.sessions[conversationID]
	h.sessMu.Unlock()
	if sess == nil {
		return "", nil, ""
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.activeTurn == nil {
		return sess.lastTurnMode, nil, ""
	}
	return sess.activeTurn.modeID, sess.activeTurn.promptCtx, sess.activeTurn.roundID
}

func mergeTurnContext(reqCtx, turnCtx context.Context) (context.Context, context.CancelFunc) {
	if turnCtx == nil {
		return context.WithCancel(reqCtx)
	}
	merged, cancel := context.WithCancel(reqCtx)
	stop := context.AfterFunc(turnCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func (m *harnessMCPInvoker) CallTool(ctx context.Context, tc acp.ToolCallContext, name string, args json.RawMessage) (acp.ToolCallResult, error) {
	if m.host.harnessClient == nil {
		return acp.ToolCallResult{}, errors.New("core.harness is unavailable")
	}
	if live := m.host.liveSession(tc.ConversationID); live != nil && tc.ToolCallID == "" {
		tc.ToolCallID = live.mountedCallID(ctx, name, args)
	}
	disabled, err := m.host.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return acp.ToolCallResult{}, err
	}
	if disabled[name] {
		return toolDisabledResult(name), nil
	}
	scope := m.host.mountScopeOf(tc.ServerID)
	if scope.none {
		return acp.ToolCallResult{}, errors.New("no Vantaloom tools are mounted for this session (official subscription, or the mount is not bound)")
	}
	if scope.omit[name] {
		return acp.ToolCallResult{}, fmt.Errorf("tool %q is not mounted for this agent (it has its own tool for this)", name)
	}
	if scope.batchPrefix != "" && strings.HasPrefix(name, scope.batchPrefix+"_") {
		return m.host.invokeBatch(ctx, tc, strings.TrimPrefix(name, scope.batchPrefix+"_"), args)
	}
	if view := m.host.mcpViewOf(tc.ConversationID); view != nil {
		if t := view.byName[name]; t != nil {
			return m.host.callInstalledTool(ctx, tc, t, args)
		}
	}
	ok, err := m.host.harnessToolAllowedInScope(ctx, tc.ConversationID, name, scope)
	if err != nil {
		return acp.ToolCallResult{}, err
	}
	if !ok {
		return acp.ToolCallResult{}, fmt.Errorf("tool %q is not mounted for this agent", name)
	}
	// The user already approved this very call when the agent asked (approved_calls.go).
	approved := m.host.approvedCalls.use(tc.ConversationID, tc.ToolCallID, name, args)
	activeMode, turnCtx, roundID := m.host.activeTurnInfo(tc.ConversationID)
	var agentKind string
	var readable []string
	nativeAuto := false
	if live := m.host.liveSession(tc.ConversationID); live != nil {
		agentKind, readable = live.baseRuntimeID, live.readableDirs()
		nativeAuto = live.usesNativeAutoMode(activeMode)
	}
	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	if name == commandToolName || name == "vantaloom_remote_exec" {
		cancel()
		callCtx, cancel = commandCallContext(ctx, turnCtx) // R12: foreground_stop.go
	}
	defer cancel()

	primaryRoot, roots := m.host.resolveConversationRoots(tc.ConversationID, "")
	argStr := string(args)
	if strings.TrimSpace(argStr) == "" {
		argStr = "{}"
	}
	var localEnv map[string]string
	if name == commandToolName {
		localEnv = m.host.buildLocalVtlProcessEnv(tc.ServerID, tc.ConversationID, argStr)
	}
	res, err := m.host.harnessClient.CallCapabilityTool(callCtx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		Meta: &commonv1.CommandMeta{
			CommandId:    tc.ToolCallID,
			TargetNodeId: adapterkit.FirstNonEmpty(tc.NodeID, "local"),
		},
		ConversationId:  tc.ConversationID,
		SessionId:       tc.ACPSessionID,
		ToolCallId:      tc.ToolCallID,
		WorkspaceRoot:   primaryRoot,
		WorkspaceRoots:  roots,
		ToolName:        name,
		ArgumentsJson:   argStr,
		PreAuthorized:   approved,
		ModeId:          activeMode,
		RoundId:         roundID,
		AgentKind:       agentKind,
		ReadableDirs:    readable,
		AgentNativeAuto: nativeAuto,
		LocalProcessEnv: localEnv,
	}))
	m.host.approvalTrails.put(trailEntry{
		conversationID: tc.ConversationID, callID: tc.ToolCallID, tool: name, args: canonicalCallArgs(args), trail: trailOfCall(res, err),
	})
	if err != nil {
		return acp.ToolCallResult{}, err
	}
	locs := make([]acp.ToolCallLocation, 0, len(res.Msg.GetLocations()))
	for _, l := range res.Msg.GetLocations() {
		locs = append(locs, acp.ToolCallLocation{Path: l.GetPath(), Line: int(l.GetLine())})
	}
	m.host.toolChanges.put(tc.ConversationID, tc.ToolCallID, res.Msg.GetChanges())
	text := res.Msg.GetContentText()
	if name == addFolderToolName && !res.Msg.GetIsError() {
		more, err := m.host.takeAddedFolder(ctx, tc.ConversationID)
		if err != nil {
			return acp.ToolCallResult{}, err
		}
		if more != "" {
			text += "\n" + more
		}
	}
	content := []acp.ContentBlock{acp.TextBlock(text)}
	for _, im := range res.Msg.GetImages() {
		content = append(content, acp.ContentBlock{
			Type: "image", MimeType: im.GetMimeType(), Data: base64.StdEncoding.EncodeToString(im.GetData()),
		})
	}
	return acp.ToolCallResult{
		Content:   content,
		IsError:   res.Msg.GetIsError(),
		Locations: locs,
	}, nil
}
