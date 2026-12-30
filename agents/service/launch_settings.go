package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/node"
)

type convRemoteScope struct {
	loaded             bool
	explicitMachines   []string
	accessibleMachines []string
	remoteMounts       []*commonv1.MachinePath
}

func normalizeExplicitMachineIDs(explicit []string, selfNodeID string) []string {
	var out []string
	for _, raw := range explicit {
		n := node.NormalizeID(raw)
		if n != "" && !node.IsLocal(n, selfNodeID) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func mergeRemoteMachineIDs(explicit []string, implied []string, selfNodeID string) []string {
	seen := make(map[string]bool, len(explicit)+len(implied))
	var out []string
	add := func(raw string) {
		n := node.NormalizeID(raw)
		if node.IsLocal(n, selfNodeID) || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	for _, id := range explicit {
		add(id)
	}
	for _, id := range implied {
		add(id)
	}
	return out
}

func cloneMachinePathSlice(in []*commonv1.MachinePath) []*commonv1.MachinePath {
	if len(in) == 0 {
		return nil
	}
	out := make([]*commonv1.MachinePath, 0, len(in))
	for _, m := range in {
		if m != nil {
			out = append(out, m.CloneVT())
		}
	}
	return out
}

func (h *Handler) setConvRemoteScope(convID string, machines []string, mounts []*commonv1.MachinePath) {
	var inferredExplicit []string
	for _, m := range machines {
		hasROOnly := false
		hasAnyMount := false
		for _, rm := range mounts {
			if rm != nil && node.NormalizeID(rm.GetNodeId()) == node.NormalizeID(m) && strings.TrimSpace(rm.GetPath()) != "" {
				hasAnyMount = true
				if rm.GetReadOnly() {
					hasROOnly = true
				} else {
					hasROOnly = false
					break
				}
			}
		}
		if !hasAnyMount || !hasROOnly {
			inferredExplicit = append(inferredExplicit, m)
		}
	}
	h.setConvRemoteScopeWithExplicit(convID, inferredExplicit, machines, mounts)
}

func (h *Handler) setConvRemoteScopeWithExplicit(convID string, explicit, machines []string, mounts []*commonv1.MachinePath) {
	if strings.TrimSpace(convID) == "" {
		return
	}
	selfID := h.env.EffectiveNodeID()
	h.sessMu.Lock()
	if h.convRemote == nil {
		h.convRemote = make(map[string]convRemoteScope)
	}
	h.convRemote[convID] = convRemoteScope{
		loaded:             true,
		explicitMachines:   normalizeExplicitMachineIDs(explicit, selfID),
		accessibleMachines: slices.Clone(machines),
		remoteMounts:       cloneMachinePathSlice(mounts),
	}
	h.sessMu.Unlock()
}

func (h *Handler) convRemoteScopeOf(convID string) ([]string, []*commonv1.MachinePath) {
	h.sessMu.Lock()
	sc := h.convRemote[convID]
	h.sessMu.Unlock()
	return slices.Clone(sc.accessibleMachines), cloneMachinePathSlice(sc.remoteMounts)
}

func (s *managedACPSession) updateRemoteScope(machines []string, mounts []*commonv1.MachinePath) {
	s.updateRemoteScopeInternal(nil, false, machines, mounts)
}

func (s *managedACPSession) updateRemoteScopeWithExplicit(explicit, machines []string, mounts []*commonv1.MachinePath) {
	s.updateRemoteScopeInternal(explicit, true, machines, mounts)
}

func (s *managedACPSession) updateRemoteScopeInternal(explicit []string, hasExplicit bool, machines []string, mounts []*commonv1.MachinePath) {
	s.mu.Lock()
	s.accessibleMachines = slices.Clone(machines)
	s.remoteMounts = cloneMachinePathSlice(mounts)
	serverID := s.mcpServerID
	scope := s.mountScope
	scope.hasRemoteMachines = len(machines) > 0
	s.mountScope = scope
	convID := s.conversationID
	s.mu.Unlock()
	if s.host != nil {
		if convID != "" {
			if hasExplicit {
				s.host.setConvRemoteScopeWithExplicit(convID, explicit, machines, mounts)
			} else {
				s.host.setConvRemoteScope(convID, machines, mounts)
			}
		}
		if serverID != "" {
			s.host.setMountScope(serverID, scope)
		}
	}
}

func (s *managedACPSession) remoteScope() ([]string, []*commonv1.MachinePath) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accessibleMachines), cloneMachinePathSlice(s.remoteMounts)
}

type directConnectionFingerprint [sha256.Size]byte

// The relay is process-local. Compare its complete input at turn boundaries,
// without retaining a plaintext key or authentication headers in the session.
func directConnectionID(ov persistedRuntimeOverride) directConnectionFingerprint {
	// encoding/json sorts string map keys. Empty and nil headers are equivalent.
	raw, _ := json.Marshal(struct {
		URL     string
		Cipher  string
		Headers map[string]string `json:",omitempty"`
	}{strings.TrimSpace(ov.DirectBaseURL), ov.DirectAPIKeyCipher, ov.DirectHeaders})
	return sha256.Sum256(raw)
}

type sessionLaunchSettings struct {
	directConnection       directConnectionFingerprint
	directOptions          string
	proxyID                string
	stripNativeTools       bool
	preserveOfficialPrompt bool
	executablePath         string
	subagentModels         string
	conversationModels     string
	startModel             string
	officialSkills         string
	contextSyncDisabled    bool
}

// Freeze identity and launch policy. Ignore legacy directBaseUrl: the endpoint,
// key and headers must always come from the same revision of this exact profile.
type ConversationLaunchSnapshot struct {
	Version                      int             `json:"version"`
	CapturedAtUnixMs             int64           `json:"capturedAtUnixMs,omitempty"`
	SourceKind                   string          `json:"sourceKind,omitempty"`
	RuntimeID                    string          `json:"runtimeId,omitempty"`
	BaseRuntimeID                string          `json:"baseRuntimeId,omitempty"`
	AdapterPluginID              string          `json:"adapterPluginId,omitempty"`
	SourceDisplayName            string          `json:"sourceDisplayName,omitempty"`
	TrackMode                    string          `json:"trackMode,omitempty"`
	ExecutablePath               string          `json:"executablePath,omitempty"`
	ResolvedBinaryPath           string          `json:"resolvedBinaryPath,omitempty"`
	LaunchAlias                  string          `json:"launchAlias,omitempty"`
	ProxyID                      string          `json:"proxyId,omitempty"`
	PreserveNativeToolsInGateway *bool           `json:"preserveNativeToolsInGateway,omitempty"`
	DirectOptions                json.RawMessage `json:"directOptions,omitempty"`
}

// Only the originating agent may use these public options. Older snapshots
// omit them and keep reading the adapter's profile until explicitly synced.
func frozenDirectOptions(runtimeID, launchConfigJSON string) string {
	snap, ok := parseConversationLaunchSnapshot(launchConfigJSON)
	if !ok || snap.RuntimeID != runtimeID || snap.TrackMode != "direct" {
		return ""
	}
	return string(snap.DirectOptions)
}

func parseConversationLaunchSnapshot(raw string) (ConversationLaunchSnapshot, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return ConversationLaunchSnapshot{}, false
	}
	var snap ConversationLaunchSnapshot
	if err := json.Unmarshal([]byte(trimmed), &snap); err != nil {
		return ConversationLaunchSnapshot{}, false
	}
	if snap.Version <= 0 &&
		strings.TrimSpace(snap.RuntimeID) == "" &&
		strings.TrimSpace(snap.TrackMode) == "" &&
		strings.TrimSpace(snap.LaunchAlias) == "" {
		return ConversationLaunchSnapshot{}, false
	}
	return snap, true
}

