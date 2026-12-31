package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/proc"
)

func (h *Handler) prepareLaunchPlan(
	ctx context.Context,
	runtimeDataDir string,
	staticContract string,
	req *acphostv1.StartTurnRequest,
	ovState persistedOverridesState,
	httpSpec acp.McpServerSpec,
	includeHistory bool,
	sub conversationLaunch,
	deeplinkOut *string,
	bindings ...*directBinding,
) (*acphostv1.AcpLaunchPlan, []*acphostv1.CanonicalRound, string, string, error) {
	selfNodeID := h.env.EffectiveNodeID()
	roots, remoteMounts, remoteNodes := node.PartitionWorkspaces(req.GetWorkspaceRoots(), req.GetRemoteWorkspaces(), selfNodeID)
	accessibleMachines := mergeRemoteMachineIDs(req.GetAccessibleMachineIds(), remoteNodes, selfNodeID)

	if custom := req.GetCustomCommand(); custom != nil && strings.TrimSpace(custom.GetPath()) != "" {
		env := slices.Clone(adapterkit.DefaultSilentEnv)
		for k, v := range custom.GetEnv() {
			env = append(env, k+"="+v)
		}
		isOfficial := req.GetTrackMode() == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
		metaJSON := "{}"
		if !isOfficial && req.GetStripNativeTools() {
			metaJSON = `{"disableBuiltInTools":true}`
		}
		plan := &acphostv1.AcpLaunchPlan{
			ExecutablePath:     strings.TrimSpace(custom.GetPath()),
			Args:               slices.Clone(custom.GetArgs()),
			Env:                env,
			SessionNewMetaJson: metaJSON,
			EffectiveTrackMode: req.GetTrackMode(),
		}
		if !isOfficial {
			if gw := strings.TrimRight(strings.TrimSpace(req.GetGatewayBaseUrl()), "/"); gw != "" {
				plan.UseProvidersSetRpc = true
				plan.ProvidersSetApiType = adapterkit.FirstNonEmpty(req.GetGatewayApiType(), "anthropic")
				plan.ProvidersSetBaseUrl = gw
			}
		}
		return plan, nil, "", req.GetRuntimeId(), nil
	}

	h.ensureAdaptersSynced(ctx)
	rtID := strings.TrimSpace(req.GetRuntimeId())
	if rtID == "" {
		return nil, nil, "", "", errors.New("runtime_id is required")
	}

	ovPersisted, hasOv, baseRtID := resolveEffectiveOverrideForTurn(req, ovState)
	var ovProto *acphostv1.RuntimeOverrideConfig
	var activeAlias string
	if hasOv {
		ovProto = persistedToProtoOverride(ovPersisted)
		activeAlias = strings.TrimSpace(ovProto.GetLaunchAlias())
	}
	if baseRtID != rtID {
		if baseOv, hasBase := ovState.Overrides[baseRtID]; hasBase && baseOv.Disabled {
			return nil, nil, activeAlias, baseRtID, fmt.Errorf("base acp adapter %q for derived profile %q is disabled", baseRtID, rtID)
		}
	}

	requestedTrack := h.resolveEffectiveTrackForTurn(ctx, req.GetTrackMode(), ovPersisted, hasOv, baseRtID)

	var defaultStrip, preserveNative *bool
	if ovProto != nil {
		defaultStrip, preserveNative = ovProto.DefaultStripNativeTools, ovProto.PreserveNativeToolsInGateway
	}
	strip := resolveStripNativeTools(req.GetStripNativeTools(), defaultStrip, preserveNative, requestedTrack)
	preservePrompt := preserveNative != nil && *preserveNative
	gwURL := strings.TrimSpace(req.GetGatewayBaseUrl())
	gwType := strings.TrimSpace(req.GetGatewayApiType())
	var directURL, directKey string
	var directHeaders map[string]string

	switch requestedTrack {
	case acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION:
		gwURL = ""
		gwType = ""
	case acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT:
		gwURL = ""
		gwType = ""
		directURL = strings.TrimSpace(ovPersisted.DirectBaseURL)
		if directURL == "" {
			return nil, nil, "", baseRtID, errors.New("当前智能体缺少专属直连地址，请在智能体设置中检查地址和密钥后重试")
		}
		var decErr error
		directKey, decErr = h.decryptSecret(ovPersisted.DirectAPIKeyCipher)
		if decErr != nil {
			return nil, nil, activeAlias, baseRtID, fmt.Errorf("decrypt direct API key for %q: %w", rtID, decErr)
		}
		directHeaders = maps.Clone(ovPersisted.DirectHeaders)
		// Only this public adapter field may come from a snapshot. The override
		// passed to the adapter owns a copy of the profile's environment.
		if options := frozenDirectOptions(rtID, req.GetLaunchConfigJson()); options != "" {
			if ovProto.ExtraEnv == nil {
				ovProto.ExtraEnv = make(map[string]string)
			}
			ovProto.ExtraEnv["VTL_ACP_DIRECT_OPTIONS"] = options
		}
		activeAlias = ""
	default:
		if gwURL == "" && strings.TrimSpace(h.env.KernelURL) != "" {
			gwURL = strings.TrimRight(strings.TrimSpace(h.env.KernelURL), "/") + "/v3/llm-proxy"
		}
		if ovProto == nil || strings.TrimSpace(ovProto.GetBaseRuntimeId()) == "" {
			activeAlias = ""
		}
	}

	outboundProxyURL := ""
	if ovProto != nil && strings.TrimSpace(ovProto.GetProxyId()) != "" {
		var pErr error
		outboundProxyURL, pErr = h.resolveOutboundProxyURL(ctx, ovProto.GetProxyId())
		if pErr != nil {
			return nil, nil, activeAlias, baseRtID, pErr
		}
	}

	if requestedTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT && ovProto != nil {
		if provider := ovProto.ExtraEnv[policyEnv]; provider != "" {
			if len(bindings) == 0 || directKey == "" || len(directHeaders) != 0 {
				return nil, nil, activeAlias, baseRtID, errors.New("托管直连需要已配置的会话和专属密钥，禁止额外请求头")
			}
			binding := bindings[0]
			if err := h.openDirect(ctx, binding, req.GetConversationId(), provider, baseRtID, directURL, directKey, outboundProxyURL); err != nil {
				return nil, nil, activeAlias, baseRtID, err
			}
			binding.runtime = rtID
			directURL, directKey = binding.url, binding.localKey
			outboundProxyURL = "direct"
			ovProto.DirectBaseUrl = directURL
			ovProto.ExtraEnv["VTL_ACP_DIRECT_OPERATIONS"] = strings.Join([]string{
				fmt.Sprintf("text-only=%t", binding.textOnly),
				fmt.Sprintf("native-search=%t", binding.nativeSearch),
			}, ",")
		}
	}

	var priorRounds []*acphostv1.CanonicalRound
	if includeHistory && strings.TrimSpace(req.GetConversationId()) != "" {
		var deeplink string
		var loadErr error
		excludeRound := req.GetRoundId()
		if retry := turnRetryOf(ctx); retry != nil && retry.resumes {
			excludeRound = "" // the agent goes on in this round: what it did in it is part of what it knows
		}
		priorRounds, deeplink, loadErr = h.resolveLaunchHistory(ctx, req.GetConversationId(), excludeRound, baseRtID, requestedTrack)
		if loadErr != nil {
			return nil, nil, activeAlias, baseRtID, fmt.Errorf("load canonical conversation history for %q: %w", req.GetConversationId(), loadErr)
		}
		if deeplinkOut != nil {
			*deeplinkOut = deeplink
		}
	}

	isOfficialReq := requestedTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	baseContract := staticContract
	if preservePrompt {
		baseContract = ""
	}
	effectiveContract := decorateContractWithSessionID(
		decorateContractForWorkspace(baseContract, roots, h.scratchpadOf(req.GetConversationId()), isOfficialReq),
		req.GetConversationId(), isOfficialReq)

	clients := h.activeAdapterClients()
	if adapterCli, ok := clients[baseRtID]; ok {
		hdrs := make([]*acphostv1.AcpMcpHeader, 0, len(httpSpec.Headers))
		for _, kv := range httpSpec.Headers {
			hdrs = append(hdrs, &acphostv1.AcpMcpHeader{Name: kv.Name, Value: kv.Value})
		}
		res, err := adapterCli.PrepareLaunch(ctx, connect.NewRequest(&acphostv1.PrepareLaunchRequest{
			RuntimeId:             rtID,
			RuntimeDataDir:        runtimeDataDir,
			WorkspaceRoots:        roots,
			StripNativeTools:      strip,
			StaticHarnessContract: effectiveContract,
			ModelId:               req.GetModelId(),
			ModeId:                req.GetModeId(),
			Effort:                req.GetEffort(),
			GatewayBaseUrl:        gwURL,
			GatewayApiType:        gwType,
			HttpMcpEndpoint: &acphostv1.AcpMcpEndpoint{
				Name:          httpSpec.Name,
				TransportType: httpSpec.Type,
				Url:           httpSpec.URL,
				Headers:       hdrs,
			},
			ExtraBinDirs:   h.extraBinDirsForRuntime(baseRtID),
			UserOverride:   ovProto,
			ConversationId: req.GetConversationId(),
			PriorRounds:    priorRounds,
			KernelUrl:      h.env.KernelURL,
			// Never forward `builtin.acp`'s Stage-2 internal token in PrepareLaunchRequest; trusted adapters read their own `VTL_INTERNAL_TOKEN` env.
			InternalToken:    "",
			TrackMode:        requestedTrack,
			DirectBaseUrl:    directURL,
			DirectApiKey:     directKey,
			DirectHeaders:    directHeaders,
			OutboundProxyUrl: outboundProxyURL,

			SubagentModelIds:        sub.ids,
			SubagentInheritDisabled: sub.inheritOff,
			SubagentModels:          sub.infos,
			SubagentModelSlots:      sub.slots,
			SkillFolders:            sub.skills,
			ContextSyncDisabled:     ovState.Overrides[baseRtID].DisableContextSync,

			ConversationModelIds:         sub.models.ids,
			ConversationModelsRestricted: sub.models.restricted,
			ConversationModels:           sub.models.infos,

			AccessibleMachineIds: accessibleMachines,
			RemoteWorkspaces:     remoteMounts,
		}))
		if err != nil {
			return nil, nil, activeAlias, baseRtID, err
		}
		if res.Msg.GetPlan() == nil {
			return nil, nil, activeAlias, baseRtID, fmt.Errorf("adapter %q returned empty launch plan", rtID)
		}
		return res.Msg.GetPlan(), priorRounds, activeAlias, baseRtID, nil
	}

	if ovProto != nil && ovProto.GetIsCustomClient() {
		if ovProto.GetDisabled() {
			return nil, nil, activeAlias, baseRtID, fmt.Errorf("custom acp client %q is disabled", rtID)
		}
		bin := adapterkit.FirstNonEmpty(ovProto.GetLaunchAlias(), ovProto.GetExecutablePath())
		resolved, ok := proc.ResolveExecutable(bin, h.extraBinDirs...)
		if !ok {
			if st, err := os.Stat(bin); err == nil && !st.IsDir() {
				resolved = bin
			} else {
				return nil, nil, activeAlias, baseRtID, fmt.Errorf("custom acp client %q executable %q not found", rtID, bin)
			}
		}
		args := append(slices.Clone(ovProto.GetDefaultArgs()), ovProto.GetExtraArgs()...)
		env := slices.Clone(adapterkit.DefaultSilentEnv)
		if outboundProxyURL != "" && !strings.EqualFold(outboundProxyURL, "direct") {
			env = append(env,
				"HTTP_PROXY="+outboundProxyURL,
				"HTTPS_PROXY="+outboundProxyURL,
				"ALL_PROXY="+outboundProxyURL,
				"http_proxy="+outboundProxyURL,
				"https_proxy="+outboundProxyURL,
				"all_proxy="+outboundProxyURL,
				"NO_PROXY=127.0.0.1,localhost,::1",
				"no_proxy=127.0.0.1,localhost,::1",
			)
		}
		for k, v := range ovProto.GetExtraEnv() {
			if strings.TrimSpace(k) != "" {
				env = append(env, k+"="+v)
			}
		}
		return &acphostv1.AcpLaunchPlan{
			ExecutablePath:     resolved,
			Args:               args,
			Env:                env,
			SessionNewMetaJson: "{}",
			ForceHttpMcp:       !ovProto.GetSupportsMcpOverAcp(),
			RelayStrategy:      acphostv1.HistoryRelayStrategy_HISTORY_RELAY_STRATEGY_SAFE_PROMPT_HANDOFF,
			EffectiveTrackMode: requestedTrack,
		}, priorRounds, activeAlias, baseRtID, nil
	}

	return nil, nil, activeAlias, baseRtID, fmt.Errorf("acp adapter plugin for runtime %q (acp.adapter.%s) is not installed or enabled", rtID, baseRtID)
}

func cleanRoots(in []string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, r := range in {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		clean := filepath.Clean(r)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

var pathSanitizeSeq atomic.Uint64

func sanitizePathToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return strconv.FormatUint(pathSanitizeSeq.Add(1), 10)
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
