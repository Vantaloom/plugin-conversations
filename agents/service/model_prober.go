package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/llmwire"
)

type persistedModelEntry struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	IsDefault   bool   `json:"isDefault,omitempty"`
	// L87: the model's thinking-effort levels as its agent reported them (model_efforts.go).
	Efforts         []string `json:"efforts,omitempty"`
	DefaultEffort   string   `json:"defaultEffort,omitempty"`
	EffortsReported bool     `json:"effortsReported,omitempty"`
}

type persistedDiscoveredModelsState struct {
	ModelsByRuntime map[string][]persistedModelEntry `json:"modelsByRuntime"`
}

func (h *Handler) recordDiscoveredModels(runtimeID string, models []acp.DiscoveredModel) {
	rtID := strings.TrimSpace(runtimeID)
	if rtID == "" || len(models) == 0 || h.modelsStore == nil {
		return
	}
	entries := make([]persistedModelEntry, 0, len(models))
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" || id == "<synthetic>" || strings.Contains(id, "::") {
			continue
		}
		entries = append(entries, persistedModelEntry{
			ID:              id,
			Label:           adapterkit.FirstNonEmpty(m.Label, id),
			Description:     strings.TrimSpace(m.Description),
			IsDefault:       m.IsDefault,
			Efforts:         slices.Clone(m.Efforts),
			DefaultEffort:   strings.TrimSpace(m.DefaultEffort),
			EffortsReported: m.EffortsReported,
		})
	}
	if len(entries) == 0 {
		return
	}
	changed := false
	_, _, _ = h.modelsStore.Update(0, func(cur persistedDiscoveredModelsState) (persistedDiscoveredModelsState, error) {
		merged := mergeModelEfforts(cur.ModelsByRuntime[rtID], entries)
		if slices.EqualFunc(cur.ModelsByRuntime[rtID], merged, sameModelEntry) {
			return cur, nil
		}
		changed = true
		next := make(map[string][]persistedModelEntry, len(cur.ModelsByRuntime)+1)
		maps.Copy(next, cur.ModelsByRuntime)
		next[rtID] = merged
		return persistedDiscoveredModelsState{ModelsByRuntime: next}, nil
	})
	if changed {
		h.invalidateRuntimeCache()
	}
}

func (h *Handler) recordProtoOfficialModels(runtimeID string, models []*acphostv1.OfficialModelOption) {
	var conv []acp.DiscoveredModel
	for _, m := range models {
		if m != nil && strings.TrimSpace(m.GetId()) != "" {
			conv = append(conv, acp.DiscoveredModel{
				ID:              m.GetId(),
				Label:           m.GetLabel(),
				Description:     m.GetDescription(),
				IsDefault:       m.GetIsDefault(),
				Efforts:         m.GetSupportedEfforts(),
				DefaultEffort:   m.GetDefaultEffort(),
				EffortsReported: m.GetEffortsReported(),
			})
		}
	}
	h.recordDiscoveredModels(runtimeID, conv)
}

func (h *Handler) getCachedOfficialModels(runtimeID string) []*acphostv1.OfficialModelOption {
	if h.modelsStore == nil {
		return nil
	}
	st, _ := h.modelsStore.Get()
	return persistedModelsToProto(st.ModelsByRuntime[strings.TrimSpace(runtimeID)])
}

// ProbeRuntimeModels asks the external ACP agent binary ITSELF to pull and report its available subscription
// models (`initialize` -> `session/new` -> `session/close`), or probes `/models` on `DIRECT_ENDPOINT`. L87: each model's
// thinking levels too — an agent that gives them for its current model only is switched through its models in the
// probe session (model_efforts.go probeEffortsBySwitching), config calls only.
func (h *Handler) ProbeRuntimeModels(
	ctx context.Context,
	req *connect.Request[acphostv1.ProbeRuntimeModelsRequest],
) (*connect.Response[acphostv1.ProbeRuntimeModelsResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	if req.Msg.GetTrackMode() == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		directModels, warn, err := h.probeDirectEndpointModels(ctx, rtID)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		return connect.NewResponse(&acphostv1.ProbeRuntimeModelsResponse{
			RuntimeId:      rtID,
			OfficialModels: directModels,
			Models:         directModels,
			WarningMessage: warn,
		}), nil
	}

	probeConvID := fmt.Sprintf("%s%s_%d", probeConvPrefix, sanitizePathToken(rtID), time.Now().UnixNano())
	var roots []string
	if cwd := strings.TrimSpace(req.Msg.GetWorkspaceCwd()); cwd != "" {
		roots = cleanRoots([]string{cwd})
	}
	probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	sess, err := h.spawnManagedSession(probeCtx, &acphostv1.StartTurnRequest{
		ConversationId: probeConvID,
		RuntimeId:      rtID,
		WorkspaceRoots: roots,
		TrackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
	}, FallbackStaticHarnessContract, "", false)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	// Give the agent a brief moment in case it pushes `config_option_update` asynchronously right after `session/new`.
	if opts, _ := sess.latestConfigOptions(); acp.ModelConfigOption(opts) == nil {
		time.Sleep(180 * time.Millisecond)
	}
	probed, failed := probeEffortsBySwitching(probeCtx, sess)
	sess.closeNow()
	if err := removeRuntimeDir(filepath.Join(h.dataDir, "acp-runtimes", sanitizePathToken(probeConvID))); err != nil {
		log.Printf("acp-host: model probe: %v", err)
	}
	if len(probed) > 0 {
		h.recordDiscoveredModels(rtID, probed)
	}

	discovered := h.getCachedOfficialModels(rtID)
	return connect.NewResponse(&acphostv1.ProbeRuntimeModelsResponse{
		RuntimeId:      rtID,
		OfficialModels: discovered,
		Models:         discovered,
		WarningMessage: probeEffortsWarning(failed),
	}), nil
}

