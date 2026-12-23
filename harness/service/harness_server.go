// Package service implements `core.harness` (`vantaloom.harness.v1.HarnessService`):
//   - 100% Equal-Rights Capability Bus discovering any active plugin providing `harness.capability.*`
//     (including `builtin.workspace-files`, `builtin.terminal-sessions`, `builtin.browser`, and `.vtlx` market plugins)
//   - Equal-Rights Cross-Process Interceptor Bus discovering any active plugin providing `harness.interceptor.*`
//     with strict fail-closed enforcement whenever an interceptor fails or rejects
//   - Unified D-15 Policy Gate (`allow` / `ask` / `deny`) with user-editable `HarnessPolicy` (`config.Store`),
//     `ApprovalEventCard` suspension + Supervisor Activity Lease protection, SHA-256 hash-chained `AuditLedger`,
//     and L96 Two-Stage Cross-Machine Gate + Handle Affinity.
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/kernel/v1/kernelv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1/auto_approvalv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/danger_reflection/v1/danger_reflectionv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/downloads/v1/downloadsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/security"
)

// Options configures `Handler`.
type Options struct {
	Env                        plugin.RuntimeEnv
	KernelClient               kernelv1connect.KernelTransportServiceClient
	ConversationsClient        conversationsv1connect.ConversationsServiceClient
	LoomNetClient              loomnetv1connect.LoomNetServiceClient
	RemoteHarnessClient        func(targetNode string) harnessv1connect.HarnessServiceClient
	WorkspaceFilesClient       workspace_filesv1connect.WorkspaceFilesServiceClient
	RemoteWorkspaceFilesClient func(targetNode string) workspace_filesv1connect.WorkspaceFilesServiceClient
	DownloadsClient            downloadsv1connect.DownloadsServiceClient
	DirectCapabilities         map[string]harnessv1connect.HarnessCapabilityServiceClient
	DirectInterceptors         map[string]harnessv1connect.HarnessInterceptorServiceClient
	// AutoApproval is builtin.auto-approval (L75): the gate behind approval and auto mode; nil = from the kernel.
	AutoApproval AutoApproval
	// DangerReflector is builtin.danger-reflection (folder_access.go); nil = from the kernel.
	DangerReflector DangerReflector
}

// Handler implements `HarnessServiceHandler`.
type Handler struct {
	harnessv1connect.UnimplementedHarnessServiceHandler

	env                 plugin.RuntimeEnv
	kernelClient        kernelv1connect.KernelTransportServiceClient
	convClient          conversationsv1connect.ConversationsServiceClient
	loomClient          loomnetv1connect.LoomNetServiceClient
	remoteHarness       harnessv1connect.HarnessServiceClient
	remoteHarnessFn     func(targetNode string) harnessv1connect.HarnessServiceClient
	wsFilesClient       workspace_filesv1connect.WorkspaceFilesServiceClient
	remoteWsFilesFn     func(targetNode string) workspace_filesv1connect.WorkspaceFilesServiceClient
	downloadsClient     downloadsv1connect.DownloadsServiceClient
	hasDownloadsManager atomic.Bool
	policyStore         *config.Store[PersistedPolicy]
	registry            *harness.Registry
	grants              *harness.GrantLedger
	audit               *security.AuditLedger

	directMu           sync.RWMutex
	directCapabilities map[string]harnessv1connect.HarnessCapabilityServiceClient
	directInterceptors map[string]harnessv1connect.HarnessInterceptorServiceClient

	mountMu             sync.Mutex
	hasInitialSync      atomic.Bool
	watchingTopic       atomic.Bool
	mountedCapabilities map[string]mountedEntry
	mountedInterceptors map[string]mountedEntry
	capClients          sync.Map
	intClients          sync.Map

	approvalMu  sync.Mutex
	approvals   map[string]*pendingApproval
	approvalSeq atomic.Uint64
	// autoApproval decides approval- and auto-mode calls (gate_delegate.go).
	autoApproval AutoApproval
	// reflector and userApproved: a folder outside the conversation's (folder_access.go).
	reflector    DangerReflector
	userApproved userApprovedCalls
	running      runningTrails // approval_trail.go
	// pendingTopic keeps topic harness.pending-approvals in step with approvals (pending_approvals.go).
	pendingTopic *plugin.TopicPublisher
}

