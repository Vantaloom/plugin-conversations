package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

const vtlUploadChunkBytes = 256 * 1024

func (v *vtlLoopbackHandler) StreamWriteVtlFS(ctx context.Context, tc acp.ToolCallContext, meta acp.VtlFSWriteMeta, body io.Reader) (acp.VtlFSWriteResponse, error) {
	h := v.host
	disabled, err := h.disabledTools(ctx, tc.ConversationID)
	if err != nil {
		return acp.VtlFSWriteResponse{}, err
	}
	if disabled["vantaloom_write_file"] {
		return acp.VtlFSWriteResponse{ContentText: `tool "vantaloom_write_file" is disabled for this session`, IsError: true}, nil
	}
	ep, err := h.resolveVtlFSEndpoint(ctx, tc.ConversationID, meta.Machine)
	if err != nil {
		return acp.VtlFSWriteResponse{ContentText: err.Error(), IsError: true}, nil
	}
	if ep.readOnly {
		return acp.VtlFSWriteResponse{
			ContentText: fmt.Sprintf("target workspace mount on machine %q is read-only", ep.nodeID),
			IsError:     true,
		}, nil
	}
	if ep.isRemote {
		if node.IsArgPathBlockedByReadOnlyMountAnyOS(meta.Path, ep.writablePrimary, ep.writableRoots, ep.readOnlyRoots) {
			return acp.VtlFSWriteResponse{
				ContentText: fmt.Sprintf("target path %q falls within a read-only workspace mount on machine %q", meta.Path, ep.nodeID),
				IsError:     true,
			}, nil
		}
		if len(ep.writableRoots) == 0 && (len(ep.readOnlyRoots) > 0 || !ep.hasFullGrant) {
			return acp.VtlFSWriteResponse{
				ContentText: fmt.Sprintf("target workspace mount on machine %q is read-only", ep.nodeID),
				IsError:     true,
			}, nil
		}
	}

	argMap := map[string]any{"path": meta.Path}
	if ep.isRemote {
		argMap["machine"] = ep.nodeID
	}
	argBytes, _ := json.Marshal(argMap)
	argStr := string(argBytes)

	activeMode, turnCtx, roundID := h.activeTurnInfo(tc.ConversationID)
	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	defer cancel()

	// Stage 1 home-node policy & approval gate check (fail-closed when running under Kernel).
	if h.harnessClient == nil && h.env.KernelURL != "" {
		return acp.VtlFSWriteResponse{ContentText: "harness policy gate unavailable", IsError: true}, nil
	}
	if h.harnessClient != nil {
		grantTarget := ""
		if ep.isRemote {
			grantTarget = ep.nodeID
		}
		gRes, gErr := h.harnessClient.CheckActionGrant(callCtx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: tc.ConversationID,
			ScopeKey:       "vantaloom_write_file",
			Title:          "写入文件 " + meta.Path,
			Detail:         argStr,
			RiskLevel:      harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
			ModeId:         activeMode,
			TargetNodeId:   grantTarget,
		}))
		if gErr != nil {
			return acp.VtlFSWriteResponse{ContentText: gErr.Error(), IsError: true}, nil
		}
		if !gRes.Msg.GetAllowed() {
			reason := strings.TrimSpace(gRes.Msg.GetReason())
			if reason == "" {
				reason = "file write denied by Vantaloom Harness policy"
			}
			return acp.VtlFSWriteResponse{ContentText: reason, IsError: true}, nil
		}
	}
	// Stage 2 target-node policy check when writing to a remote machine.
	if ep.isRemote {
		targetDetail, _ := json.Marshal(map[string]string{"path": meta.Path})
		if err := h.checkRemoteVtlStage2Grant(callCtx, tc.ConversationID, ep, "vantaloom_write_file", "写入文件 "+meta.Path, string(targetDetail), harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE); err != nil {
			return acp.VtlFSWriteResponse{ContentText: err.Error(), IsError: true}, nil
		}
	}

	callID := fmt.Sprintf("vtl-%d", h.globalTurnSeq.Add(1))
	evID := fmt.Sprintf("tc-vtl-%s", callID)
	var runtimeID, trackLbl, runID string
	var profile *harness.ToolAssimilationProfile
	if live := h.liveSession(tc.ConversationID); live != nil {
		runtimeID = live.runtimeID
		trackLbl = trackModeLabel(live.trackMode)
		profile = live.effectiveToolProfile()
		live.mu.Lock()
		if live.activeTurn != nil {
			runID = live.activeTurn.runID
		}
		live.mu.Unlock()
	}
	if roundID == "" {
		roundID = h.latestRoundIDForTimeline(callCtx, tc.ConversationID)
	}
	if runtimeID == "" {
		runtimeID = "vtl"
	}
	localPrimary, localRoots := h.resolveConversationRoots(tc.ConversationID, "")
	startedAt := time.Now()
	startedMs := startedAt.UnixMilli()
	const toolName = "vantaloom_write_file"

	if roundID != "" && h.convClient != nil {
		initUpd := acp.NormalizedUpdate{
			ToolCallID: callID,
			Title:      toolName,
			HasTitle:   true,
			Status:     "in_progress",
			RawInput:   json.RawMessage(argStr),
		}
		assim := harness.AssimilateToolUpdateWithProfile(profile, initUpd, toolName, "", argStr, startedMs, 0, localPrimary, localRoots)
		payloadJSON := assim.BuildPayloadJSON(callID, runtimeID, trackLbl, argStr)
		h.appendConvEventWithIO(tc.ConversationID, &conversationsv1.ConversationEventItem{
			Id:              evID,
			RoundId:         roundID,
			RunId:           runID,
			Kind:            assim.FlowKind,
			ActionLabel:     assim.ActionLabel,
			Title:           assim.Title,
			Detail:          truncateInline(assim.Detail, 2048),
			Status:          "running",
			ModelLabel:      runtimeID,
			CreatedAtUnixMs: startedMs,
			PayloadJson:     payloadJSON,
		}, assim.Detail, argStr, "")
	}

	rCtx, rTarget, rMeta := vtlEndpointNodeCtx(callCtx, ep)
	existed := false
	if stRes, sErr := ep.cli.StatWorkspacePath(rCtx, stage2VtlWSReq(&wfv1.StatWorkspacePathRequest{
		Target:         rTarget,
		ConversationId: tc.ConversationID,
		Path:           meta.Path,
		WorkspaceRoot:  ep.writablePrimary,
		WorkspaceRoots: ep.writableRoots,
	})); sErr == nil && stRes.Msg.GetExists() {
		existed = true
	}

	finishErr := func(err error) (acp.VtlFSWriteResponse, error) {
		txt := err.Error()
		h.finalizeVtlTimelineEvent(tc.ConversationID, roundID, evID, callID, toolName, argStr, runtimeID, trackLbl, localPrimary, localRoots, profile, startedAt, startedMs, txt, true, nil, nil)
		return acp.VtlFSWriteResponse{ContentText: txt, IsError: true}, nil
	}

	beginRes, err := ep.cli.BeginWorkspaceBinaryUpload(rCtx, stage2VtlWSReq(&wfv1.BeginWorkspaceBinaryUploadRequest{
		Meta:              rMeta,
		ConversationId:    tc.ConversationID,
		Path:              meta.Path,
		WorkspaceRoot:     ep.writablePrimary,
		WorkspaceRoots:    ep.writableRoots,
		ReadOnlyMount:     ep.readOnly,
		ExpectedSizeBytes: meta.ExpectedSizeBytes,
		Mode:              meta.Mode,
	}))
	if err != nil {
		return finishErr(err)
	}
	uploadID := beginRes.Msg.GetUploadId()
	abortUpload := func() {
		aCtx, aCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer aCancel()
		if ep.isRemote {
			aCtx = node.WithTargetNode(aCtx, ep.nodeID)
		}
		_, _ = ep.cli.AbortWorkspaceBinaryUpload(aCtx, stage2VtlWSReq(&wfv1.AbortWorkspaceBinaryUploadRequest{
			Meta:     rMeta,
			UploadId: uploadID,
		}))
	}

	hasher := sha256.New()
	buf := make([]byte, vtlUploadChunkBytes)
	var offset uint64
	for {
		n, rErr := io.ReadFull(body, buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			hasher.Write(chunk)
			if _, uErr := ep.cli.UploadWorkspaceBinaryChunk(rCtx, stage2VtlWSReq(&wfv1.UploadWorkspaceBinaryChunkRequest{
				Meta:     rMeta,
				UploadId: uploadID,
				Offset:   offset,
				Data:     chunk,
			})); uErr != nil {
				abortUpload()
				return finishErr(uErr)
			}
			offset += uint64(n)
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) || errors.Is(rErr, io.ErrUnexpectedEOF) {
				break
			}
			abortUpload()
			return finishErr(rErr)
		}
	}

	actualSha := hex.EncodeToString(hasher.Sum(nil))
	if exp := strings.ToLower(strings.TrimSpace(meta.ExpectedSHA256Hex)); exp != "" && exp != actualSha {
		abortUpload()
		return finishErr(fmt.Errorf("sha256 mismatch: expected %s, got %s", exp, actualSha))
	}

	commitRes, err := ep.cli.CommitWorkspaceBinaryUpload(rCtx, stage2VtlWSReq(&wfv1.CommitWorkspaceBinaryUploadRequest{
		Meta:              rMeta,
		UploadId:          uploadID,
		ExpectedSha256Hex: actualSha,
		RoundId:           roundID,
		ToolCallId:        callID,
		RecordHistory:     !ep.isRemote,
	}))
	if err != nil {
		return finishErr(err)
	}

	dispPath := commitRes.Msg.GetAbsPath()
	if ep.isRemote {
		dispPath = node.FormatWorkspaceURI(ep.nodeID, dispPath)
	}
	kind := "created"
	if existed {
		kind = "modified"
	}
	protoChanges := []*harnessv1.CapabilityToolFileChange{
		{
			Path:       dispPath,
			NodeId:     ep.nodeID,
			Kind:       kind,
			MutationId: commitRes.Msg.GetMutationId(),
		},
	}
	contentText := fmt.Sprintf("wrote %d bytes (sha256=%s) to %s", commitRes.Msg.GetSizeBytes(), commitRes.Msg.GetSha256Hex(), dispPath)
	h.finalizeVtlTimelineEvent(tc.ConversationID, roundID, evID, callID, toolName, argStr, runtimeID, trackLbl, localPrimary, localRoots, profile, startedAt, startedMs, contentText, false, protoChanges, nil)

	return acp.VtlFSWriteResponse{
		ContentText: contentText,
		AbsPath:     dispPath,
		SizeBytes:   commitRes.Msg.GetSizeBytes(),
		SHA256Hex:   commitRes.Msg.GetSha256Hex(),
		Changes: []acp.VtlFileChange{
			{
				Path:       dispPath,
				NodeID:     ep.nodeID,
				Kind:       kind,
				MutationID: commitRes.Msg.GetMutationId(),
			},
		},
	}, nil
}
