package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	kernelv1 "vantaloom.dev/proto/gen/vantaloom/kernel/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

const (
	CapabilityPrefix  = "harness.capability."
	InterceptorPrefix = "harness.interceptor."
)

type mountedEntry struct {
	cacheKey string
	disposes []func()
}

// StartReactiveWatcher subscribes to `kernel.plugins` so capability & interceptor plugins mount and dispose
// reactively via push notifications rather than per-turn polling.
func (h *Handler) StartReactiveWatcher(scope *plugin.Scope) {
	if h.kernelClient == nil {
		return
	}
	h.watchingTopic.Store(true)
	scope.Go("harness.watch-plugins", func(ctx context.Context) {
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
					h.reconcileFromSummaries(ctx, summaries)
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

func (h *Handler) ensureSynced(ctx context.Context) {
	// If reactive topic stream is NOT running (e.g. standalone tests) or hasn't received initial snapshot yet, sync once.
	if h.watchingTopic.Load() && h.hasInitialSync.Load() {
		return
	}
	var summaries []*kernelv1.PluginStateSummary
	if h.kernelClient != nil {
		lCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		res, err := h.kernelClient.ListPlugins(lCtx, connect.NewRequest(&kernelv1.ListPluginsRequest{}))
		cancel()
		if err != nil {
			// FAIL-CLOSED: never wipe mounted capabilities or security interceptors on transient ListPlugins error!
			return
		}
		summaries = res.Msg.GetPlugins()
	}
	h.reconcileFromSummaries(ctx, summaries)
}

func (h *Handler) reconcileFromSummaries(ctx context.Context, summaries []*kernelv1.PluginStateSummary) {
	h.mountMu.Lock()
	defer h.mountMu.Unlock()

	h.directMu.RLock()
	directCaps := make(map[string]harnessv1connect.HarnessCapabilityServiceClient, len(h.directCapabilities))
	for k, v := range h.directCapabilities {
		directCaps[k] = v
	}
	directInts := make(map[string]harnessv1connect.HarnessInterceptorServiceClient, len(h.directInterceptors))
	for k, v := range h.directInterceptors {
		directInts[k] = v
	}
	h.directMu.RUnlock()

	activeCaps := make(map[string]struct{})
	activeInts := make(map[string]struct{})

	for capID, cli := range directCaps {
		activeCaps[capID] = struct{}{}
		key := "direct::" + capID
		if existing, ok := h.mountedCapabilities[capID]; !ok || existing.cacheKey != key {
			h.mountCapabilityLocked(ctx, capID, key, cli)
		}
	}
	for intID, cli := range directInts {
		activeInts[intID] = struct{}{}
		key := "direct::" + intID
		if existing, ok := h.mountedInterceptors[intID]; !ok || existing.cacheKey != key {
			h.mountInterceptorLocked(intID, key, cli)
		}
	}

	allMounted := true
	sawDownloadsMgr := false
	for _, p := range summaries {
		if !p.GetEnabled() || p.GetSupersededBy() != "" || p.GetRuntimeState() == kernelv1.PluginRuntimeState_PLUGIN_RUNTIME_STATE_CIRCUIT_OPEN {
			continue
		}
		key := fmt.Sprintf("%s|%s|%d", p.GetPluginId(), p.GetVersion(), p.GetRevision())
		for _, prov := range p.GetProvides() {
			if prov == "downloads.manager" {
				sawDownloadsMgr = true
			}
			if strings.HasPrefix(prov, CapabilityPrefix) {
				if _, overridden := directCaps[prov]; overridden {
					continue
				}
				activeCaps[prov] = struct{}{}
				if existing, ok := h.mountedCapabilities[prov]; !ok || existing.cacheKey != key {
					if !h.mountCapabilityLocked(ctx, prov, key, h.capabilityClient(prov)) {
						allMounted = false
					}
				}
			} else if strings.HasPrefix(prov, InterceptorPrefix) {
				if _, overridden := directInts[prov]; overridden {
					continue
				}
				activeInts[prov] = struct{}{}
				if existing, ok := h.mountedInterceptors[prov]; !ok || existing.cacheKey != key {
					h.mountInterceptorLocked(prov, key, h.interceptorClient(prov))
				}
			}
		}
	}

	for capID, m := range h.mountedCapabilities {
		if _, ok := activeCaps[capID]; !ok {
			for _, d := range m.disposes {
				d()
			}
			delete(h.mountedCapabilities, capID)
		}
	}
	for intID, m := range h.mountedInterceptors {
		if _, ok := activeInts[intID]; !ok {
			for _, d := range m.disposes {
				d()
			}
			delete(h.mountedInterceptors, intID)
		}
	}
	if h.kernelClient != nil {
		h.hasDownloadsManager.Store(sawDownloadsMgr)
	}
	if allMounted && (h.kernelClient == nil || len(summaries) > 0) {
		h.hasInitialSync.Store(true)
	}
}

func (h *Handler) capabilityClient(capName string) harnessv1connect.HarnessCapabilityServiceClient {
	if cached, ok := h.capClients.Load(capName); ok {
		return cached.(harnessv1connect.HarnessCapabilityServiceClient)
	}
	cli := harnessv1connect.NewHarnessCapabilityServiceClient(h.env.CapabilityClient(capName), h.env.KernelURL)
	actual, _ := h.capClients.LoadOrStore(capName, cli)
	return actual.(harnessv1connect.HarnessCapabilityServiceClient)
}

func (h *Handler) interceptorClient(capName string) harnessv1connect.HarnessInterceptorServiceClient {
	if cached, ok := h.intClients.Load(capName); ok {
		return cached.(harnessv1connect.HarnessInterceptorServiceClient)
	}
	cli := harnessv1connect.NewHarnessInterceptorServiceClient(h.env.CapabilityClient(capName), h.env.KernelURL)
	actual, _ := h.intClients.LoadOrStore(capName, cli)
	return actual.(harnessv1connect.HarnessInterceptorServiceClient)
}

func (h *Handler) mountCapabilityLocked(ctx context.Context, capID, cacheKey string, cli harnessv1connect.HarnessCapabilityServiceClient) bool {
	if prev, ok := h.mountedCapabilities[capID]; ok {
		for _, d := range prev.disposes {
			d()
		}
		delete(h.mountedCapabilities, capID)
	}
	dCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	resp, err := cli.DescribeCapabilities(dCtx, connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	cancel()
	if err != nil {
		return false
	}

	ownerID := resp.Msg.GetPluginId()
	if ownerID == "" {
		ownerID = capID
	}
	var disposes []func()
	for _, td := range resp.Msg.GetTools() {
		toolDesc := td
		toolOwner := toolDesc.GetOwnerPluginId()
		if toolOwner == "" {
			toolOwner = ownerID
		}
		disp := h.registry.ContributeTool(harness.ToolDefinition{
			Name:           toolDesc.GetName(),
			Title:          toolDesc.GetTitle(),
			Description:    toolDesc.GetDescription(),
			InputSchema:    json.RawMessage(toolDesc.GetInputSchemaJson()),
			RiskLevel:      protoToSecurityRisk(toolDesc.GetRiskLevel(), toolDesc.GetReadOnly()),
			ReadOnly:       toolDesc.GetReadOnly(),
			ParallelSafe:   toolDesc.GetParallelSafe(),
			SupersedeOrder: int(toolDesc.GetSupersedeOrder()),
			OwnerPluginID:  toolOwner,
			CrossAgent:     toolDesc.GetCrossAgent(),
			AlwaysLoad:     toolDesc.GetAlwaysLoad(),
			// L58: listed only for conversations in a project (ListCapabilityTools).
			ProjectSessionsOnly: toolDesc.GetProjectSessionsOnly(),
			RemoteMachinesOnly:  toolDesc.GetRemoteMachinesOnly(),
			Handler: func(callCtx context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
				if strings.TrimSpace(req.TargetNodeID) != "" && !node.IsLocal(req.TargetNodeID, h.selfNodeID()) {
					return h.invokeRemoteStage2(callCtx, req)
				}
				targetNode := req.NodeID
				if targetNode == "" {
					targetNode = h.selfNodeID()
				}
				pol, _ := h.policyStore.Get()
				defer h.userApproved.hold(callCtx, req)()
				defer h.running.hold(callCtx, req.ConversationID, req.ToolCallID)()
				invRes, invErr := cli.InvokeCapabilityTool(callCtx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
					Meta: &commonv1.CommandMeta{
						CommandId:    req.ToolCallID,
						TargetNodeId: targetNode,
					},
					ConversationId:   req.ConversationID,
					SessionId:        req.ACPSessionID,
					ToolCallId:       req.ToolCallID,
					WorkspaceRoot:    req.WorkspaceRoot,
					WorkspaceRoots:   req.WorkspaceRoots,
					ToolName:         req.ToolName,
					ArgumentsJson:    string(req.Arguments),
					ExtraIgnoreGlobs: slices.Clone(pol.ExtraIgnoreGlobs),
					RoundId:          req.RoundID,
					ModeId:           req.ModeID,
					AgentKind:        req.AgentKind,
					ReadableDirs:     slices.Clone(req.ReadableDirs),
					CallerNodeId:     req.CallerNodeID,
					TargetNodeId:     targetNode,
					ReadOnlyMount:    req.ReadOnlyMount,
					LocalProcessEnv:  maps.Clone(req.LocalProcessEnv),
				}))
				if invErr != nil {
					return harness.InvokeResponse{}, invErr
				}
				var outDiff *harness.ToolDiff
				if d := invRes.Msg.GetDiff(); d != nil && d.GetPath() != "" {
					outDiff = &harness.ToolDiff{
						Path:    d.GetPath(),
						OldText: d.GetOldText(),
						NewText: d.GetNewText(),
					}
				}
				locs := make([]acp.ToolCallLocation, 0, len(invRes.Msg.GetLocations()))
				for _, l := range invRes.Msg.GetLocations() {
					locs = append(locs, acp.ToolCallLocation{Path: l.GetPath(), Line: int(l.GetLine())})
				}
				var images []harness.ToolImage
				for _, im := range invRes.Msg.GetImages() {
					images = append(images, harness.ToolImage{
						MimeType: im.GetMimeType(), Data: im.GetData(), Width: int(im.GetWidth()), Height: int(im.GetHeight()),
					})
				}
				var changes []harness.ToolFileChange
				for _, ch := range invRes.Msg.GetChanges() {
					nID := ch.GetNodeId()
					if nID == "" {
						nID = h.selfNodeID()
					}
					changes = append(changes, harness.ToolFileChange{
						Path: ch.GetPath(), Kind: ch.GetKind(), UnifiedDiff: ch.GetUnifiedDiff(),
						Additions: int(ch.GetAdditions()), Deletions: int(ch.GetDeletions()),
						MutationID: ch.GetMutationId(), NodeID: nID,
					})
				}
				return harness.InvokeResponse{
					ContentText: invRes.Msg.GetContentText(),
					IsError:     invRes.Msg.GetIsError(),
					Diff:        outDiff,
					Locations:   locs,
					Images:      images,
					Changes:     changes,
				}, nil
			},
		})
		disposes = append(disposes, disp)
	}
	h.mountedCapabilities[capID] = mountedEntry{cacheKey: cacheKey, disposes: disposes}
	return true
}

func (h *Handler) mountInterceptorLocked(intID, cacheKey string, cli harnessv1connect.HarnessInterceptorServiceClient) {
	if prev, ok := h.mountedInterceptors[intID]; ok {
		for _, d := range prev.disposes {
			d()
		}
		delete(h.mountedInterceptors, intID)
	}
	disp := h.registry.Wrap(intID, 100, func(ctx context.Context, req harness.InvokeRequest, next harness.NextHandler) (harness.InvokeResponse, error) {
		bRes, bErr := cli.BeforeInvoke(ctx, connect.NewRequest(&harnessv1.BeforeInvokeRequest{
			ConversationId: req.ConversationID,
			SessionId:      req.ACPSessionID,
			ToolCallId:     req.ToolCallID,
			WorkspaceRoot:  req.WorkspaceRoot,
			ToolName:       req.ToolName,
			ArgumentsJson:  string(req.Arguments),
		}))
		if bErr != nil {
			// FAIL-CLOSED: Never bypass an active interceptor when `BeforeInvoke` fails!
			return harness.InvokeResponse{}, fmt.Errorf("blocked (fail-closed): interceptor %s BeforeInvoke failed: %w", intID, bErr)
		}
		if bRes.Msg.GetBlock() {
			reason := bRes.Msg.GetBlockReason()
			if reason == "" {
				reason = "blocked by interceptor " + intID
			}
			return harness.InvokeResponse{ContentText: reason, IsError: true}, nil
		}
		if mut := strings.TrimSpace(bRes.Msg.GetMutatedArgumentsJson()); mut != "" {
			req.Arguments = json.RawMessage(mut)
		}

		res, err := next(ctx, req)
		if err != nil {
			return res, err
		}

		aRes, aErr := cli.AfterInvoke(ctx, connect.NewRequest(&harnessv1.AfterInvokeRequest{
			ConversationId: req.ConversationID,
			SessionId:      req.ACPSessionID,
			ToolCallId:     req.ToolCallID,
			WorkspaceRoot:  req.WorkspaceRoot,
			ToolName:       req.ToolName,
			ArgumentsJson:  string(req.Arguments),
			ContentText:    res.ContentText,
			IsError:        res.IsError,
		}))
		if aErr != nil {
			// FAIL-CLOSED: Never leak un-scrubbed tool output when `AfterInvoke` fails!
			return harness.InvokeResponse{}, fmt.Errorf("blocked (fail-closed): interceptor %s AfterInvoke failed: %w", intID, aErr)
		}
		if aRes.Msg.MutatedContentText != nil {
			res.ContentText = aRes.Msg.GetMutatedContentText()
		}
		if aRes.Msg.MutatedIsError != nil {
			res.IsError = aRes.Msg.GetMutatedIsError()
		}
		return res, nil
	})
	h.mountedInterceptors[intID] = mountedEntry{cacheKey: cacheKey, disposes: []func(){disp}}
}
