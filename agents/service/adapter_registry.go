package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	kernelv1 "vantaloom.dev/proto/gen/vantaloom/kernel/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/proc"
)

const AdapterCapabilityPrefix = "acp.adapter."

// SetDirectAdapter hot-mounts or removes an in-memory `AcpAdapterServiceClient` (for unit & hot-swap tests).
func (h *Handler) SetDirectAdapter(runtimeID string, cli acp_hostv1connect.AcpAdapterServiceClient) {
	rtID := strings.TrimPrefix(strings.TrimSpace(runtimeID), AdapterCapabilityPrefix)
	if rtID == "" {
		return
	}
	h.adapterMu.Lock()
	if cli == nil {
		delete(h.directAdapters, rtID)
	} else {
		h.directAdapters[rtID] = cli
	}
	h.adapterMu.Unlock()
	h.invalidateRuntimeCache()
}

// StartReactiveWatcher subscribes to `kernel.plugins` so `acp.adapter.*` client plugins are discovered
// and evicted via zero-polling push notifications.
func (h *Handler) StartReactiveWatcher(scope *plugin.Scope) {
	if h.kernelClient == nil {
		return
	}
	h.watchingTopic.Store(true)
	scope.Go("acp-host.watch-adapters", func(ctx context.Context) {
		for ctx.Err() == nil {
			stream, err := h.kernelClient.SubscribeTopics(ctx, connect.NewRequest(&kernelv1.SubscribeTopicsRequest{
				Subscriptions: []*kernelv1.TopicSubscription{
					{Topic: "kernel.plugins", ResumeFromSeq: 0},
				},
				HeartbeatIntervalMs: 15_000,
			}))
			if err != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(500 * time.Millisecond):
					continue
				}
			}
			for stream.Receive() {
				msg := stream.Msg()
				if msg.GetTopic() != "kernel.plugins" || len(msg.GetPayload()) == 0 {
					continue
				}
				var summaries []*kernelv1.PluginStateSummary
				if json.Unmarshal(msg.GetPayload(), &summaries) == nil {
					h.reconcileAdaptersFromSummaries(summaries)
				}
			}
			_ = stream.Close()
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
	})
}

func (h *Handler) ensureAdaptersSynced(ctx context.Context) {
	if h.watchingTopic.Load() && h.hasInitialSync.Load() {
		return
	}
	if h.kernelClient == nil {
		h.hasInitialSync.Store(true)
		return
	}
	lCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	res, err := h.kernelClient.ListPlugins(lCtx, connect.NewRequest(&kernelv1.ListPluginsRequest{}))
	cancel()
	if err == nil {
		h.reconcileAdaptersFromSummaries(res.Msg.GetPlugins())
	}
}

func (h *Handler) reconcileAdaptersFromSummaries(summaries []*kernelv1.PluginStateSummary) {
	next := make(map[string]string)
	nextOwners := make(map[string]string)
	for _, p := range summaries {
		if !p.GetEnabled() || p.GetSupersededBy() != "" || p.GetRuntimeState() == kernelv1.PluginRuntimeState_PLUGIN_RUNTIME_STATE_CIRCUIT_OPEN {
			continue
		}
		ownerSig := fmt.Sprintf("%s|%s|%d", p.GetPluginId(), p.GetVersion(), p.GetRevision())
		for _, prov := range p.GetProvides() {
			if strings.HasPrefix(prov, AdapterCapabilityPrefix) {
				rtID := strings.TrimPrefix(prov, AdapterCapabilityPrefix)
				if rtID != "" {
					next[rtID] = prov
					nextOwners[rtID] = ownerSig
				}
			}
		}
	}

	h.adapterMu.Lock()
	changed := !maps.Equal(h.discoveredCaps, next) || !maps.Equal(h.discoveredOwners, nextOwners)
	var evictedRuntimes []string
	for rtID, oldOwner := range h.discoveredOwners {
		if _, hasDirect := h.directAdapters[rtID]; hasDirect {
			continue
		}
		if newOwner, ok := nextOwners[rtID]; !ok || newOwner != oldOwner {
			evictedRuntimes = append(evictedRuntimes, rtID)
		}
	}
	h.discoveredCaps = next
	h.discoveredOwners = nextOwners
	h.adapterMu.Unlock()
	h.hasInitialSync.Store(true)

	if len(evictedRuntimes) > 0 {
		h.evictSessionsByRuntime(evictedRuntimes)
	}
	if changed {
		h.invalidateRuntimeCache()
	}
}