func resolveEffectiveOverrideForTurn(
	req *acphostv1.StartTurnRequest,
	ovState persistedOverridesState,
) (persistedRuntimeOverride, bool, string) {
	rtID := strings.TrimSpace(req.GetRuntimeId())
	ovPersisted, hasOv := ovState.Overrides[rtID]
	baseRtID := rtID
	if hasOv && strings.TrimSpace(ovPersisted.BaseRuntimeID) != "" {
		baseRtID = strings.TrimSpace(ovPersisted.BaseRuntimeID)
	}
	if baseRtID != rtID && strings.TrimSpace(ovPersisted.ExecutablePath) == "" {
		if baseOv, hasBase := ovState.Overrides[baseRtID]; hasBase && strings.TrimSpace(baseOv.ExecutablePath) != "" {
			ovPersisted.ExecutablePath = strings.TrimSpace(baseOv.ExecutablePath)
		}
	}
	if snap, ok := parseConversationLaunchSnapshot(req.GetLaunchConfigJson()); ok {
		hasOv = true
		ovPersisted.RuntimeID = rtID
		if strings.TrimSpace(snap.BaseRuntimeID) != "" {
			baseRtID = strings.TrimSpace(snap.BaseRuntimeID)
			ovPersisted.BaseRuntimeID = baseRtID
		}
		if parsedTrack := parseTrackModeString(snap.TrackMode); parsedTrack != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
			ovPersisted.DefaultTrackMode = int32(parsedTrack)
		}
		ovPersisted.LaunchAlias = strings.TrimSpace(snap.LaunchAlias)
		ovPersisted.ExecutablePath = strings.TrimSpace(snap.ExecutablePath)
		ovPersisted.ProxyID = strings.TrimSpace(snap.ProxyID)
		if snap.PreserveNativeToolsInGateway != nil {
			v := *snap.PreserveNativeToolsInGateway
			ovPersisted.PreserveNativeToolsInGateway = &v
		}
	}
	return ovPersisted, hasOv, baseRtID
}

