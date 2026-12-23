package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

type vtlLoopbackHandler struct {
	host *Handler
}

// BindVtlSession binds a session-scoped loopback `vtl` token (`VTL_SESSION_URL` + `VTL_SESSION_TOKEN`) and returns
// an idempotent `unbind` closure that revokes the token immediately on session close.
func (h *Handler) BindVtlSession(conversationID string) (sessionURL, sessionToken string, unbind func(), err error) {
	selfID := h.env.EffectiveNodeID()
	acpSpec, _, _, unbindBridge, err := h.mcpBridge.BindSession(conversationID, selfID)
	if err != nil {
		return "", "", nil, err
	}
	return h.mcpBridge.BaseURL(), h.mcpBridge.SessionToken(acpSpec.ServerID), unbindBridge, nil
}

// resolveVtlBinaryDir locates the directory containing the compiled `vtl` companion binary.
func (h *Handler) resolveVtlBinaryDir() string {
	binName := "vtl"
	if runtime.GOOS == "windows" {
		binName = "vtl.exe"
	}
	if explicit := strings.TrimSpace(os.Getenv("VTL_CLI_BIN")); explicit != "" {
		if info, err := os.Stat(explicit); err == nil && !info.IsDir() {
			return filepath.Dir(explicit)
		}
	}
	var dirs []string
	if envDir := strings.TrimSpace(os.Getenv("VTL_BIN_DIR")); envDir != "" {
		dirs = append(dirs, envDir)
	}
	if envCache := strings.TrimSpace(os.Getenv("VTL_BIN_CACHE_DIR")); envCache != "" {
		dirs = append(dirs, envCache)
	}
	dirs = append(dirs, h.extraBinDirs...)
	if strings.TrimSpace(h.dataDir) != "" {
		dirs = append(dirs,
			filepath.Join(h.dataDir, "bin"),
			filepath.Join(h.dataDir, "bin-cache"),
		)
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		dirs = append(dirs, filepath.Dir(exe))
	}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		cand := filepath.Join(d, binName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return d
		}
	}
	return ""
}

// buildLocalVtlProcessEnv constructs typed `LocalProcessEnv` (`VTL_SESSION_URL`, `VTL_SESSION_TOKEN`, `VTL_BIN_DIR`)
// ONLY for local `vantaloom_exec` runs — never mutating `ArgumentsJson` and never forwarding to remote machines.
func (h *Handler) buildLocalVtlProcessEnv(serverID, conversationID, argStr string) map[string]string {
	var obj map[string]any
	if json.Unmarshal([]byte(argStr), &obj) == nil && obj != nil {
		selfID := h.env.EffectiveNodeID()
		for k, rawVal := range obj {
			val, ok := rawVal.(string)
			if !ok || strings.TrimSpace(val) == "" {
				continue
			}
			switch {
			case strings.EqualFold(k, "machine"):
				if !node.IsLocal(val, selfID) {
					return nil
				}
			case strings.EqualFold(k, "shell_id"):
				if idx := strings.Index(val, "::"); idx > 0 && !node.IsLocal(val[:idx], selfID) {
					return nil
				}
			case strings.EqualFold(k, "cwd") || strings.EqualFold(k, "workdir"):
				if uNode, _, isRem := node.ParseWorkspaceURI(val, selfID); isRem && !node.IsLocal(uNode, selfID) {
					return nil
				}
			}
		}
	}
	tok := h.mcpBridge.SessionToken(serverID)
	if tok == "" {
		if live := h.liveSession(conversationID); live != nil {
			tok = live.vtlSessionToken
		}
	}
	baseURL := h.mcpBridge.BaseURL()
	if tok == "" || baseURL == "" {
		return nil
	}
	env := map[string]string{
		"VTL_SESSION_URL":   baseURL,
		"VTL_SESSION_TOKEN": tok,
	}
	if dir := h.resolveVtlBinaryDir(); dir != "" {
		env["VTL_BIN_DIR"] = dir
	}
	return env
}