// evictSessionsByRuntime closes active sessions matching `runtimeIDs` AND any derived standalone profile
// sessions whose `baseRuntimeID` matches an evicted base runtime.
func (h *Handler) evictSessionsByRuntime(runtimeIDs []string) {
	evictSet := make(map[string]struct{}, len(runtimeIDs)*2)
	for _, rt := range runtimeIDs {
		trimmed := strings.TrimSpace(rt)
		if trimmed != "" {
			evictSet[trimmed] = struct{}{}
		}
	}
	if h.overridesStore != nil {
		if st, _ := h.overridesStore.Get(); st.Overrides != nil {
			for id, ov := range st.Overrides {
				baseID := strings.TrimSpace(ov.BaseRuntimeID)
				if baseID != "" {
					if _, baseEvicted := evictSet[baseID]; baseEvicted {
						evictSet[id] = struct{}{}
					}
				}
			}
		}
	}

	var toClose []*managedACPSession
	h.sessMu.Lock()
	for cid, sess := range h.sessions {
		_, matchRT := evictSet[sess.runtimeID]
		_, matchBase := evictSet[sess.baseRuntimeID]
		if matchRT || matchBase {
			toClose = append(toClose, sess)
			delete(h.sessions, cid)
		}
	}
	h.sessMu.Unlock()
	for _, sess := range toClose {
		h.closeForRestart(sess, restartForConfig)
	}
}

// storeRuntimeProbe caches a probe started at generation gen — unless an override was deleted or changed while it ran
// (the cache was invalidated since): that older answer must not refill it (L49: a deleted agent came back until the
// page was reopened). It reports whether it stored.
func (h *Handler) storeRuntimeProbe(gen uint64, probed []*acphostv1.AgentRuntimeDescriptor, at time.Time) bool {
	h.runtimeCacheMu.Lock()
	defer h.runtimeCacheMu.Unlock()
	if h.runtimeCacheGen != gen {
		return false
	}
	h.cachedRuntimes = probed
	h.cachedAt = at
	return true
}

func (h *Handler) invalidateRuntimeCache() {
	h.runtimeCacheMu.Lock()
	h.cachedRuntimes = nil
	h.cachedAt = time.Time{}
	h.runtimeCacheGen++
	h.runtimeCacheMu.Unlock()
}

// runtimeDescriptorOf is an adapter's descriptor of an agent kind (its base runtime id), from the runtime list the
// host keeps; nil when no adapter describes it. Vendor differences are read from here (B1), not from runtime ids.
func (h *Handler) runtimeDescriptorOf(ctx context.Context, baseRtID string) *acphostv1.AgentRuntimeDescriptor {
	res, err := h.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{}))
	if err != nil {
		return nil
	}
	for _, rt := range res.Msg.GetRuntimes() {
		if rt.GetId() == baseRtID {
			return rt
		}
	}
	return nil
}

// isBuiltinAgent: Vantaloom's own agent (its adapter declares AGENT_RUNTIME_KIND_BUILTIN) — every Vantaloom tool is
// its own tool set on any track, and it dispatches sub-agents with its own spawn_subagent.
func (h *Handler) isBuiltinAgent(ctx context.Context, baseRtID string) bool {
	return h.runtimeDescriptorOf(ctx, baseRtID).GetKind() == acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_BUILTIN
}

// dispatchesHostSubagents: the agent dispatches sub-agents with Vantaloom's spawn_subagent, run by the host — it gets
// the sub-agent model notice, and no vantaloom_remote_subagent beside it. Either its adapter declares it for every
// launch (Vantaloom, pi), or the plan of this launch does: an agent may have host sub-agents only without its own tools.
func (h *Handler) dispatchesHostSubagents(ctx context.Context, baseRtID string, plan *acphostv1.AcpLaunchPlan) bool {
	return plan.GetDispatchesHostSubagents() || h.alwaysDispatchesHostSubagents(ctx, baseRtID)
}