func computeLaunchSettingsSnapshot(req *acphostv1.StartTurnRequest, ovState persistedOverridesState) sessionLaunchSettings {
	return computeLaunchSettingsSnapshotWithTrack(req, ovState, req.GetTrackMode())
}

func (h *Handler) computeLaunchSettingsSnapshot(ctx context.Context, req *acphostv1.StartTurnRequest, ovState persistedOverridesState) sessionLaunchSettings {
	ovPersisted, hasOv, baseRtID := resolveEffectiveOverrideForTurn(req, ovState)
	effTrack := h.resolveEffectiveTrackForTurn(ctx, req.GetTrackMode(), ovPersisted, hasOv, baseRtID)
	return computeLaunchSettingsSnapshotWithTrack(req, ovState, effTrack)
}

func computeLaunchSettingsSnapshotWithTrack(
	req *acphostv1.StartTurnRequest,
	ovState persistedOverridesState,
	resolvedTrack acphostv1.AgentTrackMode,
) sessionLaunchSettings {
	if custom := req.GetCustomCommand(); custom != nil && strings.TrimSpace(custom.GetPath()) != "" {
		isOfficial := resolvedTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
		return sessionLaunchSettings{
			stripNativeTools:       !isOfficial && req.GetStripNativeTools(),
			preserveOfficialPrompt: isOfficial,
			executablePath:         strings.TrimSpace(custom.GetPath()),
		}
	}

	ovPersisted, hasOv, baseRtID := resolveEffectiveOverrideForTurn(req, ovState)

	reqTrack := resolvedTrack
	if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED && hasOv {
		reqTrack = acphostv1.AgentTrackMode(ovPersisted.DefaultTrackMode)
	}

	var defaultStrip, preserveNative *bool
	if hasOv {
		defaultStrip, preserveNative = ovPersisted.DefaultStripNativeTools, ovPersisted.PreserveNativeToolsInGateway
	}
	strip := resolveStripNativeTools(req.GetStripNativeTools(), defaultStrip, preserveNative, reqTrack)
	preservePrompt := preserveNative != nil && *preserveNative
	if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION ||
		reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		preservePrompt = true
	}

	var directConnection directConnectionFingerprint
	var directOptions string
	if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		directConnection = directConnectionID(ovPersisted)
		directOptions = frozenDirectOptions(req.GetRuntimeId(), req.GetLaunchConfigJson())
	}
	return sessionLaunchSettings{
		directConnection:       directConnection,
		directOptions:          directOptions,
		proxyID:                strings.TrimSpace(ovPersisted.ProxyID),
		stripNativeTools:       strip,
		preserveOfficialPrompt: preservePrompt,
		executablePath:         strings.TrimSpace(ovPersisted.ExecutablePath),
		contextSyncDisabled:    ovState.Overrides[baseRtID].DisableContextSync,
	}
}