func (v *vtlLoopbackHandler) InvokeVtl(ctx context.Context, tc acp.ToolCallContext, req acp.VtlInvokeRequest) (acp.VtlInvokeResponse, error) {
	h := v.host
	if h.harnessClient == nil {
		return acp.VtlInvokeResponse{}, errors.New("core.harness is unavailable")
	}
	toolName := strings.TrimSpace(req.ToolName)
	disabled, err := h.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return acp.VtlInvokeResponse{}, err
	}
	if disabled[toolName] {
		return acp.VtlInvokeResponse{ContentText: fmt.Sprintf("tool %q is disabled for this session", toolName), IsError: true}, nil
	}

	callID := fmt.Sprintf("vtl-%d", h.globalTurnSeq.Add(1))
	argStr := strings.TrimSpace(string(req.Arguments))
	if argStr == "" {
		argStr = "{}"
	}
	var localEnv map[string]string
	if toolName == commandToolName {
		localEnv = h.buildLocalVtlProcessEnv(tc.ServerID, tc.ConversationID, argStr)
	}

	activeMode, turnCtx, roundID := h.activeTurnInfo(tc.ConversationID)
	var agentKind, runtimeID, trackLbl, runID string
	var readable []string
	var profile *harness.ToolAssimilationProfile
	nativeAuto := false

	if live := h.liveSession(tc.ConversationID); live != nil {
		agentKind = live.baseRuntimeID
		runtimeID = live.runtimeID
		trackLbl = trackModeLabel(live.trackMode)
		readable = live.readableDirs()
		profile = live.effectiveToolProfile()
		nativeAuto = live.usesNativeAutoMode(activeMode)
		live.mu.Lock()
		if live.activeTurn != nil {
			runID = live.activeTurn.runID
		}
		live.mu.Unlock()
	}
	if roundID == "" {
		roundID = h.latestRoundIDForTimeline(ctx, tc.ConversationID)
	}
	if runtimeID == "" {
		runtimeID = "vtl"
	}

	primaryRoot, roots := h.resolveConversationRoots(tc.ConversationID, "")
	startedAt := time.Now()
	startedMs := startedAt.UnixMilli()
	evID := fmt.Sprintf("tc-vtl-%s", callID)

	if roundID != "" && h.convClient != nil {
		initUpd := acp.NormalizedUpdate{
			ToolCallID: callID,
			Title:      toolName,
			HasTitle:   true,
			Status:     "in_progress",
			RawInput:   json.RawMessage(argStr),
		}
		assim := harness.AssimilateToolUpdateWithProfile(profile, initUpd, toolName, "", argStr, startedMs, 0, primaryRoot, roots)
		payloadJSON := assim.BuildPayloadJSON(callID, runtimeID, trackLbl, argStr)
		h.appendConvEventWithIO(tc.ConversationID, &conversationsv1.ConversationEventItem{
			Id:              evID,
			RoundId:         roundID,
			RunId:           runID,
			Kind:            assim.FlowKind,
			ActionLabel:     assim.ActionLabel,
			Title:           assim.Title,
			Detail:          truncateInline(assim.Detail, 2048),
			Status:          "running",
			ModelLabel:      runtimeID,
			CreatedAtUnixMs: startedMs,
			PayloadJson:     payloadJSON,
		}, assim.Detail, argStr, "")
	}

	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	if toolName == commandToolName {
		cancel()
		callCtx, cancel = commandCallContext(ctx, turnCtx)
	}
	defer cancel()

	res, callErr := h.harnessClient.CallCapabilityTool(callCtx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		Meta: &commonv1.CommandMeta{
			CommandId:    callID,
			TargetNodeId: adapterkit.FirstNonEmpty(tc.NodeID, "local"),
		},
		ConversationId:  tc.ConversationID,
		SessionId:       tc.ACPSessionID,
		ToolCallId:      callID,
		WorkspaceRoot:   primaryRoot,
		WorkspaceRoots:  roots,
		ToolName:        toolName,
		ArgumentsJson:   argStr,
		ModeId:          activeMode,
		RoundId:         roundID,
		AgentKind:       agentKind,
		ReadableDirs:    readable,
		AgentNativeAuto: nativeAuto,
		LocalProcessEnv: localEnv,
	}))

	contentText := ""
	isErr := false
	var protoChanges []*harnessv1.CapabilityToolFileChange
	trail := trailOfCall(res, callErr)
	if callErr != nil {
		contentText = callErr.Error()
		isErr = true
	} else {
		contentText = res.Msg.GetContentText()
		isErr = res.Msg.GetIsError()
		protoChanges = res.Msg.GetChanges()
	}

	h.finalizeVtlTimelineEvent(tc.ConversationID, roundID, evID, callID, toolName, argStr, runtimeID, trackLbl, primaryRoot, roots, profile, startedAt, startedMs, contentText, isErr, protoChanges, trail)

	outChanges := make([]acp.VtlFileChange, 0, len(protoChanges))
	for _, ch := range protoChanges {
		outChanges = append(outChanges, acp.VtlFileChange{
			Path:        ch.GetPath(),
			NodeID:      ch.GetNodeId(),
			Kind:        ch.GetKind(),
			UnifiedDiff: ch.GetUnifiedDiff(),
			Additions:   ch.GetAdditions(),
			Deletions:   ch.GetDeletions(),
			MutationID:  ch.GetMutationId(),
		})
	}
	return acp.VtlInvokeResponse{
		ContentText: contentText,
		IsError:     isErr,
		Changes:     outChanges,
	}, nil
}

