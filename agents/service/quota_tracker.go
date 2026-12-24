package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

const runtimeQuotaCacheTTL = 60 * time.Second

type cachedQuotaEntry struct {
	resp      *acphostv1.QueryRuntimeQuotaResponse
	fetchedAt time.Time
}

func (h *Handler) quotaCacheKey(rtID, alias, proxyID string) string {
	return strings.Join([]string{strings.TrimSpace(rtID), strings.TrimSpace(alias), strings.TrimSpace(proxyID)}, "|")
}

func (s *managedACPSession) recordLiveQuotaUpdate(subType string, windows []acp.QuotaWindow) {
	if len(windows) == 0 || s.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		return
	}
	key := s.host.quotaCacheKey(s.runtimeID, s.launchAlias, s.launchSettings.proxyID)
	nowMs := time.Now().UnixMilli()

	s.host.quotaMu.Lock()
	defer s.host.quotaMu.Unlock()
	if s.host.quotaCache == nil {
		s.host.quotaCache = make(map[string]cachedQuotaEntry)
	}
	prev := s.host.quotaCache[key]
	var merged []*acphostv1.RuntimeQuotaWindow
	if prev.resp != nil {
		for _, pw := range prev.resp.GetWindows() {
			merged = append(merged, pw.CloneVT())
		}
	}
	for _, nw := range windows {
		pw := &acphostv1.RuntimeQuotaWindow{
			Key:                nw.Key,
			Label:              nw.Label,
			UsedPercent:        nw.UsedPercent,
			ResetsAtUnixMs:     nw.ResetsAtUnixMs,
			WindowDurationMins: nw.WindowDurationMins,
			Status:             nw.Status,
		}
		replaced := false
		for idx, ex := range merged {
			if ex.GetKey() == pw.GetKey() {
				merged[idx] = pw
				replaced = true
				break
			}
		}
		if !replaced {
			merged = append(merged, pw)
		}
	}
	effSub := strings.TrimSpace(subType)
	if effSub == "" && prev.resp != nil {
		effSub = prev.resp.GetSubscriptionType()
	}
	s.host.quotaCache[key] = cachedQuotaEntry{
		resp: &acphostv1.QueryRuntimeQuotaResponse{
			RuntimeId:        s.runtimeID,
			SubscriptionType: effSub,
			Windows:          merged,
			FetchedAtUnixMs:  nowMs,
		},
		fetchedAt: time.Now(),
	}
}

// QueryRuntimeQuota fetches official subscription quota strictly THROUGH the configured agent binary itself
// (honoring custom `LaunchAlias` such as `reclaude`, `ExecutablePath`, and `ProxyID` network proxy),
// NEVER making direct HTTP requests from Vantaloom to vendor APIs or reading raw OAuth credentials.
func (h *Handler) QueryRuntimeQuota(
	ctx context.Context,
	req *connect.Request[acphostv1.QueryRuntimeQuotaRequest],
) (*connect.Response[acphostv1.QueryRuntimeQuotaResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	launchCfgJSON := strings.TrimSpace(req.Msg.GetLaunchConfigJson())

	if convID != "" && launchCfgJSON == "" && h.convClient != nil {
		gCtx, gCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		convRes, gErr := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			ConversationId: convID,
		}))
		gCancel()
		if gErr == nil && convRes.Msg.GetConversation() != nil {
			launchCfgJSON = strings.TrimSpace(convRes.Msg.GetConversation().GetLaunchConfigJson())
			if rtID == "" {
				rtID = strings.TrimSpace(convRes.Msg.GetConversation().GetRuntime())
			}
		}
	}
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}

	ovState, _ := h.overridesStore.Get()
	synthTurnReq := &acphostv1.StartTurnRequest{
		ConversationId:   adapterkit.FirstNonEmpty(convID, "_quota_"+sanitizePathToken(rtID)),
		RuntimeId:        rtID,
		TrackMode:        acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		LaunchConfigJson: launchCfgJSON,
	}
	ovEff, _, baseRtID := resolveEffectiveOverrideForTurn(synthTurnReq, ovState)
	cacheKey := h.quotaCacheKey(rtID, ovEff.LaunchAlias, ovEff.ProxyID)

	if !req.Msg.GetForceRefresh() {
		h.quotaMu.Lock()
		cached, ok := h.quotaCache[cacheKey]
		h.quotaMu.Unlock()
		if ok && cached.resp != nil && time.Since(cached.fetchedAt) < runtimeQuotaCacheTTL {
			return connect.NewResponse(cached.resp.CloneVT()), nil
		}
	}

	// An agent without an official subscription (the Vantaloom agent) has no vendor quota.
	desc := h.runtimeDescriptorOf(ctx, baseRtID)
	if desc != nil && !desc.GetSupportsOfficialSubscription() {
		return connect.NewResponse(&acphostv1.QueryRuntimeQuotaResponse{
			RuntimeId:       rtID,
			FetchedAtUnixMs: time.Now().UnixMilli(),
		}), nil
	}

	var resp *acphostv1.QueryRuntimeQuotaResponse
	var qErr error
	if cli := h.activeAdapterClients()[baseRtID]; desc.GetQuotaFromAdapter() && cli != nil {
		resp, qErr = h.queryQuotaViaAdapter(ctx, cli, rtID, synthTurnReq)
	} else {
		resp, qErr = h.queryACPBridgeQuotaViaAgent(ctx, rtID, convID, ovEff.LaunchAlias, ovEff.ProxyID, synthTurnReq)
	}
	if qErr != nil {
		return connect.NewResponse(&acphostv1.QueryRuntimeQuotaResponse{
			RuntimeId:       rtID,
			FetchedAtUnixMs: time.Now().UnixMilli(),
			ErrorMessage:    qErr.Error(),
		}), nil
	}

	h.quotaMu.Lock()
	if h.quotaCache == nil {
		h.quotaCache = make(map[string]cachedQuotaEntry)
	}
	h.quotaCache[cacheKey] = cachedQuotaEntry{
		resp:      resp.CloneVT(),
		fetchedAt: time.Now(),
	}
	h.quotaMu.Unlock()
	return connect.NewResponse(resp), nil
}