func resolveStripNativeTools(requested bool, defaultStrip, preserveNative *bool, track acphostv1.AgentTrackMode) bool {
	strip := requested
	if !strip && defaultStrip != nil {
		strip = *defaultStrip
	}
	if preserveNative != nil {
		strip = !*preserveNative
	}
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION ||
		track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		strip = false
	}
	return strip
}

func trackModeLabel(m acphostv1.AgentTrackMode) string {
	switch m {
	case acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION:
		return "official_subscription"
	case acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT:
		return "direct_endpoint"
	case acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY:
		return "custom_gateway"
	default:
		return ""
	}
}

func parseTrackModeString(s string) acphostv1.AgentTrackMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "official_subscription", "official":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	case "direct_endpoint", "direct":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT
	case "custom_gateway", "custom":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	default:
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED
	}
}

// sanitizeLaunchForRemote strips machine-local binary paths, proxy bindings, and non-portable derived runtime IDs
// when spawning or forking a session onto a remote machine (`H-02`).
func (h *Handler) sanitizeLaunchForRemote(ctx context.Context, targetNode, runtimeID, launchConfigJSON string) (cleanRuntime string, cleanJSON string) {
	cleanRuntime = strings.TrimSpace(runtimeID)
	snap, hasSnap := parseConversationLaunchSnapshot(launchConfigJSON)
	baseRtID := ""
	if hasSnap && strings.TrimSpace(snap.BaseRuntimeID) != "" {
		baseRtID = strings.TrimSpace(snap.BaseRuntimeID)
	}
	if baseRtID == "" && cleanRuntime != "" {
		baseRtID = strings.TrimSpace(h.resolveBaseRuntimeID(cleanRuntime))
	}

	if baseRtID != "" && baseRtID != cleanRuntime {
		remoteHasRuntime := false
		if rHost := h.remoteHostFor(targetNode); rHost != nil {
			rCtx, cancel := context.WithTimeout(node.WithTargetNode(ctx, targetNode), 1500*time.Millisecond)
			res, err := rHost.ListAgentRuntimes(rCtx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{}))
			cancel()
			if err == nil {
				for _, rt := range res.Msg.GetRuntimes() {
					if strings.EqualFold(strings.TrimSpace(rt.GetId()), cleanRuntime) {
						remoteHasRuntime = true
						break
					}
				}
			}
		}
		if !remoteHasRuntime {
			cleanRuntime = baseRtID
		}
	}

	if !hasSnap {
		return cleanRuntime, ""
	}
	snap.ExecutablePath = ""
	snap.ResolvedBinaryPath = ""
	snap.ProxyID = ""
	if snap.RuntimeID != cleanRuntime {
		snap.DirectOptions = nil
	}
	if cleanRuntime != "" {
		snap.RuntimeID = cleanRuntime
	}
	if baseRtID != "" {
		snap.BaseRuntimeID = baseRtID
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return cleanRuntime, ""
	}
	return cleanRuntime, string(b)
}

func launchModelKey(modelID string) string {
	return strings.ToLower(strings.TrimSpace(modelID))
}
