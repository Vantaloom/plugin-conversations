package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

type persistedRuntimeOverride struct {
	RuntimeID                         string                `json:"runtimeId"`
	DisplayName                       string                `json:"displayName,omitempty"`
	Disabled                          bool                  `json:"disabled,omitempty"`
	ExecutablePath                    string                `json:"executablePath,omitempty"`
	DefaultArgs                       []string              `json:"defaultArgs,omitempty"`
	ExtraArgs                         []string              `json:"extraArgs,omitempty"`
	ExtraEnv                          map[string]string     `json:"extraEnv,omitempty"`
	GovernanceTier                    int32                 `json:"governanceTier,omitempty"`
	DefaultStripNativeTools           *bool                 `json:"defaultStripNativeTools,omitempty"`
	IsCustomClient                    bool                  `json:"isCustomClient,omitempty"`
	SupportsMcpOverACP                bool                  `json:"supportsMcpOverAcp,omitempty"`
	SupportsGatewayOverride           bool                  `json:"supportsGatewayOverride,omitempty"`
	SortOrder                         *int32                `json:"sortOrder,omitempty"`
	DefaultTrackMode                  int32                 `json:"defaultTrackMode,omitempty"`
	LaunchAlias                       string                `json:"launchAlias,omitempty"`
	AllowUnsafeCustomConnection       bool                  `json:"allowUnsafeCustomConnection,omitempty"`
	ProxyID                           string                `json:"proxyId,omitempty"`
	EnabledOfficialModels             []string              `json:"enabledOfficialModels,omitempty"`
	OfficialModelsFilterInitialized   bool                  `json:"officialModelsFilterInitialized,omitempty"`
	DirectBaseURL                     string                `json:"directBaseUrl,omitempty"`
	DirectAPIKeyCipher                string                `json:"directApiKeyCipher,omitempty"`
	DirectAPIKeyMasked                string                `json:"directApiKeyMasked,omitempty"`
	DirectHeaders                     map[string]string     `json:"directHeaders,omitempty"`
	DirectModels                      []persistedModelEntry `json:"directModels,omitempty"`
	EnabledDirectModels               []string              `json:"enabledDirectModels,omitempty"`
	DirectModelsFilterInitialized     bool                  `json:"directModelsFilterInitialized,omitempty"`
	PreserveNativeToolsInGateway      *bool                 `json:"preserveNativeToolsInGateway,omitempty"`
	BaseRuntimeID                     string                `json:"baseRuntimeId,omitempty"`
	IconKey                           string                `json:"iconKey,omitempty"`
	CustomIconURL                     string                `json:"customIconUrl,omitempty"`
	ComposerVisibleOfficialModels     []string              `json:"composerVisibleOfficialModels,omitempty"`
	ComposerOfficialFilterInitialized bool                  `json:"composerOfficialFilterInitialized,omitempty"`
	ComposerVisibleDirectModels       []string              `json:"composerVisibleDirectModels,omitempty"`
	ComposerDirectFilterInitialized   bool                  `json:"composerDirectFilterInitialized,omitempty"`
	DisableContextSync                bool                  `json:"disableContextSync,omitempty"`
	// L42: download preferences of a base adapter (empty = the adapter's default best plan).
	InstallSource       string `json:"installSource,omitempty"`
	InstallChannel      string `json:"installChannel,omitempty"`
	InstallVersionPin   string `json:"installVersionPin,omitempty"`
	InstallMirrorPrefix string `json:"installMirrorPrefix,omitempty"`
	InstallProxyID      string `json:"installProxyId,omitempty"`
	// L54: where 「导入已有会话」 reads this agent's own sessions ("" = its env / the default).
	SessionStoreDir string `json:"sessionStoreDir,omitempty"`
}