func NewHandler(dataDir string, opts Options) (*Handler, error) {
	harnessDir := filepath.Join(dataDir, "harness")
	if err := os.MkdirAll(harnessDir, 0o755); err != nil {
		return nil, err
	}
	audit, err := security.OpenAuditLedger(filepath.Join(harnessDir, "audit.ndjson"))
	if err != nil {
		return nil, err
	}
	pStore, err := config.OpenStore(filepath.Join(harnessDir, "policy.json"), defaultPersistedPolicy())
	if err != nil {
		_ = audit.Close()
		return nil, err
	}

	kCli := opts.KernelClient
	if kCli == nil && opts.Env.KernelURL != "" {
		kCli = opts.Env.KernelTransportClient()
	}
	cCli := opts.ConversationsClient
	if cCli == nil && opts.Env.KernelURL != "" {
		cCli = conversationsv1connect.NewConversationsServiceClient(opts.Env.CapabilityClient("conversations"), opts.Env.KernelURL)
	}
	lCli := opts.LoomNetClient
	if lCli == nil && opts.Env.KernelURL != "" {
		lCli = loomnetv1connect.NewLoomNetServiceClient(opts.Env.CapabilityClient("loomnet"), opts.Env.KernelURL)
	}
	var rHarness harnessv1connect.HarnessServiceClient
	if opts.Env.KernelURL != "" {
		rHarness = harnessv1connect.NewHarnessServiceClient(opts.Env.CapabilityClient("harness"), opts.Env.KernelURL)
	}
	wfCli := opts.WorkspaceFilesClient
	if wfCli == nil && opts.Env.KernelURL != "" {
		wfCli = workspace_filesv1connect.NewWorkspaceFilesServiceClient(opts.Env.CapabilityClient("workspaceFiles"), opts.Env.KernelURL)
	}
	dlCli := opts.DownloadsClient
	if dlCli == nil && opts.Env.KernelURL != "" {
		dlCli = downloadsv1connect.NewDownloadsServiceClient(opts.Env.CapabilityClient("downloads.manager"), opts.Env.KernelURL)
	}

	reg := harness.NewRegistry()
	reg.Audit = audit
	curPol, _ := pStore.Get()
	reg.SetThresholds(int(curPol.LoopBreakThreshold), int(curPol.MaxOutputBytes))

	directCaps := make(map[string]harnessv1connect.HarnessCapabilityServiceClient, len(opts.DirectCapabilities))
	for k, v := range opts.DirectCapabilities {
		directCaps[k] = v
	}
	directInts := make(map[string]harnessv1connect.HarnessInterceptorServiceClient, len(opts.DirectInterceptors))
	for k, v := range opts.DirectInterceptors {
		directInts[k] = v
	}

	aa := opts.AutoApproval
	if aa == nil && opts.Env.KernelURL != "" {
		aa = auto_approvalv1connect.NewAutoApprovalServiceClient(opts.Env.CapabilityClient("auto-approval"), opts.Env.KernelURL)
	}

	refl := opts.DangerReflector
	if refl == nil && opts.Env.KernelURL != "" {
		refl = danger_reflectionv1connect.NewDangerReflectionServiceClient(opts.Env.CapabilityClient("danger-reflection"), opts.Env.KernelURL)
	}

	h := &Handler{
		autoApproval:        aa,
		reflector:           refl,
		env:                 opts.Env,
		kernelClient:        kCli,
		convClient:          cCli,
		loomClient:          lCli,
		remoteHarness:       rHarness,
		remoteHarnessFn:     opts.RemoteHarnessClient,
		wsFilesClient:       wfCli,
		remoteWsFilesFn:     opts.RemoteWorkspaceFilesClient,
		downloadsClient:     dlCli,
		policyStore:         pStore,
		registry:            reg,
		grants:              harness.NewGrantLedger(),
		audit:               audit,
		directCapabilities:  directCaps,
		directInterceptors:  directInts,
		mountedCapabilities: make(map[string]mountedEntry),
		mountedInterceptors: make(map[string]mountedEntry),
		approvals:           make(map[string]*pendingApproval),
	}

	reg.PolicyEvaluator = h.evaluateCallPolicy
	reg.ApprovalGate = h.awaitToolApproval
	h.registerBuiltinTransferTool()
	if opts.Env.KernelURL != "" {
		h.pendingTopic = plugin.NewTopicPublisher(opts.Env, pendingApprovalsTopic, h.pendingInputsSnapshot)
		h.pendingTopic.Mark() // an empty list up front: the workbench knows the list is complete
	}
	if opts.DownloadsClient != nil {
		h.hasDownloadsManager.Store(true)
	}
	return h, nil
}

