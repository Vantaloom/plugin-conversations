package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
)

type vtlFSEndpoint struct {
	nodeID          string
	isRemote        bool
	hasFullGrant    bool
	primaryRoot     string
	roots           []string
	writablePrimary string
	writableRoots   []string
	readOnlyRoots   []string
	readableDirs    []string
	readOnly        bool
	cli             workspace_filesv1connect.WorkspaceFilesServiceClient
}

func (h *Handler) workspaceFilesForNode(nodeID string) workspace_filesv1connect.WorkspaceFilesServiceClient {
	selfID := h.env.EffectiveNodeID()
	if h.remoteWsFilesFn != nil {
		if !node.IsLocal(nodeID, selfID) {
			if cli := h.remoteWsFilesFn(nodeID); cli != nil {
				return cli
			}
		} else if cli := h.remoteWsFilesFn(selfID); cli != nil {
			return cli
		}
	}
	return h.workspaceFilesRaw
}

func (h *Handler) resolveVtlFSEndpoint(ctx context.Context, convID, rawMachine string) (vtlFSEndpoint, error) {
	selfID := h.env.EffectiveNodeID()
	targetNode, err := node.ResolveFleetMachine(ctx, h.loomNetClient, selfID, rawMachine)
	if err != nil {
		return vtlFSEndpoint{}, err
	}
	cli := h.workspaceFilesForNode(targetNode)
	if cli == nil {
		return vtlFSEndpoint{}, errors.New("workspace-files service is unavailable")
	}

	if node.IsLocal(targetNode, selfID) {
		primaryRoot, roots := h.resolveConversationRoots(convID, "")
		var readable []string
		if live := h.liveSession(convID); live != nil {
			readable = live.readableDirs()
		}
		return vtlFSEndpoint{
			nodeID:          selfID,
			isRemote:        false,
			hasFullGrant:    true,
			primaryRoot:     primaryRoot,
			roots:           roots,
			writablePrimary: primaryRoot,
			writableRoots:   roots,
			readableDirs:    readable,
			cli:             cli,
		}, nil
	}

	scope := h.authoritativeRemoteScope(ctx, convID)
	if !slices.Contains(scope.accessibleMachines, targetNode) {
		return vtlFSEndpoint{}, fmt.Errorf("access denied: machine %q is not in conversation %s accessible_machine_ids", targetNode, convID)
	}
	var remoteRoots, writableRoots, readOnlyRoots []string
	hasMount := false
	for _, m := range scope.remoteMounts {
		if node.NormalizeID(m.GetNodeId()) != targetNode {
			continue
		}
		if p := strings.TrimSpace(m.GetPath()); p != "" {
			hasMount = true
			remoteRoots = append(remoteRoots, p)
			if m.GetReadOnly() {
				readOnlyRoots = append(readOnlyRoots, p)
			} else {
				writableRoots = append(writableRoots, p)
			}
		}
	}
	hasFullGrant := slices.Contains(scope.explicitMachines, targetNode)
	allRO := !hasFullGrant && hasMount && len(writableRoots) == 0
	primary := ""
	if len(remoteRoots) > 0 {
		primary = remoteRoots[0]
	}
	writablePrimary := ""
	if len(writableRoots) > 0 {
		writablePrimary = writableRoots[0]
	}
	return vtlFSEndpoint{
		nodeID:          targetNode,
		isRemote:        true,
		hasFullGrant:    hasFullGrant,
		primaryRoot:     primary,
		roots:           remoteRoots,
		writablePrimary: writablePrimary,
		writableRoots:   writableRoots,
		readOnlyRoots:   readOnlyRoots,
		readOnly:        allRO,
		cli:             cli,
	}, nil
}