// alwaysDispatchesHostSubagents is what the adapter declares for every launch: the answer before there is a plan.
func (h *Handler) alwaysDispatchesHostSubagents(ctx context.Context, baseRtID string) bool {
	return h.runtimeDescriptorOf(ctx, baseRtID).GetDispatchesHostSubagents()
}

// acceptsContextGuardian: the context guardian plugin may watch this agent and remind it to compact (its adapter
// declares accepts_context_guardian).
func (h *Handler) acceptsContextGuardian(ctx context.Context, baseRtID string) bool {
	return h.runtimeDescriptorOf(ctx, baseRtID).GetAcceptsContextGuardian()
}

// resolveEffectiveTrackForTurn (P0-04) resolves the authoritative track mode for a turn request:
//  1. Explicit `reqTrack` on the request if specified;
//  2. Effective override's `DefaultTrackMode` (including frozen `launchConfigJson` snapshot) if specified;
//  3. Adapter's authoritative `AgentRuntimeDescriptor.DefaultTrackMode` (e.g. OFFICIAL_SUBSCRIPTION for external CLIs,
//     CUSTOM_GATEWAY for builtin Vantaloom).
func (h *Handler) resolveEffectiveTrackForTurn(
	ctx context.Context,
	reqTrack acphostv1.AgentTrackMode,
	ovEffective persistedRuntimeOverride,
	hasOv bool,
	baseRtID string,
) acphostv1.AgentTrackMode {
	if reqTrack != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
		return reqTrack
	}
	if hasOv && ovEffective.DefaultTrackMode != 0 {
		return acphostv1.AgentTrackMode(ovEffective.DefaultTrackMode)
	}
	if desc := h.runtimeDescriptorOf(ctx, baseRtID); desc != nil && desc.GetDefaultTrackMode() != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
		return desc.GetDefaultTrackMode()
	}
	return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED
}

// officialExcludedSource (H12): when an official-subscription agent cannot switch off its own user-level skills and
// MCP servers (adapter descriptor official_keeps_own_context = true), omit that same adapter's synced items from
// Vantaloom's mount for this session so they are never mounted twice.
func (h *Handler) officialExcludedSource(ctx context.Context, baseRtID string, track acphostv1.AgentTrackMode, ovState persistedOverridesState) string {
	if track != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		return ""
	}
	if ovState.Overrides[baseRtID].DisableContextSync {
		return ""
	}
	if h.runtimeDescriptorOf(ctx, baseRtID).GetOfficialKeepsOwnContext() {
		return baseRtID
	}
	return ""
}

// turnContextExcludedSource (H12 / P1-01): when an agent keeps scanning some of its own user-level skills on every
// track (`keeps_own_skills_all_tracks = true`, e.g. ~/.agents/skills under an isolated --gemini-dir), name it to the
// turn-context providers; with the turn's track they leave out only what it reads natively there (R1).
func (h *Handler) turnContextExcludedSource(ctx context.Context, baseRtID string, ovState persistedOverridesState) string {
	if ovState.Overrides[baseRtID].DisableContextSync {
		return ""
	}
	if h.runtimeDescriptorOf(ctx, baseRtID).GetKeepsOwnSkillsAllTracks() {
		return baseRtID
	}
	return ""
}

func (h *Handler) activeAdapterClients() map[string]acp_hostv1connect.AcpAdapterServiceClient {
	h.adapterMu.RLock()
	out := make(map[string]acp_hostv1connect.AcpAdapterServiceClient, len(h.discoveredCaps)+len(h.directAdapters))
	for rtID, capName := range h.discoveredCaps {
		out[rtID] = h.adapterClientForCapability(capName)
	}
	for rtID, cli := range h.directAdapters {
		out[rtID] = cli
	}
	h.adapterMu.RUnlock()
	return out
}

func (h *Handler) adapterClientForCapability(capName string) acp_hostv1connect.AcpAdapterServiceClient {
	if cached, ok := h.adapterClients.Load(capName); ok {
		return cached.(acp_hostv1connect.AcpAdapterServiceClient)
	}
	cli := acp_hostv1connect.NewAcpAdapterServiceClient(h.env.CapabilityClient(capName), h.env.KernelURL)
	actual, _ := h.adapterClients.LoadOrStore(capName, cli)
	return actual.(acp_hostv1connect.AcpAdapterServiceClient)
}