func (h *Handler) queryACPBridgeQuotaViaAgent(
	ctx context.Context,
	rtID string,
	convID string,
	wantAlias string,
	wantProxyID string,
	synthTurnReq *acphostv1.StartTurnRequest,
) (*acphostv1.QueryRuntimeQuotaResponse, error) {
	// 1. Prefer an already-running `OFFICIAL_SUBSCRIPTION` session matching `(runtimeID, launchAlias, proxyID)` -> zero extra process spawn!
	var liveSess *managedACPSession
	h.sessMu.Lock()
	if convID != "" {
		if s := h.sessions[convID]; s != nil && !s.isClosed() && s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
			liveSess = s
		}
	}
	if liveSess == nil {
		for _, s := range h.sessions {
			if s != nil && !s.isClosed() &&
				s.runtimeID == rtID &&
				s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION &&
				s.launchAlias == strings.TrimSpace(wantAlias) &&
				s.launchSettings.proxyID == strings.TrimSpace(wantProxyID) {
				liveSess = s
				break
			}
		}
	}
	h.sessMu.Unlock()

	qCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()

	callQuotaOnSession := func(s *managedACPSession) (*acphostv1.QueryRuntimeQuotaResponse, error) {
		var qRes acp.SessionQuotaResult
		if err := s.peer.Call(qCtx, acp.MethodSessionQuota, acp.SessionQuotaParams{
			SessionID: s.acpSessionID,
		}, &qRes); err != nil {
			return nil, err
		}
		out := &acphostv1.QueryRuntimeQuotaResponse{
			RuntimeId:        rtID,
			SubscriptionType: qRes.SubscriptionType,
			FetchedAtUnixMs:  max(qRes.FetchedAtUnixMs, time.Now().UnixMilli()),
		}
		for _, w := range qRes.Windows {
			out.Windows = append(out.Windows, &acphostv1.RuntimeQuotaWindow{
				Key:                w.Key,
				Label:              w.Label,
				UsedPercent:        w.UsedPercent,
				ResetsAtUnixMs:     w.ResetsAtUnixMs,
				WindowDurationMins: w.WindowDurationMins,
				Status:             w.Status,
			})
		}
		return out, nil
	}

	if liveSess != nil {
		if res, err := callQuotaOnSession(liveSess); err == nil {
			return res, nil
		}
	}

	// 2. Cold query: briefly launch the configured agent binary (with exact `LaunchAlias` & `ProxyID`) and invoke `session/quota`.
	probeConvID := fmt.Sprintf("_quota_probe_%s_%d", sanitizePathToken(rtID), time.Now().UnixNano())
	probeReq := synthTurnReq.CloneVT()
	probeReq.ConversationId = probeConvID
	sess, err := h.spawnManagedSession(qCtx, probeReq, "", "", false)
	if err != nil {
		return nil, err
	}
	defer func() {
		sess.closeNow()
		// The agent just exited: Windows keeps its files locked for a moment, so retry (L53: leftovers piled up).
		if err := removeRuntimeDir(filepath.Join(h.dataDir, "acp-runtimes", sanitizePathToken(probeConvID))); err != nil {
			log.Printf("acp-host: quota probe: %v", err)
		}
	}()
	return callQuotaOnSession(sess)
}

// queryQuotaViaAdapter: an adapter that reads the official quota itself (its descriptor says quota_from_adapter,
// B1: Antigravity runs `agy usage --json`) gets this agent's official-track launch plan and asks its agent with it.
func (h *Handler) queryQuotaViaAdapter(
	ctx context.Context,
	cli acp_hostv1connect.AcpAdapterServiceClient,
	rtID string,
	synthTurnReq *acphostv1.StartTurnRequest,
) (*acphostv1.QueryRuntimeQuotaResponse, error) {
	qCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	rtDir := filepath.Join(h.dataDir, "acp-runtimes", fmt.Sprintf("_quota_%s_%d", sanitizePathToken(rtID), time.Now().UnixNano()))
	defer func() {
		if err := removeRuntimeDir(rtDir); err != nil {
			log.Printf("acp-host: quota query: %v", err)
		}
	}()
	ovState, _ := h.overridesStore.Get()
	plan, _, _, _, err := h.prepareLaunchPlan(qCtx, rtDir, "", synthTurnReq, ovState, acp.McpServerSpec{}, false, conversationLaunch{}, nil)
	if err != nil {
		return nil, err
	}
	res, err := cli.QueryOfficialQuota(qCtx, connect.NewRequest(&acphostv1.AcpAdapterServiceQueryOfficialQuotaRequest{
		RuntimeId: rtID,
		Plan:      plan,
	}))
	if err != nil {
		if qCtx.Err() != nil {
			return nil, errors.New("额度查询超时，请检查该智能体的网络代理配置")
		}
		return nil, errors.New(connect.CodeOf(err).String() + ": " + connectErrorMessage(err))
	}
	return &acphostv1.QueryRuntimeQuotaResponse{
		RuntimeId:        rtID,
		SubscriptionType: res.Msg.GetSubscriptionType(),
		Windows:          res.Msg.GetWindows(),
		FetchedAtUnixMs:  time.Now().UnixMilli(),
	}, nil
}

// connectErrorMessage is a Connect error's own message (without the code prefix).
func connectErrorMessage(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Message()
	}
	return err.Error()
}