func (h *Handler) authoritativeRemoteScope(ctx context.Context, convID string) convRemoteScope {
	if h.convClient != nil && strings.TrimSpace(convID) != "" {
		gCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: convID,
		}))
		cancel()
		if err == nil && res.Msg.GetConversation() != nil {
			c := res.Msg.GetConversation()
			selfID := h.env.EffectiveNodeID()
			_, mounts, mountNodes := node.PartitionWorkspaces(c.GetWorkspaceRoots(), c.GetRemoteWorkspaces(), selfID)
			explicit := normalizeExplicitMachineIDs(c.GetAccessibleMachineIds(), selfID)
			machines := mergeRemoteMachineIDs(explicit, mountNodes, selfID)
			h.setConvRemoteScopeWithExplicit(convID, explicit, machines, mounts)
			return convRemoteScope{loaded: true, explicitMachines: explicit, accessibleMachines: machines, remoteMounts: mounts}
		}
	}
	return h.remoteScopeForConversation(convID)
}

func stage2VtlWSReq[T any](msg *T) *connect.Request[T] {
	r := connect.NewRequest(msg)
	r.Header().Set(node.HeaderHarnessStage2, "1")
	return r
}

func (h *Handler) checkHomeVtlStage1ReadGrant(
	ctx context.Context,
	convID string,
	ep vtlFSEndpoint,
	scopeKey, title, rawPath string,
) error {
	if strings.TrimSpace(scopeKey) == "" {
		scopeKey = "vantaloom_read_file"
	}
	if h.harnessClient == nil {
		if h.env.KernelURL != "" {
			return errors.New("harness policy gate unavailable")
		}
		return nil
	}
	activeMode, turnCtx, _ := h.activeTurnInfo(convID)
	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	defer cancel()

	argMap := map[string]any{"path": rawPath}
	grantTarget := ""
	if ep.isRemote {
		argMap["machine"] = ep.nodeID
		grantTarget = ep.nodeID
	}
	detailBytes, _ := json.Marshal(argMap)
	gRes, gErr := h.harnessClient.CheckActionGrant(callCtx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		ScopeKey:       scopeKey,
		Title:          title,
		Detail:         string(detailBytes),
		RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
		ModeId:         activeMode,
		TargetNodeId:   grantTarget,
	}))
	if gErr != nil {
		return gErr
	}
	if !gRes.Msg.GetAllowed() {
		reason := strings.TrimSpace(gRes.Msg.GetReason())
		if reason == "" {
			reason = "file read denied by Vantaloom Harness policy"
		}
		return errors.New(reason)
	}
	return nil
}

func (h *Handler) checkRemoteVtlStage2Grant(
	ctx context.Context,
	convID string,
	ep vtlFSEndpoint,
	scopeKey, title, detailJSON string,
	risk harnessv1.CapabilityRiskLevel,
) error {
	if !ep.isRemote {
		return nil
	}
	if h.harnessClient == nil {
		if h.env.KernelURL != "" {
			return fmt.Errorf("harness policy gate unavailable for remote machine %q", ep.nodeID)
		}
		return nil
	}
	activeMode, _, _ := h.activeTurnInfo(convID)
	rCtx := node.WithTargetNode(ctx, ep.nodeID)
	gReq := connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: ep.nodeID},
		ConversationId: convID,
		ScopeKey:       scopeKey,
		Title:          title,
		Detail:         detailJSON,
		RiskLevel:      risk,
		ModeId:         activeMode,
		TargetNodeId:   ep.nodeID,
	})
	gReq.Header().Set(node.HeaderHarnessStage2, "1")
	gRes, err := h.harnessClient.CheckActionGrant(rCtx, gReq)
	if err != nil {
		return fmt.Errorf("remote machine %q Stage-2 policy check failed: %w", ep.nodeID, err)
	}
	if !gRes.Msg.GetAllowed() {
		reason := strings.TrimSpace(gRes.Msg.GetReason())
		if reason == "" {
			reason = fmt.Sprintf("denied by remote machine %q harness policy", ep.nodeID)
		}
		return errors.New(reason)
	}
	return nil
}

func vtlEndpointNodeCtx(ctx context.Context, ep vtlFSEndpoint) (context.Context, *commonv1.NodeTarget, *commonv1.CommandMeta) {
	if !ep.isRemote {
		return ctx, &commonv1.NodeTarget{NodeId: "local"}, &commonv1.CommandMeta{TargetNodeId: "local"}
	}
	return node.WithTargetNode(ctx, ep.nodeID), &commonv1.NodeTarget{NodeId: ep.nodeID}, &commonv1.CommandMeta{TargetNodeId: ep.nodeID}
}

