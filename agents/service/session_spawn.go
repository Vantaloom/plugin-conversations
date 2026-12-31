package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/proc"
)

// spawnManagedSession starts a governed ACP child process via `sdk/go/proc` (0 raw `os/exec`,
// non-breakaway JobObject on Windows, `-pgid` + FD-3 watchdog on Unix), wires `MCP-over-ACP` +
// Loopback Streamable-HTTP MCP + v1 `fs/*` & `terminal/*` + `session/request_permission` BEFORE
// `session/new` (fixing Auggie W-08), and establishes the ACP session.
func (h *Handler) spawnManagedSession(
	ctx context.Context,
	req *acphostv1.StartTurnRequest,
	staticContract string,
	prefixSHA256 string,
	includeHistory bool,
) (*managedACPSession, error) {
	convID := req.GetConversationId()
	if err := h.awaitRetired(ctx, convID); err != nil {
		return nil, err
	}
	selfNodeID := h.env.EffectiveNodeID()
	roots, remoteMounts, remoteNodes := node.PartitionWorkspaces(req.GetWorkspaceRoots(), req.GetRemoteWorkspaces(), selfNodeID)
	accessibleMachines := mergeRemoteMachineIDs(req.GetAccessibleMachineIds(), remoteNodes, selfNodeID)
	var workspaceRoot string
	var workspaceRoots []string
	var processCwd string
	var unboundCleanupDir string

	if len(roots) > 0 {
		workspaceRoot = roots[0]
		workspaceRoots = roots
		processCwd = roots[0]
	} else {
		sp := h.scratchpadOf(convID)
		if sp == "" && h.sessionFiles != nil {
			sp, _ = h.scratchpadFor(ctx, convID)
		}
		if sp != "" {
			_ = os.MkdirAll(sp, 0o755)
			workspaceRoot = sp
			workspaceRoots = []string{sp}
			processCwd = sp
		} else {
			tmpUnbound, mkErr := os.MkdirTemp("", "unbound-cwd-"+sanitizePathToken(convID)+"-")
			if mkErr != nil {
				return nil, fmt.Errorf("create isolated unbound cwd: %w", mkErr)
			}
			_ = os.Chmod(tmpUnbound, 0o700)
			unboundCleanupDir = tmpUnbound
			processCwd = unboundCleanupDir
		}
	}

	acpSpec, httpSpec, setACPSess, unbindBinding, err := h.mcpBridge.BindSession(convID, selfNodeID)
	if err != nil {
		if unboundCleanupDir != "" {
			_ = os.RemoveAll(unboundCleanupDir)
		}
		return nil, err
	}
	binding := &directBinding{}
	unbindMCP := func() {
		binding.close()
		unbindBinding()
	}

	rtDir := filepath.Join(h.dataDir, "acp-runtimes", sanitizePathToken(convID))
	if err := os.MkdirAll(rtDir, 0o700); err != nil {
		unbindMCP()
		if unboundCleanupDir != "" {
			_ = os.RemoveAll(unboundCleanupDir)
		}
		return nil, err
	}

	ovState, _ := h.overridesStore.Get()
	settingsSnap := h.computeLaunchSettingsSnapshot(ctx, req, ovState)
	sub, err := h.conversationLaunchFor(ctx, req, ovState)
	if err != nil {
		unbindMCP()
		if unboundCleanupDir != "" {
			_ = os.RemoveAll(unboundCleanupDir)
		}
		return nil, fmt.Errorf("conversation models: %w", err)
	}
	settingsSnap.subagentModels = sub.key

	var deeplinkHandoff string
	// Record exactly the configuration handed to the process, even if the user
	// saves another edit while we are preparing its models or history.
	plan, priorRounds, activeAlias, baseRtID, err := h.prepareLaunchPlan(ctx, rtDir, staticContract, req, ovState, httpSpec, includeHistory, sub, &deeplinkHandoff, binding)
	if err != nil {
		unbindMCP()
		if unboundCleanupDir != "" {
			_ = os.RemoveAll(unboundCleanupDir)
		}
		return nil, err
	}
	if plan.GetConversationModelsBaked() {
		settingsSnap.conversationModels = sub.models.key
	}
	settingsSnap.officialSkills = sub.skillsKey
	if plan.GetRestartOnModelChange() {
		settingsSnap.startModel = launchModelKey(req.GetModelId())
	}

	hostSubagents := h.dispatchesHostSubagents(ctx, baseRtID, plan)
	isBuiltin := h.isBuiltinAgent(ctx, baseRtID)
	mountID := acpSpec.ServerID
	scope := mountScope{
		batchPrefix:       binding.prefix,
		textOnly:          binding.textOnly,
		contextGuardian:   h.acceptsContextGuardian(ctx, baseRtID),
		official:          plan.GetEffectiveTrackMode() == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		crossAgentOnly:    plan.GetCrossAgentToolsOnly(),
		noHostSubagents:   !isBuiltin && !hostSubagents,
		hasRemoteMachines: len(accessibleMachines) > 0,
		omit:              omitSet(plan.GetMountOmitTools()),
		extra:             omitSet(plan.GetMountExtraTools()),
	}
	h.setMountScope(mountID, scope)
	h.noteLaunchedSubagents(convID, launchedSubagents{baseRtID: baseRtID, track: plan.GetEffectiveTrackMode(), host: hostSubagents})
	unbindBridge := unbindMCP
	unbindMCP = func() {
		unbindBridge()
		h.dropMountScope(mountID)
	}

	cleanupPaths := slices.Clone(plan.GetEphemeralCleanupPaths())
	if unboundCleanupDir != "" {
		cleanupPaths = append(cleanupPaths, unboundCleanupDir)
	}
	h.ephemeral.track(cleanupPaths)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	var pendingHandoff string
	if includeHistory && strings.TrimSpace(plan.GetResumeAcpSessionId()) == "" {
		var parts []string
		if strings.TrimSpace(deeplinkHandoff) != "" {
			parts = append(parts, strings.TrimSpace(deeplinkHandoff))
		}
		if len(priorRounds) > 0 &&
			plan.GetRelayStrategy() == acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF {
			if safe := strings.TrimSpace(buildSafeHandoffFromCanonicalRounds(priorRounds)); safe != "" {
				parts = append(parts, safe)
			}
		}
		pendingHandoff = strings.Join(parts, "\n\n")
	}

	sess := &managedACPSession{
		host:                        h,
		conversationID:              convID,
		runtimeID:                   req.GetRuntimeId(),
		baseRuntimeID:               baseRtID,
		builtinAgent:                h.isBuiltinAgent(ctx, baseRtID),
		hostSubagents:               hostSubagents,
		acceptsContextGuardian:      h.acceptsContextGuardian(ctx, baseRtID),
		toolProfile:                 h.toolProfileForRuntime(ctx, baseRtID),
		keepsOwnSkillsExcludeSource: h.turnContextExcludedSource(ctx, baseRtID, ovState),
		nodeID:                      selfNodeID,
		launchRoots:                 slices.Clone(workspaceRoots),
		workspaceRoot:               workspaceRoot,
		workspaceRoots:              workspaceRoots,
		accessibleMachines:          accessibleMachines,
		remoteMounts:                remoteMounts,
		processCwd:                  processCwd,
		mcpServerID:                 mountID,
		vtlSessionToken:             h.mcpBridge.SessionToken(mountID),
		stdinW:                      inW,
		setACPSess:                  setACPSess,
		unbindMCP:                   unbindMCP,
		approvals:                   make(map[string]*pendingApproval),
		prefixSHA256:                prefixSHA256,
		ephemeralCleanupPaths:       cleanupPaths,
		trackMode:                   plan.GetEffectiveTrackMode(),
		launchAlias:                 activeAlias,
		launchConfigJSON:            strings.TrimSpace(req.GetLaunchConfigJson()),
		launchSettings:              settingsSnap,
		subagentAliases:             plan.GetSubagentModelAliases(),
		subagentDefault:             plan.GetSubagentDefaultModel(),
		subagentChoice:              plan.GetSubagentModelChoice(),
		modelsBaked:                 plan.GetConversationModelsBaked(),
		restartOnModelChange:        plan.GetRestartOnModelChange(),
		errorReplyMarker:            plan.GetErrorReplyMarker(),
		pendingHandoffPreamble:      pendingHandoff,
		reloadToolsInPlace:          plan.GetReloadToolsInPlace(),
		nativeAutoMode:              plan.GetAgentNativeAutoMode(),
		launchNativeDirs:            slices.Clone(plan.GetNativeDirs()),
		mountScope:                  scope,
		launchCommand:               append([]string{plan.GetExecutablePath()}, plan.GetArgs()...),
	}
	if view := h.mcpViewOf(convID); view != nil {
		sess.loadedToolsFP = view.effectiveFingerprint(scope)
	}

	peerCtx, peerCancel := context.WithCancel(context.Background())
	sess.peerCancel = peerCancel
	sess.peer = acp.NewPeerWithOptions(outR, inW, acp.PeerOptions{
		MaxFrameBytes: acp.DefaultMaxFrameBytes,
	})

	h.mcpBridge.AttachPeer(sess.peer)
	sess.registerClientHandlers()

	fullEnv := append(proc.UserEnviron(), plan.GetEnv()...)
	if sess.vtlSessionToken != "" && h.mcpBridge.BaseURL() != "" {
		fullEnv = proc.SetEnvVar(fullEnv, "VTL_SESSION_URL", h.mcpBridge.BaseURL())
		fullEnv = proc.SetEnvVar(fullEnv, "VTL_SESSION_TOKEN", sess.vtlSessionToken)
	}
	if vtlDir := h.resolveVtlBinaryDir(); vtlDir != "" {
		fullEnv = proc.PrependPathEnv(fullEnv, vtlDir)
	}
	mp, err := proc.Start(peerCtx, proc.Spec{
		Path:           plan.GetExecutablePath(),
		Args:           plan.GetArgs(),
		Dir:            processCwd,
		Env:            fullEnv,
		AllowBreakaway: false,
		Stdin:          inR,
		Stdout:         outW,
		Stderr:         stderrWriter{s: sess},
	})
	if err != nil {
		peerCancel()
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		unbindMCP()
		if rmErr := h.ephemeral.remove(cleanupPaths); rmErr != nil {
			log.Printf("[acp-host] %s: session temp dirs after a failed launch: %v", convID, rmErr)
		}
		return nil, err
	}
	sess.mp = mp

	go func() {
		_ = mp.Wait()
		_ = outW.Close()
		_ = inR.Close()
		sess.onProcessExited()
	}()
	go func() {
		_ = sess.peer.Serve(peerCtx)
		_, _ = io.Copy(io.Discard, outR)
	}()

	initCtx, initCancel := context.WithTimeout(ctx, 20*time.Second)
	defer initCancel()

	clientCaps, err := h.clientCapabilitiesFor(initCtx, convID)
	if err != nil {
		sess.closeNow()
		return nil, err
	}
	var initRes acp.InitializeResult
	if err := sess.peer.Call(initCtx, acp.MethodInitialize, acp.InitializeParams{
		ProtocolVersion:    acp.V1ProtocolVersion(),
		ClientInfo:         acp.PeerInfo{Name: "vantaloom-acp-host", Title: "Vantaloom", Version: "3.0.0"},
		ClientCapabilities: clientCaps,
	}, &initRes); err != nil {
		sess.closeNow()
		return nil, fmt.Errorf("acp initialize failed: %w", err)
	}
	sess.agentCaps = initRes.EffectiveCapabilities()
	sess.isV2 = initRes.ProtocolVersion.IsV2()

	isOfficial := sess.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION

	if !isOfficial && plan.GetUseProvidersSetRpc() {
		if !sess.agentCaps.SupportsProvidersSet() {
			sess.closeNow()
			return nil, fmt.Errorf("acp runtime %q does not support providers/set required for gateway redirection", req.GetRuntimeId())
		}
		if err := sess.peer.Call(initCtx, acp.MethodProvidersSet, acp.ProviderSetParams{
			ProviderID: "main",
			APIType:    plan.GetProvidersSetApiType(),
			BaseURL:    plan.GetProvidersSetBaseUrl(),
			Headers:    map[string]string{"Authorization": "Bearer vantaloom-local"},
		}, nil); err != nil {
			sess.closeNow()
			return nil, fmt.Errorf("acp providers/set failed: %w", err)
		}
	}

	var mcpList []acp.McpServerSpec
	if !plan.GetOmitMcpInSessionNew() {
		if !plan.GetForceHttpMcp() && sess.agentCaps.SupportsMcpOverACP() {
			mcpList = []acp.McpServerSpec{acpSpec}
		} else {
			mcpList = []acp.McpServerSpec{httpSpec}
		}
	} else {
		mcpList = []acp.McpServerSpec{}
	}

	var extraDirs []string
	if !plan.GetOmitAdditionalDirs() && sess.agentCaps.SupportsAdditionalDirectories() && len(workspaceRoots) > 1 {
		extraDirs = workspaceRoots[1:]
	}

	newParams := acp.SessionNewParams{
		Cwd:                   processCwd,
		AdditionalDirectories: extraDirs,
		McpServers:            mcpList,
	}
	baseContract := staticContract
	if sess.launchSettings.preserveOfficialPrompt {
		baseContract = ""
	}
	effectiveContract := decorateContractWithSessionID(
		decorateContractForWorkspace(baseContract, workspaceRoots, h.scratchpadOf(convID), isOfficial), convID, isOfficial)
	if !isOfficial && strings.TrimSpace(effectiveContract) != "" {
		newParams.SystemPrompt = &acp.SystemPromptSpec{
			Mode:    "append",
			Content: effectiveContract,
		}
	}
	if rawMeta := strings.TrimSpace(plan.GetSessionNewMetaJson()); rawMeta != "" && rawMeta != "{}" {
		var metaMap map[string]any
		if json.Unmarshal([]byte(rawMeta), &metaMap) == nil && len(metaMap) > 0 {
			newParams.Meta = metaMap
		}
	}

	newCtx, newCancel := context.WithTimeout(ctx, 45*time.Second)
	defer newCancel()

	var newRes acp.SessionNewResult
	resumeID := strings.TrimSpace(plan.GetResumeAcpSessionId())
	if resumeID != "" {
		resumeParams := acp.SessionResumeParams{
			SessionID:  resumeID,
			Cwd:        processCwd,
			McpServers: mcpList,
		}
		if err := sess.peer.Call(newCtx, acp.MethodSessionResume, resumeParams, &newRes); err != nil {
			if loadErr := sess.peer.Call(newCtx, acp.MethodSessionLoad, acp.SessionLoadParams(resumeParams), &newRes); loadErr != nil {
				sess.closeNow()
				return nil, fmt.Errorf("acp session/resume (%s) failed: %w", resumeID, err)
			}
		}
		if strings.TrimSpace(newRes.SessionID) == "" {
			newRes.SessionID = resumeID
		}
	} else if err := sess.peer.Call(newCtx, acp.MethodSessionNew, newParams, &newRes); err != nil {
		sess.closeNow()
		return nil, fmt.Errorf("acp session/new failed: %w", err)
	}

	sess.acpSessionID = newRes.SessionID
	sess.sessionNewParams = newParams
	sess.advertisedModes = extractAdvertisedModeIDs(newRes.Modes)
	sess.configOptionIDs = extractConfigOptionIDs(newRes.ConfigOptions)
	sess.noteConfigOptions(newRes.ConfigOptions)
	trimmedModels := bytes.TrimSpace(newRes.Models)
	sess.hasLegacyModels = len(trimmedModels) > 0 && !bytes.Equal(trimmedModels, []byte("null"))
	setACPSess(newRes.SessionID)
	sess.syncNativeDirs(initCtx)
	if sess.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		// L87: only a fresh session's current thinking level is the agent's default for its current model.
		if discovered := acp.ExtractSessionModels(newRes, resumeID == ""); len(discovered) > 0 {
			h.recordDiscoveredModels(req.GetRuntimeId(), discovered)
		}
	}
	go h.captureContextSources(sess)
	return sess, nil
}

func extractAdvertisedModeIDs(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj struct {
		AvailableModes []struct {
			ID string `json:"id"`
		} `json:"availableModes"`
	}
	if json.Unmarshal(trimmed, &obj) == nil && len(obj.AvailableModes) > 0 {
		out := make([]string, 0, len(obj.AvailableModes))
		for _, m := range obj.AvailableModes {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, id)
			}
		}
		return out
	}
	var arr []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 {
		out := make([]string, 0, len(arr))
		for _, m := range arr {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, id)
			}
		}
		return out
	}
	return nil
}

func extractConfigOptionIDs(opts []acp.SessionConfigOption) []string {
	if len(opts) == 0 {
		return nil
	}
	out := make([]string, 0, len(opts))
	for _, opt := range opts {
		if id := strings.ToLower(strings.TrimSpace(opt.ID)); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