func (h *Handler) ListAgentRuntimes(
	ctx context.Context,
	req *connect.Request[acphostv1.ListAgentRuntimesRequest],
) (*connect.Response[acphostv1.ListAgentRuntimesResponse], error) {
	h.ensureAdaptersSynced(ctx)
	now := time.Now()

	h.runtimeCacheMu.RLock()
	cached := h.cachedRuntimes
	fresh := !req.Msg.GetForceRefresh() && len(cached) > 0 && now.Sub(h.cachedAt) < 15*time.Second
	gen := h.runtimeCacheGen
	h.runtimeCacheMu.RUnlock()

	if !fresh {
		cached = h.probeRuntimesFromAdapters(ctx)
		h.storeRuntimeProbe(gen, cached, now)
	}

	nodeID := "local"
	if t := req.Msg.GetTarget(); t != nil && strings.TrimSpace(t.GetNodeId()) != "" {
		nodeID = t.GetNodeId()
	}
	rev := h.revSeq.Add(1)
	return connect.NewResponse(&acphostv1.ListAgentRuntimesResponse{
		Envelope: &commonv1.AsyncEnvelope{
			Phase: commonv1.AsyncPhase_ASYNC_PHASE_READY,
			Resource: &commonv1.ResourceMeta{
				Revision:        rev,
				UpdatedAtUnixMs: now.UnixMilli(),
				NodeId:          nodeID,
			},
		},
		NodeId:   nodeID,
		Os:       runtime.GOOS + "/" + runtime.GOARCH,
		Runtimes: cached,
	}), nil
}

