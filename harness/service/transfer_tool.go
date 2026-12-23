package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/security"
)

const (
	transferToolName         = "vantaloom_transfer_file"
	transferUploadChunkBytes = 256 * 1024
)

const transferToolSchema = `{"type":"object","properties":{` +
	`"source_path":{"type":"string","description":"Source file or directory path (native path on source_machine, or machine://<id>/<path>)"},` +
	`"target_path":{"type":"string","description":"Destination file or directory path (native path on target_machine, or machine://<id>/<path>)"},` +
	`"source_machine":{"type":"string","description":"Optional source machine ID (defaults to this session's home machine)"},` +
	`"target_machine":{"type":"string","description":"Optional target machine ID (defaults to this session's home machine)"},` +
	`"recursive":{"type":"boolean","description":"Set true to recursively transfer a directory tree"}` +
	`},"required":["source_path","target_path"]}`

type transferArgs struct {
	SourcePath    string `json:"source_path"`
	TargetPath    string `json:"target_path"`
	SourceMachine string `json:"source_machine"`
	TargetMachine string `json:"target_machine"`
	Recursive     bool   `json:"recursive"`
}

type resolvedTransferEndpoint struct {
	nodeID        string
	nativePath    string
	primaryRoot   string
	roots         []string
	readOnlyRoots []string
	readableDirs  []string
	readOnly      bool
	isRemote      bool
	rawInputPath  string
}

type ctxKeyTransferPlan struct{}

type preparedTransferPlan struct {
	src       resolvedTransferEndpoint
	dst       resolvedTransferEndpoint
	recursive bool
}

func (h *Handler) registerBuiltinTransferTool() {
	h.registry.ContributeTool(harness.ToolDefinition{
		Name:          transferToolName,
		Title:         "Transfer File or Directory",
		Description:   "Stream binary or text files (or recursive directory trees with `recursive: true`) intact between workspaces or across authorized machines (`source_machine` -> `target_machine`) with end-to-end SHA-256 verification and file permission (`0755`) preservation.",
		InputSchema:   json.RawMessage(transferToolSchema),
		RiskLevel:     security.RiskWorkspaceWrite,
		ReadOnly:      false,
		ParallelSafe:  false,
		OwnerPluginID: "core.harness",
		CrossAgent:    false,
		AlwaysLoad:    true,
		Handler:       h.execTransferFile,
	})
}

func (h *Handler) workspaceFilesForNode(nodeID string) workspace_filesv1connect.WorkspaceFilesServiceClient {
	selfID := h.selfNodeID()
	if !node.IsLocal(nodeID, selfID) && h.remoteWsFilesFn != nil {
		if cli := h.remoteWsFilesFn(nodeID); cli != nil {
			return cli
		}
	}
	if h.remoteWsFilesFn != nil && node.IsLocal(nodeID, selfID) {
		if cli := h.remoteWsFilesFn(selfID); cli != nil {
			return cli
		}
	}
	return h.wsFilesClient
}