func (h *Handler) selfNodeID() string {
	return h.env.EffectiveNodeID()
}

func (h *Handler) Close() error {
	if h.pendingTopic != nil {
		h.pendingTopic.Close()
	}
	return h.audit.Close()
}

// Registry exposes the underlying Equal-Rights Capability Bus for in-process unit verification.
func (h *Handler) Registry() *harness.Registry {
	return h.registry
}

// SetDirectCapability hot-mounts or disposes a direct capability client (for unit & hot-swap tests).
func (h *Handler) SetDirectCapability(ctx context.Context, capID string, cli harnessv1connect.HarnessCapabilityServiceClient) {
	h.directMu.Lock()
	if cli == nil {
		delete(h.directCapabilities, capID)
	} else {
		h.directCapabilities[capID] = cli
	}
	h.directMu.Unlock()
	h.hasInitialSync.Store(false)
	h.ensureSynced(ctx)
}

// SetDirectInterceptor hot-mounts or disposes a direct interceptor client (for unit & hot-swap tests).
func (h *Handler) SetDirectInterceptor(ctx context.Context, intID string, cli harnessv1connect.HarnessInterceptorServiceClient) {
	h.directMu.Lock()
	if cli == nil {
		delete(h.directInterceptors, intID)
	} else {
		h.directInterceptors[intID] = cli
	}
	h.directMu.Unlock()
	h.hasInitialSync.Store(false)
	h.ensureSynced(ctx)
}

func (h *Handler) ListCapabilityTools(
	ctx context.Context,
	req *connect.Request[harnessv1.ListCapabilityToolsRequest],
) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	h.ensureSynced(ctx)
	pol, _ := h.policyStore.Get()
	contract := pol.StaticSystemContract
	if strings.TrimSpace(contract) == "" {
		contract = DefaultStaticSystemContract
	}
	defs := h.registry.Tools()
	inProject, err := h.conversationInProject(ctx, req.Msg.GetConversationId(), defs)
	if err != nil {
		return nil, err
	}
	out := make([]*harnessv1.CapabilityToolDescriptor, 0, len(defs))
	for _, d := range defs {
		if d.ProjectSessionsOnly && !inProject {
			continue
		}
		out = append(out, &harnessv1.CapabilityToolDescriptor{
			Name:                d.Name,
			Title:               d.Title,
			Description:         d.Description,
			InputSchemaJson:     string(d.InputSchema),
			RiskLevel:           securityToProtoRisk(d.RiskLevel),
			ReadOnly:            d.ReadOnly,
			ParallelSafe:        d.ParallelSafe,
			SupersedeOrder:      int32(d.SupersedeOrder),
			OwnerPluginId:       d.OwnerPluginID,
			CrossAgent:          d.CrossAgent,
			AlwaysLoad:          d.AlwaysLoad,
			ProjectSessionsOnly: d.ProjectSessionsOnly,
			RemoteMachinesOnly:  d.RemoteMachinesOnly,
		})
	}
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{
		PrefixSha256:         h.registry.ComputeImmutablePrefixHash(contract),
		StaticSystemContract: contract,
		Tools:                out,
	}), nil
}

func (h *Handler) conversationInProject(ctx context.Context, convID string, defs []harness.ToolDefinition) (bool, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return false, nil
	}
	needed := false
	for _, d := range defs {
		if d.ProjectSessionsOnly {
			needed = true
			break
		}
	}
	if !needed {
		return false, nil
	}
	if h.convClient == nil {
		return false, connect.NewError(connect.CodeUnavailable, errors.New("harness: the conversation store is unavailable; cannot tell whether the conversation is in a project"))
	}
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(cCtx, connect.NewRequest(&convv1.GetConversationRequest{ConversationId: convID}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, fmt.Errorf("harness: read conversation %s: %w", convID, err)
	}
	return strings.TrimSpace(res.Msg.GetConversation().GetProjectId()) != "", nil
}