func protoRawEntryToVtl(e *wfv1.WorkspaceRawEntry) acp.VtlFSEntry {
	if e == nil {
		return acp.VtlFSEntry{}
	}
	targetKind := "file"
	if e.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER {
		targetKind = "directory"
	} else if e.GetIsSymlink() && e.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_UNSPECIFIED {
		targetKind = "missing"
	}
	typ := targetKind
	if e.GetIsSymlink() {
		typ = "symlink"
	} else {
		targetKind = ""
	}
	return acp.VtlFSEntry{
		Name:          e.GetName(),
		RelPath:       e.GetRelPath(),
		AbsPath:       e.GetAbsPath(),
		Type:          typ,
		TargetKind:    targetKind,
		SizeBytes:     e.GetSizeBytes(),
		Mode:          e.GetMode(),
		MtimeUnixMs:   e.GetMtimeUnixMs(),
		IsSymlink:     e.GetIsSymlink(),
		SymlinkTarget: e.GetSymlinkTarget(),
	}
}

func (v *vtlLoopbackHandler) StatVtlFS(ctx context.Context, tc acp.ToolCallContext, req acp.VtlFSStatRequest) (acp.VtlFSStatResponse, error) {
	h := v.host
	disabled, err := h.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return acp.VtlFSStatResponse{}, err
	}
	if disabled["vantaloom_read_file"] {
		return acp.VtlFSStatResponse{}, errors.New(`tool "vantaloom_read_file" is disabled for this session`)
	}
	ep, err := h.resolveVtlFSEndpoint(ctx, tc.ConversationID, req.Machine)
	if err != nil {
		return acp.VtlFSStatResponse{}, err
	}
	if err := h.checkHomeVtlStage1ReadGrant(ctx, tc.ConversationID, ep, "vantaloom_read_file", "stat "+req.Path, req.Path); err != nil {
		return acp.VtlFSStatResponse{}, err
	}
	detailBytes, _ := json.Marshal(map[string]string{"path": req.Path})
	if err := h.checkRemoteVtlStage2Grant(ctx, tc.ConversationID, ep, "vantaloom_read_file", "stat "+req.Path, string(detailBytes), harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY); err != nil {
		return acp.VtlFSStatResponse{}, err
	}
	rCtx, target, _ := vtlEndpointNodeCtx(ctx, ep)
	res, err := ep.cli.StatWorkspacePath(rCtx, stage2VtlWSReq(&wfv1.StatWorkspacePathRequest{
		Target:         target,
		ConversationId: tc.ConversationID,
		Path:           req.Path,
		WorkspaceRoot:  ep.primaryRoot,
		WorkspaceRoots: ep.roots,
		ReadableDirs:   ep.readableDirs,
		ComputeSha256:  req.ComputeSHA256,
	}))
	if err != nil {
		return acp.VtlFSStatResponse{}, err
	}
	if !res.Msg.GetExists() {
		return acp.VtlFSStatResponse{Exists: false}, nil
	}
	entry := protoRawEntryToVtl(res.Msg.GetEntry())
	return acp.VtlFSStatResponse{
		Exists:    true,
		Entry:     &entry,
		SHA256Hex: res.Msg.GetSha256Hex(),
	}, nil
}