func (h *Handler) resolveTransferEndpoint(
	ctx context.Context,
	msg *harnessv1.CallCapabilityToolRequest,
	rawPath, rawMachine string,
	isDestination bool,
) (resolvedTransferEndpoint, error) {
	selfID := h.selfNodeID()
	p := strings.TrimSpace(rawPath)
	if p == "" {
		if isDestination {
			return resolvedTransferEndpoint{}, errors.New("target_path is required")
		}
		return resolvedTransferEndpoint{}, errors.New("source_path is required")
	}
	mTok := strings.TrimSpace(rawMachine)
	if uNode, uPath, isRemURI := node.ParseWorkspaceURI(p, selfID); isRemURI {
		if mTok != "" {
			resExplicit, err := h.resolveMachineToken(ctx, mTok)
			if err != nil {
				return resolvedTransferEndpoint{}, err
			}
			resURI, err := h.resolveMachineToken(ctx, uNode)
			if err != nil {
				return resolvedTransferEndpoint{}, err
			}
			if !node.IsLocal(resExplicit, selfID) && resExplicit != resURI {
				return resolvedTransferEndpoint{}, fmt.Errorf("conflicting machine %q and URI %q", rawMachine, rawPath)
			}
		}
		mTok = uNode
		p = uPath
	} else if strings.HasPrefix(strings.ToLower(p), "machine://") && uPath != "" {
		p = uPath
	}

	resolvedNode, err := h.resolveMachineToken(ctx, mTok)
	if err != nil {
		return resolvedTransferEndpoint{}, err
	}
	if node.IsLocal(resolvedNode, selfID) {
		return resolvedTransferEndpoint{
			nodeID:       selfID,
			nativePath:   p,
			primaryRoot:  msg.GetWorkspaceRoot(),
			roots:        slices.Clone(msg.GetWorkspaceRoots()),
			readableDirs: slices.Clone(msg.GetReadableDirs()),
			readOnly:     msg.GetReadOnlyMount(),
			isRemote:     false,
			rawInputPath: strings.TrimSpace(rawPath),
		}, nil
	}

	sc, authErr := h.authorizeRemoteConversationScope(ctx, msg.GetConversationId(), resolvedNode)
	if authErr != nil {
		return resolvedTransferEndpoint{}, authErr
	}
	effRoots := sc.allRoots
	if isDestination {
		effRoots = sc.writableRoots
		if node.IsArgPathBlockedByReadOnlyMountAnyOS(p, firstNonEmptyString(effRoots), sc.writableRoots, sc.readOnlyRoots) {
			return resolvedTransferEndpoint{}, fmt.Errorf("harness: target path %q falls within a read-only workspace mount on machine %q; mutating tool %q is denied", p, resolvedNode, transferToolName)
		}
		if sc.allReadOnly || (len(sc.writableRoots) == 0 && (len(sc.readOnlyRoots) > 0 || !sc.hasFullGrant)) {
			return resolvedTransferEndpoint{}, fmt.Errorf("harness: machine %q is mounted read-only for this conversation; mutating tool %q is denied", resolvedNode, transferToolName)
		}
	}
	return resolvedTransferEndpoint{
		nodeID:        resolvedNode,
		nativePath:    p,
		primaryRoot:   firstNonEmptyString(effRoots),
		roots:         effRoots,
		readOnlyRoots: sc.readOnlyRoots,
		readOnly:      sc.allReadOnly,
		isRemote:      true,
		rawInputPath:  strings.TrimSpace(rawPath),
	}, nil
}

func (h *Handler) prepareAndInvokeTransferTool(
	ctx context.Context,
	msg *harnessv1.CallCapabilityToolRequest,
	preAuthorized bool,
) (harness.InvokeResponse, error) {
	selfID := h.selfNodeID()
	if callerNode := strings.TrimSpace(msg.GetCallerNodeId()); callerNode != "" && !node.IsLocal(callerNode, selfID) {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("harness: multi-hop remote forwarding denied for %s", transferToolName),
			IsError:     true,
		}, nil
	}
	raw := bytes.TrimSpace([]byte(msg.GetArgumentsJson()))
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	var args transferArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return harness.InvokeResponse{ContentText: fmt.Sprintf("invalid %s arguments: %v", transferToolName, err), IsError: true}, nil
	}

	srcEP, err := h.resolveTransferEndpoint(ctx, msg, args.SourcePath, args.SourceMachine, false)
	if err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}
	dstEP, err := h.resolveTransferEndpoint(ctx, msg, args.TargetPath, args.TargetMachine, true)
	if err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}
	if dstEP.readOnly {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("harness: target workspace on machine %q is read-only", dstEP.nodeID),
			IsError:     true,
		}, nil
	}

	plan := preparedTransferPlan{src: srcEP, dst: dstEP, recursive: args.Recursive}
	ctxWithPlan := context.WithValue(ctx, ctxKeyTransferPlan{}, plan)

	return h.registry.Invoke(ctxWithPlan, harness.InvokeRequest{
		ConversationID:  msg.GetConversationId(),
		ACPSessionID:    msg.GetSessionId(),
		ToolCallID:      msg.GetToolCallId(),
		NodeID:          dstEP.nodeID,
		TargetNodeID:    dstEP.nodeID,
		CallerNodeID:    strings.TrimSpace(msg.GetCallerNodeId()),
		ReadOnlyMount:   dstEP.readOnly,
		WorkspaceRoot:   dstEP.primaryRoot,
		WorkspaceRoots:  dstEP.roots,
		ToolName:        transferToolName,
		Arguments:       json.RawMessage(raw),
		PreAuthorized:   preAuthorized,
		ModeID:          strings.TrimSpace(msg.GetModeId()),
		RoundID:         strings.TrimSpace(msg.GetRoundId()),
		AgentKind:       strings.TrimSpace(msg.GetAgentKind()),
		ReadableDirs:    msg.GetReadableDirs(),
		AgentNativeAuto: msg.GetAgentNativeAuto(),
	})
}