func (h *Handler) CallCapabilityTool(
	ctx context.Context,
	req *connect.Request[harnessv1.CallCapabilityToolRequest],
) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	h.ensureSynced(ctx)
	trustedPreAuth := req.Msg.GetPreAuthorized() && isTrustedPreAuthRequest(ctx, req.Header())
	ctx, trail := withTrailSlot(ctx)
	res, err := h.prepareAndInvokeCall(ctx, req.Msg, trustedPreAuth)
	if err != nil {
		cErr := connect.NewError(connect.CodeInternal, err)
		trail.writeTo(cErr.Meta())
		return nil, cErr
	}
	var outDiff *harnessv1.CapabilityToolDiff
	if res.Diff != nil {
		outDiff = &harnessv1.CapabilityToolDiff{
			Path:    res.Diff.Path,
			OldText: res.Diff.OldText,
			NewText: res.Diff.NewText,
		}
	}
	locs := make([]*harnessv1.CapabilityToolLocation, 0, len(res.Locations))
	for _, l := range res.Locations {
		locs = append(locs, &harnessv1.CapabilityToolLocation{Path: l.Path, Line: int32(l.Line)})
	}
	images := make([]*harnessv1.CapabilityToolImage, 0, len(res.Images))
	for _, im := range res.Images {
		images = append(images, &harnessv1.CapabilityToolImage{
			MimeType: im.MimeType, Data: im.Data, Width: uint32(im.Width), Height: uint32(im.Height),
		})
	}
	changes := make([]*harnessv1.CapabilityToolFileChange, 0, len(res.Changes))
	for _, ch := range res.Changes {
		changes = append(changes, &harnessv1.CapabilityToolFileChange{
			Path: ch.Path, Kind: ch.Kind, UnifiedDiff: ch.UnifiedDiff,
			Additions: uint32(ch.Additions), Deletions: uint32(ch.Deletions),
			MutationId: ch.MutationID, NodeId: ch.NodeID,
		})
	}
	text := res.ContentText
	if isAutoPermissionMode(req.Msg.GetModeId()) {
		text = trail.withUnseenNote(text)
	}
	out := connect.NewResponse(&harnessv1.CallCapabilityToolResponse{
		ContentText: text,
		IsError:     res.IsError,
		Diff:        outDiff,
		Locations:   locs,
		Images:      images,
		Changes:     changes,
	})
	trail.writeTo(out.Header())
	return out, nil
}

func (h *Handler) GetHarnessPolicy(
	_ context.Context,
	_ *connect.Request[harnessv1.GetHarnessPolicyRequest],
) (*connect.Response[harnessv1.GetHarnessPolicyResponse], error) {
	pol, rev := h.policyStore.Get()
	return connect.NewResponse(&harnessv1.GetHarnessPolicyResponse{
		Resource: &commonv1.ResourceMeta{
			Revision: rev, UpdatedAtUnixMs: time.Now().UnixMilli(), NodeId: h.selfNodeID(),
		},
		Policy: persistedToProtoPolicy(pol),
	}), nil
}

func (h *Handler) UpdateHarnessPolicy(
	_ context.Context,
	req *connect.Request[harnessv1.UpdateHarnessPolicyRequest],
) (*connect.Response[harnessv1.UpdateHarnessPolicyResponse], error) {
	in := req.Msg.GetPolicy()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("missing policy"))
	}
	if err := validateProtoHarnessPolicy(in); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	expectedRev := uint64(0)
	if req.Msg.GetMeta() != nil {
		expectedRev = req.Msg.GetMeta().GetExpectedRevision()
	}
	var validationErr error
	updated, rev, err := h.policyStore.Update(expectedRev, func(cur PersistedPolicy) (PersistedPolicy, error) {
		next, mErr := mergeAndValidateProtoPolicy(cur, in)
		if mErr != nil {
			validationErr = mErr
			return cur, mErr
		}
		return next, nil
	})
	if validationErr != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, validationErr)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	h.registry.SetThresholds(int(updated.LoopBreakThreshold), int(updated.MaxOutputBytes))
	return connect.NewResponse(&harnessv1.UpdateHarnessPolicyResponse{
		Resource: &commonv1.ResourceMeta{
			Revision: rev, UpdatedAtUnixMs: time.Now().UnixMilli(), NodeId: h.selfNodeID(),
		},
		Policy: persistedToProtoPolicy(updated),
	}), nil
}