func (h *Handler) finalizeVtlTimelineEvent(
	convID, roundID, evID, callID, toolName, argStr, runtimeID, trackLbl, primaryRoot string,
	roots []string,
	profile *harness.ToolAssimilationProfile,
	startedAt time.Time,
	startedMs int64,
	contentText string,
	isErr bool,
	protoChanges []*harnessv1.CapabilityToolFileChange,
	trail *approvalTrail,
) {
	if roundID == "" || h.convClient == nil {
		return
	}
	h.toolChanges.put(convID, callID, protoChanges)
	acpStatus := "completed"
	flowStatus := "done"
	if isErr {
		acpStatus = "failed"
		flowStatus = "failed"
	}
	durMs := uint64(max(0, time.Since(startedAt).Milliseconds()))
	doneUpd := acp.NormalizedUpdate{
		ToolCallID: callID,
		Title:      toolName,
		HasTitle:   true,
		Status:     acpStatus,
		RawInput:   json.RawMessage(argStr),
		ToolItems: []acp.ToolCallContent{
			{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: contentText}},
		},
	}
	finalAssim := harness.AssimilateToolUpdateWithProfile(profile, doneUpd, toolName, "", argStr, startedMs, durMs, primaryRoot, roots)
	h.applyRealChanges(convID, callID, &finalAssim, true)
	payloadJSON := withApprovalTrail(finalAssim.BuildPayloadJSON(callID, runtimeID, trackLbl, argStr), trail)
	title := finalAssim.Title
	detailText := finalAssim.Detail
	if detailText == "" {
		detailText = contentText
	}
	inlineDetail := truncateInline(detailText, 2048)
	h.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: convID,
		EventId:        evID,
		Title:          &title,
		Detail:         &inlineDetail,
		RawOutput:      &contentText,
		Status:         &flowStatus,
		DurationMs:     &durMs,
		PayloadJson:    &payloadJSON,
		FinalFlush:     true,
	})
}

func (h *Handler) latestRoundIDForTimeline(ctx context.Context, convID string) string {
	if h.convClient == nil || strings.TrimSpace(convID) == "" {
		return ""
	}
	rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	res, err := h.convClient.ListRounds(rCtx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
		Page:           &commonv1.PageRequest{Limit: 1},
	}))
	if err != nil || len(res.Msg.GetRounds()) == 0 {
		return ""
	}
	return res.Msg.GetRounds()[len(res.Msg.GetRounds())-1].GetRoundId()
}

func (v *vtlLoopbackHandler) WhoamiVtl(ctx context.Context, tc acp.ToolCallContext) (acp.VtlWhoamiResponse, error) {
	h := v.host
	selfID := h.env.EffectiveNodeID()
	scope := h.remoteScopeForConversation(tc.ConversationID)
	_, localRoots := h.resolveConversationRoots(tc.ConversationID, "")

	var fleetMachines []*loomnetv1.LoomMachineNode
	if h.loomNetClient != nil {
		lCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		res, err := h.loomNetClient.GetFleetSnapshot(lCtx, connect.NewRequest(&loomnetv1.GetFleetSnapshotRequest{}))
		cancel()
		if err == nil {
			fleetMachines = res.Msg.GetSnapshot().GetMachines()
		}
	}
	fleetByID := node.IndexFleetByID(fleetMachines, selfID)

	selfMounts := make([]acp.VtlMachineMount, 0, len(localRoots))
	for _, r := range localRoots {
		selfMounts = append(selfMounts, acp.VtlMachineMount{Path: r})
	}
	selfName := selfID
	if mn := node.FindSelfMachine(fleetMachines, selfID); mn != nil && strings.TrimSpace(mn.GetName()) != "" {
		selfName = strings.TrimSpace(mn.GetName())
	} else if mn := fleetByID[selfID]; mn != nil && strings.TrimSpace(mn.GetName()) != "" {
		selfName = strings.TrimSpace(mn.GetName())
	}
	machines := []acp.VtlMachineInfo{
		{
			ID:     selfID,
			Name:   selfName,
			OS:     runtime.GOOS,
			Shell:  shellHintForOS(runtime.GOOS),
			Online: true,
			IsSelf: true,
			Mounts: selfMounts,
		},
	}

	remoteIDs := slices.Clone(scope.accessibleMachines)
	slices.Sort(remoteIDs)
	for _, id := range remoteIDs {
		info := acp.VtlMachineInfo{
			ID:     id,
			Name:   id,
			OS:     "unknown",
			Shell:  shellHintForOS("unknown"),
			Online: false,
		}
		if mn := fleetByID[id]; mn != nil {
			if n := strings.TrimSpace(mn.GetName()); n != "" {
				info.Name = n
			}
			if o := strings.TrimSpace(mn.GetOs()); o != "" {
				info.OS = o
				info.Shell = shellHintForOS(o)
			}
			info.Online = mn.GetOnline()
		}
		for _, m := range scope.remoteMounts {
			if node.NormalizeID(m.GetNodeId()) == id && strings.TrimSpace(m.GetPath()) != "" {
				info.Mounts = append(info.Mounts, acp.VtlMachineMount{
					Path:     strings.TrimSpace(m.GetPath()),
					Label:    m.GetLabel(),
					ReadOnly: m.GetReadOnly(),
				})
			}
		}
		machines = append(machines, info)
	}

	return acp.VtlWhoamiResponse{
		ConversationID:     tc.ConversationID,
		MachineID:          selfID,
		OS:                 runtime.GOOS,
		AccessibleMachines: remoteIDs,
		Machines:           machines,
	}, nil
}