func stage2WSReq[T any](msg *T) *connect.Request[T] {
	r := connect.NewRequest(msg)
	r.Header().Set(node.HeaderHarnessStage2, "1")
	return r
}

func transferNodeCtx(ctx context.Context, ep resolvedTransferEndpoint) (context.Context, *commonv1.NodeTarget, *commonv1.CommandMeta) {
	if !ep.isRemote {
		return ctx, &commonv1.NodeTarget{NodeId: "local"}, &commonv1.CommandMeta{TargetNodeId: "local"}
	}
	return node.WithTargetNode(ctx, ep.nodeID), &commonv1.NodeTarget{NodeId: ep.nodeID}, &commonv1.CommandMeta{TargetNodeId: ep.nodeID}
}

func (h *Handler) checkRemoteTransferStage2Policy(
	ctx context.Context,
	req harness.InvokeRequest,
	ep resolvedTransferEndpoint,
	scopeKey string,
	risk harnessv1.CapabilityRiskLevel,
	detail map[string]any,
) error {
	if !ep.isRemote {
		return nil
	}
	rHar := h.remoteHarnessClientFor(ep.nodeID)
	if rHar == nil {
		return fmt.Errorf("harness: remote harness transport is not configured for machine %q", ep.nodeID)
	}
	detailJSON, _ := json.Marshal(detail)
	rCtx := node.WithTargetNode(ctx, ep.nodeID)
	gReq := connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: ep.nodeID},
		ConversationId: req.ConversationID,
		ScopeKey:       scopeKey,
		Title:          scopeKey + " " + ep.nativePath,
		Detail:         string(detailJSON),
		RiskLevel:      risk,
		ModeId:         req.ModeID,
		TargetNodeId:   ep.nodeID,
	})
	gReq.Header().Set(node.HeaderHarnessStage2, "1")
	gRes, err := rHar.CheckActionGrant(rCtx, gReq)
	if err != nil {
		return fmt.Errorf("harness: remote machine %q Stage-2 policy check failed: %w", ep.nodeID, err)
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

func (h *Handler) checkHomeTransferSourceReadPolicy(
	ctx context.Context,
	req harness.InvokeRequest,
	src resolvedTransferEndpoint,
) error {
	argMap := map[string]any{"path": src.nativePath}
	if src.isRemote {
		argMap["machine"] = src.nodeID
	}
	srcArgs, _ := json.Marshal(argMap)
	srcDef := harness.ToolDefinition{
		Name:          "vantaloom_read_file",
		Title:         "Read Transfer Source " + src.nativePath,
		RiskLevel:     security.RiskReadOnly,
		ReadOnly:      true,
		OwnerPluginID: "core.harness",
	}
	srcInv := req
	srcInv.ToolName = "vantaloom_read_file"
	srcInv.Arguments = srcArgs
	srcInv.NodeID = src.nodeID
	srcInv.TargetNodeID = src.nodeID
	srcInv.WorkspaceRoot = src.primaryRoot
	srcInv.WorkspaceRoots = src.roots
	srcInv.ReadOnlyMount = src.readOnly

	dec, reason := h.evaluateToolPolicy(ctx, srcDef, srcInv)
	switch dec {
	case security.DecisionDeny:
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: req.ConversationID, NodeID: h.selfNodeID(),
			Action: "tool.invoke:vantaloom_read_file", Risk: security.RiskReadOnly,
			Decision: security.DecisionDeny, DetailJSON: string(srcArgs),
		})
		return fmt.Errorf("%w: vantaloom_read_file (%s)", harness.ErrToolDeniedByPolicy, reason)
	case security.DecisionAskOnce, security.DecisionAskAlways:
		if req.PreAuthorized {
			return nil
		}
		var (
			verdict harness.ApprovalVerdict
			err     error
		)
		if reason == gateDelegateMarker {
			verdict, err = h.delegateGateWithSummary(ctx, srcDef, srcInv, string(srcArgs), "")
		} else {
			verdict, err = h.awaitToolApproval(ctx, srcDef, srcInv, string(srcArgs))
		}
		if err != nil {
			return err
		}
		if !verdict.Approved {
			if strings.TrimSpace(verdict.ResultText) != "" {
				return errors.New(verdict.ResultText)
			}
			return errors.New(harness.RejectedByUserText("vantaloom_read_file", verdict.Note))
		}
	}
	return nil
}