func (h *Handler) probeRuntimesFromAdapters(ctx context.Context) []*acphostv1.AgentRuntimeDescriptor {
	osArch := runtime.GOOS + "/" + runtime.GOARCH
	ovState, _ := h.overridesStore.Get()
	clients := h.activeAdapterClients()

	type adapterResult struct {
		rtID string
		desc *acphostv1.AgentRuntimeDescriptor
	}
	results := make([]adapterResult, 0, len(clients))
	var resMu sync.Mutex
	var wg sync.WaitGroup

	for rtID, cli := range clients {
		wg.Add(1)
		go func(id string, c acp_hostv1connect.AcpAdapterServiceClient) {
			defer wg.Done()
			var ovPersisted persistedRuntimeOverride
			var hasOv bool
			var ovProto *acphostv1.RuntimeOverrideConfig
			if persisted, ok := ovState.Overrides[id]; ok {
				ovPersisted = persisted
				hasOv = true
				ovProto = persistedToProtoOverride(persisted)
			}
			dCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			res, err := c.DescribeAdapter(dCtx, connect.NewRequest(&acphostv1.DescribeAdapterRequest{
				ExtraBinDirs: h.extraBinDirsForRuntime(id),
				UserOverride: ovProto,
			}))
			cancel()
			if err != nil || res.Msg.GetRuntime() == nil {
				return
			}
			desc := res.Msg.GetRuntime()
			if ovProto != nil && ovProto.GetDisabled() {
				desc.Installed = false
			}
			if len(desc.GetOfficialModels()) > 0 {
				// L87: what the adapter read merged with what the agent reported before (thinking levels it left out).
				h.recordProtoOfficialModels(id, desc.GetOfficialModels())
				if merged := h.getCachedOfficialModels(id); len(merged) > 0 {
					desc.OfficialModels = merged
				}
			} else if cachedModels := h.getCachedOfficialModels(id); len(cachedModels) > 0 {
				desc.OfficialModels = cachedModels
			}
			if hasOv {
				applyPersistedOverrideToDescriptor(desc, ovPersisted)
			}
			resMu.Lock()
			results = append(results, adapterResult{rtID: id, desc: desc})
			resMu.Unlock()
		}(rtID, cli)
	}
	wg.Wait()

	// Append user-spun-off Derived Agent Profiles (`base_runtime_id != ""`) backed by an active adapter plugin.
	var derivedIDs []string
	for id, ov := range ovState.Overrides {
		if strings.TrimSpace(ov.BaseRuntimeID) != "" {
			if _, isPrimary := clients[id]; !isPrimary {
				if _, baseActive := clients[strings.TrimSpace(ov.BaseRuntimeID)]; baseActive {
					derivedIDs = append(derivedIDs, id)
				}
			}
		}
	}
	slices.Sort(derivedIDs)
	for _, id := range derivedIDs {
		ov := ovState.Overrides[id]
		baseID := strings.TrimSpace(ov.BaseRuntimeID)
		baseCli := clients[baseID]
		ovProto := persistedToProtoOverride(ov)
		if ovProto.GetExecutablePath() == "" && strings.TrimSpace(ovState.Overrides[baseID].ExecutablePath) != "" {
			ovProto.ExecutablePath = strings.TrimSpace(ovState.Overrides[baseID].ExecutablePath)
		}
		dCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res, err := baseCli.DescribeAdapter(dCtx, connect.NewRequest(&acphostv1.DescribeAdapterRequest{
			ExtraBinDirs: h.extraBinDirsForRuntime(baseID),
			UserOverride: ovProto,
		}))
		cancel()
		if err != nil || res.Msg.GetRuntime() == nil {
			continue
		}
		desc := res.Msg.GetRuntime()
		desc.Id = id
		desc.BaseRuntimeId = baseID
		desc.IsDerivedProfile = true
		desc.Name = adapterkit.FirstNonEmpty(ov.DisplayName, desc.GetName()+" ("+id+")")
		if ov.Disabled || ovState.Overrides[baseID].Disabled {
			desc.Installed = false
		}
		if cachedModels := h.getCachedOfficialModels(id); len(cachedModels) > 0 {
			desc.OfficialModels = cachedModels
		} else if len(desc.GetOfficialModels()) == 0 {
			desc.OfficialModels = h.getCachedOfficialModels(baseID)
		}
		applyPersistedOverrideToDescriptor(desc, ov)
		desc.ContextSyncDisabled = ovState.Overrides[baseID].DisableContextSync
		results = append(results, adapterResult{rtID: id, desc: desc})
	}

	slices.SortFunc(results, func(a, b adapterResult) int {
		oa := a.desc.GetSortOrder()
		ob := b.desc.GetSortOrder()
		if oa > 0 && ob > 0 && oa != ob {
			return cmp.Compare(oa, ob)
		}
		if oa > 0 && ob <= 0 {
			return -1
		}
		if ob > 0 && oa <= 0 {
			return 1
		}
		return cmp.Compare(a.rtID, b.rtID)
	})
	out := make([]*acphostv1.AgentRuntimeDescriptor, 0, len(results)+len(ovState.Overrides))
	for _, r := range results {
		out = append(out, r.desc)
	}

	// Append user-registered custom ACP clients not backed by a separate adapter plugin.
	var customIDs []string
	for id, ov := range ovState.Overrides {
		if ov.IsCustomClient {
			if _, covered := clients[id]; !covered {
				customIDs = append(customIDs, id)
			}
		}
	}
	slices.Sort(customIDs)
	for _, id := range customIDs {
		ov := ovState.Overrides[id]
		resolved, installed := "", false
		if !ov.Disabled && strings.TrimSpace(ov.ExecutablePath) != "" {
			if found, ok := proc.ResolveExecutable(ov.ExecutablePath, h.extraBinDirs...); ok {
				resolved, installed = found, true
			} else if st, err := os.Stat(ov.ExecutablePath); err == nil && !st.IsDir() {
				resolved, installed = ov.ExecutablePath, true
			}
		}
		tier := acphostv1.AgentGovernanceTier(ov.GovernanceTier)
		if tier == acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_UNSPECIFIED {
			tier = acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_L2_HYBRID
		}
		out = append(out, &acphostv1.AgentRuntimeDescriptor{
			Id:                      id,
			Name:                    adapterkit.FirstNonEmpty(ov.DisplayName, id),
			Kind:                    acphostv1.AgentRuntimeKind_AGENT_RUNTIME_KIND_ACP,
			Installed:               installed,
			GovernanceTier:          tier,
			ResolvedPath:            resolved,
			SupportsMcpOverAcp:      ov.SupportsMcpOverACP,
			SupportsGatewayOverride: ov.SupportsGatewayOverride,
			Os:                      osArch,
			HasUserOverride:         true,
			IsCustomClient:          true,
		})
	}
	return out
}