type persistedOverridesState struct {
	Overrides map[string]persistedRuntimeOverride `json:"overrides"`
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func (h *Handler) ListRuntimeOverrides(
	_ context.Context,
	_ *connect.Request[acphostv1.ListRuntimeOverridesRequest],
) (*connect.Response[acphostv1.ListRuntimeOverridesResponse], error) {
	st, rev := h.overridesStore.Get()
	ids := make([]string, 0, len(st.Overrides))
	for id := range st.Overrides {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]*acphostv1.RuntimeOverrideConfig, 0, len(ids))
	for _, id := range ids {
		out = append(out, persistedToProtoOverride(st.Overrides[id]))
	}
	return connect.NewResponse(&acphostv1.ListRuntimeOverridesResponse{
		Resource: &commonv1.ResourceMeta{
			Revision:        rev,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			NodeId:          "local",
		},
		Overrides: out,
	}), nil
}

func (h *Handler) UpsertRuntimeOverride(
	_ context.Context,
	req *connect.Request[acphostv1.UpsertRuntimeOverrideRequest],
) (*connect.Response[acphostv1.UpsertRuntimeOverrideResponse], error) {
	in := req.Msg.GetOverrideConfig()
	rtID := strings.TrimSpace(in.GetRuntimeId())
	if in == nil || rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("override_config.runtime_id is required"))
	}
	expectedRev := uint64(0)
	if req.Msg.GetMeta() != nil {
		expectedRev = req.Msg.GetMeta().GetExpectedRevision()
	}
	persisted := protoToPersistedOverride(in)
	var finalSaved persistedRuntimeOverride
	var shouldEvictSessions bool
	var encryptFailure error
	_, rev, err := h.overridesStore.Update(expectedRev, func(cur persistedOverridesState) (persistedOverridesState, error) {
		prev := cur.Overrides[rtID]
		if in.GetClearDirectApiKey() {
			persisted.DirectAPIKeyCipher = ""
			persisted.DirectAPIKeyMasked = ""
		} else if rawKey := strings.TrimSpace(in.GetDirectApiKey()); rawKey != "" {
			cipherB64, encErr := h.encryptSecret(rawKey)
			if encErr != nil {
				encryptFailure = encErr
				return cur, encErr
			}
			persisted.DirectAPIKeyCipher = cipherB64
			persisted.DirectAPIKeyMasked = maskSecretKey(rawKey)
		} else {
			persisted.DirectAPIKeyCipher = prev.DirectAPIKeyCipher
			persisted.DirectAPIKeyMasked = prev.DirectAPIKeyMasked
		}
		shouldEvictSessions = prev.Disabled != persisted.Disabled ||
			prev.ExecutablePath != persisted.ExecutablePath ||
			prev.LaunchAlias != persisted.LaunchAlias ||
			prev.DefaultTrackMode != persisted.DefaultTrackMode ||
			prev.ProxyID != persisted.ProxyID ||
			prev.DirectBaseURL != persisted.DirectBaseURL ||
			prev.DirectAPIKeyCipher != persisted.DirectAPIKeyCipher ||
			prev.BaseRuntimeID != persisted.BaseRuntimeID ||
			!boolPtrEqual(prev.DefaultStripNativeTools, persisted.DefaultStripNativeTools) ||
			!boolPtrEqual(prev.PreserveNativeToolsInGateway, persisted.PreserveNativeToolsInGateway) ||
			!slices.Equal(prev.DefaultArgs, persisted.DefaultArgs) ||
			!slices.Equal(prev.ExtraArgs, persisted.ExtraArgs) ||
			!maps.Equal(prev.ExtraEnv, persisted.ExtraEnv) ||
			!maps.Equal(prev.DirectHeaders, persisted.DirectHeaders)
		finalSaved = persisted
		nextMap := make(map[string]persistedRuntimeOverride, len(cur.Overrides)+1)
		maps.Copy(nextMap, cur.Overrides)
		nextMap[rtID] = persisted
		return persistedOverridesState{Overrides: nextMap}, nil
	})
	if encryptFailure != nil {
		return nil, connect.NewError(connect.CodeInternal, encryptFailure)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	if shouldEvictSessions {
		if finalSaved.Disabled {
			// Disabling an adapter evicts both `rtID` and derived profiles that rely on its underlying protocol bridge.
			h.evictSessionsByRuntime([]string{rtID})
		} else {
			// Editing global/profile settings ONLY evicts un-snapshotted sessions of `rtID` itself;
			// derived standalone profiles and conversations with frozen `launchConfigJSON` remain 100% isolated!
			h.evictUnsnapshottedSessionsForExactRuntime(rtID)
		}
	}
	h.invalidateRuntimeCache()
	return connect.NewResponse(&acphostv1.UpsertRuntimeOverrideResponse{
		Resource: &commonv1.ResourceMeta{
			Revision:        rev,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			NodeId:          "local",
		},
		OverrideConfig: persistedToProtoOverride(finalSaved),
	}), nil
}