func (h *Handler) execTransferFile(ctx context.Context, req harness.InvokeRequest) (harness.InvokeResponse, error) {
	plan, ok := ctx.Value(ctxKeyTransferPlan{}).(preparedTransferPlan)
	if !ok {
		// Fallback for direct in-process Registry.Invoke calls in unit tests.
		var args transferArgs
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
		}
		fakeCall := &harnessv1.CallCapabilityToolRequest{
			ConversationId: req.ConversationID,
			WorkspaceRoot:  req.WorkspaceRoot,
			WorkspaceRoots: req.WorkspaceRoots,
			ReadableDirs:   req.ReadableDirs,
			ReadOnlyMount:  req.ReadOnlyMount,
		}
		srcEP, err := h.resolveTransferEndpoint(ctx, fakeCall, args.SourcePath, args.SourceMachine, false)
		if err != nil {
			return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
		}
		dstEP, err := h.resolveTransferEndpoint(ctx, fakeCall, args.TargetPath, args.TargetMachine, true)
		if err != nil {
			return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
		}
		plan = preparedTransferPlan{src: srcEP, dst: dstEP, recursive: args.Recursive}
	}

	if err := h.checkHomeTransferSourceReadPolicy(ctx, req, plan.src); err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}

	if err := h.checkRemoteTransferStage2Policy(ctx, req, plan.src, "vantaloom_read_file", harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY, map[string]any{
		"path": plan.src.nativePath,
	}); err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}
	if err := h.checkRemoteTransferStage2Policy(ctx, req, plan.dst, transferToolName, harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE, map[string]any{
		"path":        plan.dst.nativePath,
		"source_path": plan.src.nativePath,
		"target_path": plan.dst.nativePath,
	}); err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}

	srcCli := h.workspaceFilesForNode(plan.src.nodeID)
	dstCli := h.workspaceFilesForNode(plan.dst.nodeID)
	if srcCli == nil || dstCli == nil {
		return harness.InvokeResponse{ContentText: "workspace-files service is unavailable for file transfer", IsError: true}, nil
	}

	srcCtx, srcTarget, _ := transferNodeCtx(ctx, plan.src)
	srcStat, err := srcCli.StatWorkspacePath(srcCtx, stage2WSReq(&wfv1.StatWorkspacePathRequest{
		Target:         srcTarget,
		ConversationId: req.ConversationID,
		Path:           plan.src.nativePath,
		WorkspaceRoot:  plan.src.primaryRoot,
		WorkspaceRoots: plan.src.roots,
		ReadableDirs:   plan.src.readableDirs,
	}))
	if err != nil {
		return harness.InvokeResponse{ContentText: fmt.Sprintf("stat source %s: %v", plan.src.nativePath, err), IsError: true}, nil
	}
	if !srcStat.Msg.GetExists() || srcStat.Msg.GetEntry() == nil {
		return harness.InvokeResponse{ContentText: fmt.Sprintf("source path does not exist: %s", plan.src.nativePath), IsError: true}, nil
	}

	srcEntry := srcStat.Msg.GetEntry()
	if srcEntry.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER {
		if !plan.recursive {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("source path %q is a directory; set recursive: true (or -r) to transfer directories", plan.src.nativePath),
				IsError:     true,
			}, nil
		}
		return h.transferDirectoryTree(ctx, req, srcCli, dstCli, plan, srcEntry)
	}

	dstCtx, dstTarget, _ := transferNodeCtx(ctx, plan.dst)
	dstFinalPath := plan.dst.nativePath
	dstStat, dErr := dstCli.StatWorkspacePath(dstCtx, stage2WSReq(&wfv1.StatWorkspacePathRequest{
		Target:         dstTarget,
		ConversationId: req.ConversationID,
		Path:           dstFinalPath,
		WorkspaceRoot:  plan.dst.primaryRoot,
		WorkspaceRoots: plan.dst.roots,
	}))
	dstExisted := false
	if dErr == nil && dstStat.Msg.GetExists() && dstStat.Msg.GetEntry() != nil {
		if dstStat.Msg.GetEntry().GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER {
			dstFinalPath = node.JoinPathAnyOS(dstFinalPath, srcEntry.GetName())
			if isEndpointTargetBlockedByRO(plan.dst, dstFinalPath) {
				return harness.InvokeResponse{
					ContentText: fmt.Sprintf("harness: target path %q falls within a read-only workspace mount on machine %q; mutating tool %q is denied", dstFinalPath, plan.dst.nodeID, transferToolName),
					IsError:     true,
				}, nil
			}
			reStat, rErr := dstCli.StatWorkspacePath(dstCtx, stage2WSReq(&wfv1.StatWorkspacePathRequest{
				Target:         dstTarget,
				ConversationId: req.ConversationID,
				Path:           dstFinalPath,
				WorkspaceRoot:  plan.dst.primaryRoot,
				WorkspaceRoots: plan.dst.roots,
			}))
			if rErr == nil && reStat.Msg.GetExists() {
				dstExisted = true
				dstStat = reStat
			}
		} else {
			dstExisted = true
		}
	}
	if plan.src.nodeID == plan.dst.nodeID && dstExisted && dstStat.Msg.GetEntry() != nil &&
		strings.EqualFold(node.CleanPathAnyOS(srcEntry.GetAbsPath()), node.CleanPathAnyOS(dstStat.Msg.GetEntry().GetAbsPath())) {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("source and target resolve to the same file: %s", srcEntry.GetAbsPath()),
			IsError:     true,
		}, nil
	}

	resFile, err := h.streamSingleFileTransfer(ctx, req, srcCli, dstCli, plan.src, plan.dst, srcEntry.GetAbsPath(), dstFinalPath, dstExisted, !plan.dst.isRemote)
	if err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}
	srcDisp := formatEndpointPath(plan.src, srcEntry.GetAbsPath())
	dstDisp := formatEndpointPath(plan.dst, resFile.absPath)
	return harness.InvokeResponse{
		ContentText: fmt.Sprintf("transferred %d bytes (sha256=%s): %s -> %s", resFile.sizeBytes, resFile.sha256Hex, srcDisp, dstDisp),
		Locations:   []acp.ToolCallLocation{{Path: dstDisp, Line: 1}},
		Changes:     []harness.ToolFileChange{resFile.change},
	}, nil
}