func (v *vtlLoopbackHandler) ListVtlFS(ctx context.Context, tc acp.ToolCallContext, req acp.VtlFSLsRequest) (acp.VtlFSLsResponse, error) {
	h := v.host
	disabled, err := h.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return acp.VtlFSLsResponse{}, err
	}
	if disabled["vantaloom_read_file"] || disabled["vantaloom_glob"] {
		return acp.VtlFSLsResponse{}, errors.New("filesystem read/list tools are disabled for this session")
	}
	ep, err := h.resolveVtlFSEndpoint(ctx, tc.ConversationID, req.Machine)
	if err != nil {
		return acp.VtlFSLsResponse{}, err
	}
	for _, scopeKey := range []string{"vantaloom_read_file", "vantaloom_glob"} {
		if err := h.checkHomeVtlStage1ReadGrant(ctx, tc.ConversationID, ep, scopeKey, "ls "+req.Path, req.Path); err != nil {
			return acp.VtlFSLsResponse{}, err
		}
	}
	detailBytes, _ := json.Marshal(map[string]string{"path": req.Path})
	for _, scopeKey := range []string{"vantaloom_read_file", "vantaloom_glob"} {
		if err := h.checkRemoteVtlStage2Grant(ctx, tc.ConversationID, ep, scopeKey, "ls "+req.Path, string(detailBytes), harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY); err != nil {
			return acp.VtlFSLsResponse{}, err
		}
	}
	rCtx, target, _ := vtlEndpointNodeCtx(ctx, ep)
	res, err := ep.cli.ListWorkspaceRawDir(rCtx, stage2VtlWSReq(&wfv1.ListWorkspaceRawDirRequest{
		Target:         target,
		ConversationId: tc.ConversationID,
		Path:           req.Path,
		WorkspaceRoot:  ep.primaryRoot,
		WorkspaceRoots: ep.roots,
		ReadableDirs:   ep.readableDirs,
		Recursive:      req.Recursive,
		MaxEntries:     req.MaxEntries,
	}))
	if err != nil {
		return acp.VtlFSLsResponse{}, err
	}
	out := make([]acp.VtlFSEntry, 0, len(res.Msg.GetEntries()))
	for _, item := range res.Msg.GetEntries() {
		out = append(out, protoRawEntryToVtl(item))
	}
	return acp.VtlFSLsResponse{
		AbsPath:   res.Msg.GetAbsPath(),
		Truncated: res.Msg.GetTruncated(),
		Entries:   out,
	}, nil
}

func (v *vtlLoopbackHandler) StreamReadVtlFS(ctx context.Context, tc acp.ToolCallContext, req acp.VtlFSReadRequest, w http.ResponseWriter) error {
	h := v.host
	disabled, err := h.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return err
	}
	if disabled["vantaloom_read_file"] {
		return errors.New(`tool "vantaloom_read_file" is disabled for this session`)
	}
	ep, err := h.resolveVtlFSEndpoint(ctx, tc.ConversationID, req.Machine)
	if err != nil {
		return err
	}
	if err := h.checkHomeVtlStage1ReadGrant(ctx, tc.ConversationID, ep, "vantaloom_read_file", "read "+req.Path, req.Path); err != nil {
		return err
	}
	detailBytes, _ := json.Marshal(map[string]string{"path": req.Path})
	if err := h.checkRemoteVtlStage2Grant(ctx, tc.ConversationID, ep, "vantaloom_read_file", "read "+req.Path, string(detailBytes), harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY); err != nil {
		return err
	}
	rCtx, target, _ := vtlEndpointNodeCtx(ctx, ep)
	stream, err := ep.cli.ReadWorkspaceBinaryStream(rCtx, stage2VtlWSReq(&wfv1.ReadWorkspaceBinaryStreamRequest{
		Target:         target,
		ConversationId: tc.ConversationID,
		Path:           req.Path,
		WorkspaceRoot:  ep.primaryRoot,
		WorkspaceRoots: ep.roots,
		ReadableDirs:   ep.readableDirs,
		Offset:         req.Offset,
		MaxBytes:       req.MaxBytes,
	}))
	if err != nil {
		return err
	}
	defer stream.Close()

	if !stream.Receive() {
		if sErr := stream.Err(); sErr != nil {
			return sErr
		}
		return errors.New("empty stream response from workspace-files")
	}

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)

	processFrame := func(frame *wfv1.ReadWorkspaceBinaryStreamResponse) error {
		if data := frame.GetData(); len(data) > 0 {
			if _, wErr := w.Write(data); wErr != nil {
				return wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		return nil
	}
	if err := processFrame(stream.Msg()); err != nil || stream.Msg().GetEof() {
		return nil
	}
	for stream.Receive() {
		if err := processFrame(stream.Msg()); err != nil || stream.Msg().GetEof() {
			return nil
		}
	}
	return nil
}