func (h *Handler) DeleteRuntimeOverride(
	_ context.Context,
	req *connect.Request[acphostv1.DeleteRuntimeOverrideRequest],
) (*connect.Response[acphostv1.DeleteRuntimeOverrideResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	expectedRev := uint64(0)
	if req.Msg.GetMeta() != nil {
		expectedRev = req.Msg.GetMeta().GetExpectedRevision()
	}
	var deleted bool
	_, rev, err := h.overridesStore.Update(expectedRev, func(cur persistedOverridesState) (persistedOverridesState, error) {
		if _, ok := cur.Overrides[rtID]; !ok {
			return cur, nil
		}
		deleted = true
		nextMap := make(map[string]persistedRuntimeOverride, len(cur.Overrides))
		maps.Copy(nextMap, cur.Overrides)
		delete(nextMap, rtID)
		return persistedOverridesState{Overrides: nextMap}, nil
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	if deleted {
		h.evictSessionsByRuntime([]string{rtID})
		h.invalidateRuntimeCache()
		h.forgetAgentCommands(rtID)
	}
	return connect.NewResponse(&acphostv1.DeleteRuntimeOverrideResponse{
		Resource: &commonv1.ResourceMeta{
			Revision:        rev,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			NodeId:          "local",
		},
		Deleted: deleted,
	}), nil
}

func (h *Handler) GetRuntimeDirectApiKey(
	_ context.Context,
	req *connect.Request[acphostv1.GetRuntimeDirectApiKeyRequest],
) (*connect.Response[acphostv1.GetRuntimeDirectApiKeyResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	st, _ := h.overridesStore.Get()
	ov, ok := st.Overrides[rtID]
	if !ok || strings.TrimSpace(ov.DirectAPIKeyCipher) == "" {
		return connect.NewResponse(&acphostv1.GetRuntimeDirectApiKeyResponse{
			RuntimeId:       rtID,
			ApiKeyPlaintext: "",
		}), nil
	}
	plain, err := h.decryptSecret(ov.DirectAPIKeyCipher)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&acphostv1.GetRuntimeDirectApiKeyResponse{
		RuntimeId:       rtID,
		ApiKeyPlaintext: plain,
	}), nil
}

func (h *Handler) resolveBaseRuntimeID(runtimeID string) string {
	rtID := strings.TrimSpace(runtimeID)
	if h.overridesStore != nil {
		if st, _ := h.overridesStore.Get(); st.Overrides != nil {
			if base := strings.TrimSpace(st.Overrides[rtID].BaseRuntimeID); base != "" {
				return base
			}
		}
	}
	return rtID
}

func (h *Handler) evictUnsnapshottedSessionsForExactRuntime(runtimeID string) {
	rtID := strings.TrimSpace(runtimeID)
	if rtID == "" {
		return
	}
	var toClose []*managedACPSession
	h.sessMu.Lock()
	for cid, sess := range h.sessions {
		if sess.runtimeID == rtID && strings.TrimSpace(sess.launchConfigJSON) == "" {
			toClose = append(toClose, sess)
			delete(h.sessions, cid)
		}
	}
	h.sessMu.Unlock()
	for _, sess := range toClose {
		h.closeForRestart(sess, restartForConfig)
	}
}

func applyPersistedOverrideToDescriptor(desc *acphostv1.AgentRuntimeDescriptor, p persistedRuntimeOverride) {
	desc.ProxyId = p.ProxyID
	desc.EnabledOfficialModels = slices.Clone(p.EnabledOfficialModels)
	desc.OfficialModelsFilterInitialized = p.OfficialModelsFilterInitialized
	desc.DirectBaseUrl = p.DirectBaseURL // direct_normalized_url: the adapter's (adapterkit.Spec.DirectURLShape)
	desc.DirectHasApiKey = p.DirectAPIKeyCipher != ""
	desc.DirectApiKeyMasked = p.DirectAPIKeyMasked
	desc.DirectModels = persistedModelsToProto(p.DirectModels)
	desc.EnabledDirectModels = slices.Clone(p.EnabledDirectModels)
	desc.DirectModelsFilterInitialized = p.DirectModelsFilterInitialized
	if p.PreserveNativeToolsInGateway != nil {
		desc.PreserveNativeToolsInGateway = *p.PreserveNativeToolsInGateway
	}
	desc.IconKey = p.IconKey
	desc.CustomIconUrl = p.CustomIconURL
	desc.ComposerVisibleOfficialModels = slices.Clone(p.ComposerVisibleOfficialModels)
	desc.ComposerOfficialFilterInitialized = p.ComposerOfficialFilterInitialized
	desc.ComposerVisibleDirectModels = slices.Clone(p.ComposerVisibleDirectModels)
	desc.ComposerDirectFilterInitialized = p.ComposerDirectFilterInitialized
	desc.ContextSyncDisabled = p.DisableContextSync
}

func persistedToProtoOverride(p persistedRuntimeOverride) *acphostv1.RuntimeOverrideConfig {
	out := &acphostv1.RuntimeOverrideConfig{
		RuntimeId:                         p.RuntimeID,
		DisplayName:                       p.DisplayName,
		Disabled:                          p.Disabled,
		ExecutablePath:                    p.ExecutablePath,
		DefaultArgs:                       slices.Clone(p.DefaultArgs),
		ExtraArgs:                         slices.Clone(p.ExtraArgs),
		ExtraEnv:                          maps.Clone(p.ExtraEnv),
		GovernanceTier:                    acphostv1.AgentGovernanceTier(p.GovernanceTier),
		IsCustomClient:                    p.IsCustomClient,
		SupportsMcpOverAcp:                p.SupportsMcpOverACP,
		SupportsGatewayOverride:           p.SupportsGatewayOverride,
		DefaultTrackMode:                  acphostv1.AgentTrackMode(p.DefaultTrackMode),
		LaunchAlias:                       p.LaunchAlias,
		AllowUnsafeCustomConnection:       p.AllowUnsafeCustomConnection,
		ProxyId:                           p.ProxyID,
		EnabledOfficialModels:             slices.Clone(p.EnabledOfficialModels),
		OfficialModelsFilterInitialized:   p.OfficialModelsFilterInitialized,
		DirectBaseUrl:                     p.DirectBaseURL,
		DirectHeaders:                     maps.Clone(p.DirectHeaders),
		DirectModels:                      persistedModelsToProto(p.DirectModels),
		EnabledDirectModels:               slices.Clone(p.EnabledDirectModels),
		DirectModelsFilterInitialized:     p.DirectModelsFilterInitialized,
		BaseRuntimeId:                     p.BaseRuntimeID,
		IconKey:                           p.IconKey,
		CustomIconUrl:                     p.CustomIconURL,
		ComposerVisibleOfficialModels:     slices.Clone(p.ComposerVisibleOfficialModels),
		ComposerOfficialFilterInitialized: p.ComposerOfficialFilterInitialized,
		ComposerVisibleDirectModels:       slices.Clone(p.ComposerVisibleDirectModels),
		ComposerDirectFilterInitialized:   p.ComposerDirectFilterInitialized,
		DisableContextSync:                p.DisableContextSync,
		InstallSource:                     p.InstallSource,
		InstallChannel:                    p.InstallChannel,
		InstallVersionPin:                 p.InstallVersionPin,
		InstallMirrorPrefix:               p.InstallMirrorPrefix,
		InstallProxyId:                    p.InstallProxyID,
		SessionStoreDir:                   p.SessionStoreDir,
	}
	if p.DefaultStripNativeTools != nil {
		v := *p.DefaultStripNativeTools
		out.DefaultStripNativeTools = &v
	}
	if p.PreserveNativeToolsInGateway != nil {
		v := *p.PreserveNativeToolsInGateway
		out.PreserveNativeToolsInGateway = &v
	}
	if p.SortOrder != nil {
		v := *p.SortOrder
		out.SortOrder = &v
	}
	return out
}

func protoToPersistedOverride(p *acphostv1.RuntimeOverrideConfig) persistedRuntimeOverride {
	out := persistedRuntimeOverride{
		RuntimeID:                         strings.TrimSpace(p.GetRuntimeId()),
		DisplayName:                       strings.TrimSpace(p.GetDisplayName()),
		Disabled:                          p.GetDisabled(),
		ExecutablePath:                    strings.TrimSpace(p.GetExecutablePath()),
		DefaultArgs:                       slices.Clone(p.GetDefaultArgs()),
		ExtraArgs:                         slices.Clone(p.GetExtraArgs()),
		ExtraEnv:                          maps.Clone(p.GetExtraEnv()),
		GovernanceTier:                    int32(p.GetGovernanceTier()),
		IsCustomClient:                    p.GetIsCustomClient(),
		SupportsMcpOverACP:                p.GetSupportsMcpOverAcp(),
		SupportsGatewayOverride:           p.GetSupportsGatewayOverride(),
		DefaultTrackMode:                  int32(p.GetDefaultTrackMode()),
		LaunchAlias:                       strings.TrimSpace(p.GetLaunchAlias()),
		AllowUnsafeCustomConnection:       p.GetAllowUnsafeCustomConnection(),
		ProxyID:                           strings.TrimSpace(p.GetProxyId()),
		EnabledOfficialModels:             slices.Clone(p.GetEnabledOfficialModels()),
		OfficialModelsFilterInitialized:   p.GetOfficialModelsFilterInitialized(),
		DirectBaseURL:                     strings.TrimSpace(p.GetDirectBaseUrl()),
		DirectHeaders:                     maps.Clone(p.GetDirectHeaders()),
		DirectModels:                      protoModelsToPersisted(p.GetDirectModels()),
		EnabledDirectModels:               slices.Clone(p.GetEnabledDirectModels()),
		DirectModelsFilterInitialized:     p.GetDirectModelsFilterInitialized(),
		BaseRuntimeID:                     strings.TrimSpace(p.GetBaseRuntimeId()),
		IconKey:                           strings.TrimSpace(p.GetIconKey()),
		CustomIconURL:                     strings.TrimSpace(p.GetCustomIconUrl()),
		ComposerVisibleOfficialModels:     slices.Clone(p.GetComposerVisibleOfficialModels()),
		ComposerOfficialFilterInitialized: p.GetComposerOfficialFilterInitialized(),
		ComposerVisibleDirectModels:       slices.Clone(p.GetComposerVisibleDirectModels()),
		ComposerDirectFilterInitialized:   p.GetComposerDirectFilterInitialized(),
		DisableContextSync:                p.GetDisableContextSync(),
		InstallSource:                     strings.TrimSpace(p.GetInstallSource()),
		InstallChannel:                    strings.TrimSpace(p.GetInstallChannel()),
		InstallVersionPin:                 strings.TrimSpace(p.GetInstallVersionPin()),
		InstallMirrorPrefix:               strings.TrimSpace(p.GetInstallMirrorPrefix()),
		InstallProxyID:                    strings.TrimSpace(p.GetInstallProxyId()),
		SessionStoreDir:                   strings.TrimSpace(p.GetSessionStoreDir()),
	}
	if p.DefaultStripNativeTools != nil {
		v := p.GetDefaultStripNativeTools()
		out.DefaultStripNativeTools = &v
	}
	if p.PreserveNativeToolsInGateway != nil {
		v := p.GetPreserveNativeToolsInGateway()
		out.PreserveNativeToolsInGateway = &v
	}
	if p.SortOrder != nil {
		v := p.GetSortOrder()
		out.SortOrder = &v
	}
	return out
}