func (h *Handler) probeDirectEndpointModels(ctx context.Context, rtID string) ([]*acphostv1.OfficialModelOption, string, error) {
	ovState, _ := h.overridesStore.Get()
	ov, ok := ovState.Overrides[rtID]
	if !ok || strings.TrimSpace(ov.DirectBaseURL) == "" {
		return nil, "", errors.New("请先填写专属直连 Base URL")
	}
	modelsURL, _ := llmwire.NormalizeEndpointURL(ov.DirectBaseURL, "models")
	if modelsURL == "" {
		return nil, "", errors.New("专属直连 Base URL 格式无效")
	}
	proxyID := strings.TrimSpace(ov.ProxyID)
	proxyURL, err := h.resolveOutboundProxyURL(ctx, proxyID)
	if err != nil {
		return nil, "", err
	}
	apiKey, err := h.decryptSecret(ov.DirectAPIKeyCipher)
	if err != nil {
		return nil, "", err
	}

	httpCli := llmwire.UpstreamHTTPClientForProxy(proxyURL)
	pCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("x-api-key", apiKey)
	}
	for k, v := range ov.DirectHeaders {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(strings.TrimSpace(k), v)
		}
	}

	resp, err := httpCli.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("连接专属直连端点失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := llmwire.ReadHTTPBodyBounded(resp, 4<<20)
	if err != nil {
		return nil, "", fmt.Errorf("读取专属直连 /models 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("上游 /models 返回 HTTP %d: %s", resp.StatusCode, truncateInline(strings.TrimSpace(string(body)), 400))
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
			OwnedBy     string `json:"owned_by"`
		} `json:"data"`
		Models []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "", fmt.Errorf("解析专属直连 /models JSON 失败: %w", err)
	}

	merged := make([]persistedModelEntry, 0, len(ov.DirectModels)+len(payload.Data)+len(payload.Models))
	seen := make(map[string]struct{})
	for _, m := range payload.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		merged = append(merged, persistedModelEntry{
			ID:          id,
			Label:       adapterkit.FirstNonEmpty(m.DisplayName, m.Name, id),
			Description: strings.TrimSpace(m.OwnedBy),
		})
	}
	for _, m := range payload.Models {
		id := strings.TrimPrefix(strings.TrimSpace(adapterkit.FirstNonEmpty(m.ID, m.Name)), "models/")
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		merged = append(merged, persistedModelEntry{
			ID:    id,
			Label: adapterkit.FirstNonEmpty(m.DisplayName, id),
		})
	}
	for _, existing := range ov.DirectModels {
		if _, dup := seen[existing.ID]; !dup && strings.TrimSpace(existing.ID) != "" {
			seen[existing.ID] = struct{}{}
			merged = append(merged, existing)
		}
	}
	if len(merged) > 0 {
		_, _, _ = h.overridesStore.Update(0, func(cur persistedOverridesState) (persistedOverridesState, error) {
			curOv := cur.Overrides[rtID]
			curOv.RuntimeID = rtID
			curOv.DirectModels = merged
			next := make(map[string]persistedRuntimeOverride, len(cur.Overrides)+1)
			maps.Copy(next, cur.Overrides)
			next[rtID] = curOv
			return persistedOverridesState{Overrides: next}, nil
		})
		h.invalidateRuntimeCache()
	}
	warn := ""
	if len(merged) == 0 {
		warn = "上游未返回模型列表，请手动输入模型 ID 添加。"
	}
	return persistedModelsToProto(merged), warn, nil
}

func persistedModelsToProto(entries []persistedModelEntry) []*acphostv1.OfficialModelOption {
	if len(entries) == 0 {
		return nil
	}
	out := make([]*acphostv1.OfficialModelOption, 0, len(entries))
	for _, e := range entries {
		if strings.TrimSpace(e.ID) == "" {
			continue
		}
		out = append(out, &acphostv1.OfficialModelOption{
			Id:               e.ID,
			Label:            adapterkit.FirstNonEmpty(e.Label, e.ID),
			Description:      e.Description,
			IsDefault:        e.IsDefault,
			SupportedEfforts: slices.Clone(e.Efforts),
			DefaultEffort:    e.DefaultEffort,
			EffortsReported:  e.EffortsReported,
		})
	}
	return out
}

func protoModelsToPersisted(entries []*acphostv1.OfficialModelOption) []persistedModelEntry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]persistedModelEntry, 0, len(entries))
	seen := make(map[string]struct{})
	for _, e := range entries {
		if e == nil || strings.TrimSpace(e.GetId()) == "" {
			continue
		}
		id := strings.TrimSpace(e.GetId())
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, persistedModelEntry{
			ID:              id,
			Label:           adapterkit.FirstNonEmpty(e.GetLabel(), id),
			Description:     strings.TrimSpace(e.GetDescription()),
			IsDefault:       e.GetIsDefault(),
			Efforts:         slices.Clone(e.GetSupportedEfforts()),
			DefaultEffort:   strings.TrimSpace(e.GetDefaultEffort()),
			EffortsReported: e.GetEffortsReported(),
		})
	}
	return out
}
