package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

type singleFileTransferOutcome struct {
	absPath   string
	sizeBytes uint64
	sha256Hex string
	change    harness.ToolFileChange
}

func formatEndpointPath(ep resolvedTransferEndpoint, absPath string) string {
	if ep.isRemote {
		return formatRemoteResultPath(ep.nodeID, absPath)
	}
	return absPath
}

func isEndpointTargetBlockedByRO(ep resolvedTransferEndpoint, rawTarget string) bool {
	return node.IsArgPathBlockedByReadOnlyMountAnyOS(rawTarget, ep.primaryRoot, ep.roots, ep.readOnlyRoots)
}

func (h *Handler) streamSingleFileTransfer(
	ctx context.Context,
	req harness.InvokeRequest,
	srcCli, dstCli workspace_filesv1connect.WorkspaceFilesServiceClient,
	srcEP, dstEP resolvedTransferEndpoint,
	srcPath, dstPath string,
	dstExisted, recordLocalHistory bool,
) (singleFileTransferOutcome, error) {
	srcCtx, srcTarget, _ := transferNodeCtx(ctx, srcEP)
	dstCtx, _, dstMeta := transferNodeCtx(ctx, dstEP)

	stream, err := srcCli.ReadWorkspaceBinaryStream(srcCtx, stage2WSReq(&wfv1.ReadWorkspaceBinaryStreamRequest{
		Target:         srcTarget,
		ConversationId: req.ConversationID,
		Path:           srcPath,
		WorkspaceRoot:  srcEP.primaryRoot,
		WorkspaceRoots: srcEP.roots,
		ReadableDirs:   srcEP.readableDirs,
	}))
	if err != nil {
		return singleFileTransferOutcome{}, fmt.Errorf("open source stream %s: %w", srcPath, err)
	}
	defer stream.Close()

	var (
		uploadID     string
		writeOffset  uint64
		chunkBuf     = make([]byte, 0, transferUploadChunkBytes)
		hasher       = sha256.New()
		streamShaHex string
		sawEOF       bool
		ledger       *crossMachineLedgerHandle
	)
	failTransfer := func(err error) (singleFileTransferOutcome, error) {
		ledger.finishError(writeOffset, err)
		return singleFileTransferOutcome{}, err
	}
	abortUpload := func() {
		if uploadID == "" {
			return
		}
		aCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if dstEP.isRemote {
			aCtx = node.WithTargetNode(aCtx, dstEP.nodeID)
		}
		_, _ = dstCli.AbortWorkspaceBinaryUpload(aCtx, stage2WSReq(&wfv1.AbortWorkspaceBinaryUploadRequest{
			Meta:     dstMeta,
			UploadId: uploadID,
		}))
	}

	flushBuf := func() error {
		if len(chunkBuf) == 0 {
			return nil
		}
		payload := append([]byte(nil), chunkBuf...)
		_, uErr := dstCli.UploadWorkspaceBinaryChunk(dstCtx, stage2WSReq(&wfv1.UploadWorkspaceBinaryChunkRequest{
			Meta:     dstMeta,
			UploadId: uploadID,
			Offset:   writeOffset,
			Data:     payload,
		}))
		if uErr != nil {
			return uErr
		}
		writeOffset += uint64(len(payload))
		chunkBuf = chunkBuf[:0]
		ledger.onProgress(writeOffset)
		return nil
	}

	for stream.Receive() {
		frame := stream.Msg()
		if uploadID == "" {
			ledger = h.beginCrossMachineTransferLedger(ctx, req.ConversationID, srcEP, dstEP, srcPath, dstPath, frame.GetTotalBytes())
			beginRes, bErr := dstCli.BeginWorkspaceBinaryUpload(dstCtx, stage2WSReq(&wfv1.BeginWorkspaceBinaryUploadRequest{
				Meta:              dstMeta,
				ConversationId:    req.ConversationID,
				Path:              dstPath,
				WorkspaceRoot:     dstEP.primaryRoot,
				WorkspaceRoots:    dstEP.roots,
				ReadOnlyMount:     dstEP.readOnly,
				ExpectedSizeBytes: frame.GetTotalBytes(),
				Mode:              frame.GetMode(),
				MtimeUnixMs:       frame.GetMtimeUnixMs(),
			}))
			if bErr != nil {
				return failTransfer(fmt.Errorf("begin target upload %s: %w", dstPath, bErr))
			}
			uploadID = beginRes.Msg.GetUploadId()
		}
		data := frame.GetData()
		if len(data) > 0 {
			hasher.Write(data)
			rem := data
			for len(rem) > 0 {
				space := transferUploadChunkBytes - len(chunkBuf)
				take := min(space, len(rem))
				chunkBuf = append(chunkBuf, rem[:take]...)
				rem = rem[take:]
				if len(chunkBuf) >= transferUploadChunkBytes {
					if fErr := flushBuf(); fErr != nil {
						abortUpload()
						return failTransfer(fmt.Errorf("upload chunk to %s: %w", dstPath, fErr))
					}
				}
			}
		}
		if frame.GetEof() {
			sawEOF = true
			streamShaHex = strings.ToLower(strings.TrimSpace(frame.GetSha256Hex()))
			break
		}
	}
	if sErr := stream.Err(); sErr != nil {
		abortUpload()
		return failTransfer(fmt.Errorf("read source stream %s: %w", srcPath, sErr))
	}
	if !sawEOF || uploadID == "" {
		abortUpload()
		return failTransfer(fmt.Errorf("source stream %s ended unexpectedly before EOF", srcPath))
	}
	if fErr := flushBuf(); fErr != nil {
		abortUpload()
		return failTransfer(fmt.Errorf("flush final chunk to %s: %w", dstPath, fErr))
	}

	computedSha := hex.EncodeToString(hasher.Sum(nil))
	if streamShaHex != "" && streamShaHex != computedSha {
		abortUpload()
		return failTransfer(fmt.Errorf("source stream sha256 mismatch for %s: header=%s computed=%s", srcPath, streamShaHex, computedSha))
	}

	commitRes, cErr := dstCli.CommitWorkspaceBinaryUpload(dstCtx, stage2WSReq(&wfv1.CommitWorkspaceBinaryUploadRequest{
		Meta:              dstMeta,
		UploadId:          uploadID,
		ExpectedSha256Hex: computedSha,
		RoundId:           req.RoundID,
		ToolCallId:        req.ToolCallID,
		RecordHistory:     recordLocalHistory,
	}))
	if cErr != nil {
		return failTransfer(fmt.Errorf("commit upload %s: %w", dstPath, cErr))
	}
	if gotSha := strings.ToLower(strings.TrimSpace(commitRes.Msg.GetSha256Hex())); gotSha != computedSha {
		return failTransfer(fmt.Errorf("destination sha256 mismatch for %s: expected %s, got %s", dstPath, computedSha, gotSha))
	}
	ledger.finishSuccess(commitRes.Msg.GetAbsPath(), commitRes.Msg.GetSizeBytes(), computedSha)

	kind := "created"
	if dstExisted {
		kind = "modified"
	}
	dispPath := formatEndpointPath(dstEP, commitRes.Msg.GetAbsPath())
	return singleFileTransferOutcome{
		absPath:   commitRes.Msg.GetAbsPath(),
		sizeBytes: commitRes.Msg.GetSizeBytes(),
		sha256Hex: computedSha,
		change: harness.ToolFileChange{
			Path:       dispPath,
			Kind:       kind,
			MutationID: commitRes.Msg.GetMutationId(),
			NodeID:     dstEP.nodeID,
		},
	}, nil
}

func (h *Handler) transferDirectoryTree(
	ctx context.Context,
	req harness.InvokeRequest,
	srcCli, dstCli workspace_filesv1connect.WorkspaceFilesServiceClient,
	plan preparedTransferPlan,
	srcDirEntry *wfv1.WorkspaceRawEntry,
) (harness.InvokeResponse, error) {
	srcCtx, srcTarget, _ := transferNodeCtx(ctx, plan.src)
	listRes, err := srcCli.ListWorkspaceRawDir(srcCtx, stage2WSReq(&wfv1.ListWorkspaceRawDirRequest{
		Target:         srcTarget,
		ConversationId: req.ConversationID,
		Path:           srcDirEntry.GetAbsPath(),
		WorkspaceRoot:  plan.src.primaryRoot,
		WorkspaceRoots: plan.src.roots,
		ReadableDirs:   plan.src.readableDirs,
		Recursive:      true,
		MaxEntries:     50_000,
	}))
	if err != nil {
		return harness.InvokeResponse{ContentText: fmt.Sprintf("list source directory %s: %v", plan.src.nativePath, err), IsError: true}, nil
	}

	dstBase := plan.dst.nativePath
	if strings.HasSuffix(plan.dst.rawInputPath, "/") || strings.HasSuffix(plan.dst.rawInputPath, `\`) {
		dstCtx, dstTarget, _ := transferNodeCtx(ctx, plan.dst)
		if st, sErr := dstCli.StatWorkspacePath(dstCtx, stage2WSReq(&wfv1.StatWorkspacePathRequest{
			Target:         dstTarget,
			ConversationId: req.ConversationID,
			Path:           dstBase,
			WorkspaceRoot:  plan.dst.primaryRoot,
			WorkspaceRoots: plan.dst.roots,
		})); sErr == nil && st.Msg.GetExists() && st.Msg.GetEntry().GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER {
			dstBase = node.JoinPathAnyOS(dstBase, srcDirEntry.GetName())
		}
	}

	if plan.src.nodeID == plan.dst.nodeID {
		srcClean := strings.TrimRight(strings.ReplaceAll(node.CleanPathAnyOS(srcDirEntry.GetAbsPath()), `\`, "/"), "/")
		dstResolved := dstBase
		if plan.dst.primaryRoot != "" {
			dstResolved = node.JoinPathAnyOS(plan.dst.primaryRoot, dstResolved)
		}
		dstClean := strings.TrimRight(strings.ReplaceAll(node.CleanPathAnyOS(dstResolved), `\`, "/"), "/")
		if strings.EqualFold(srcClean, dstClean) || strings.HasPrefix(strings.ToLower(dstClean), strings.ToLower(srcClean)+"/") {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("cannot copy directory %q into itself (%q)", srcDirEntry.GetAbsPath(), dstBase),
				IsError:     true,
			}, nil
		}
	}

	dstBaseCheck := dstBase
	if plan.dst.primaryRoot != "" {
		dstBaseCheck = node.JoinPathAnyOS(plan.dst.primaryRoot, dstBaseCheck)
	}
	if isEndpointTargetBlockedByRO(plan.dst, dstBase) || isEndpointTargetBlockedByRO(plan.dst, dstBaseCheck) {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("harness: target path %q falls within a read-only workspace mount on machine %q; mutating tool %q is denied", dstBase, plan.dst.nodeID, transferToolName),
			IsError:     true,
		}, nil
	}

	materializeDir := func(dirPath string, mode uint32) error {
		dstCtx, _, dstMeta := transferNodeCtx(ctx, plan.dst)
		perm := mode & 0o777
		if perm == 0 {
			perm = 0o755
		}
		_, mErr := dstCli.BeginWorkspaceBinaryUpload(dstCtx, stage2WSReq(&wfv1.BeginWorkspaceBinaryUploadRequest{
			Meta:           dstMeta,
			ConversationId: req.ConversationID,
			Path:           dirPath,
			WorkspaceRoot:  plan.dst.primaryRoot,
			WorkspaceRoots: plan.dst.roots,
			ReadOnlyMount:  plan.dst.readOnly,
			Mode:           uint32(os.ModeDir) | perm,
		}))
		return mErr
	}

	entries := listRes.Msg.GetEntries()
	nonEmptyDirs := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		if entry.GetIsSymlink() && entry.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_UNSPECIFIED {
			continue
		}
		rel := entry.GetRelPath()
		for idx := strings.LastIndexByte(rel, '/'); idx > 0; idx = strings.LastIndexByte(rel[:idx], '/') {
			nonEmptyDirs[rel[:idx]] = true
		}
	}

	if len(entries) == 0 {
		if mErr := materializeDir(dstBase, srcDirEntry.GetMode()); mErr != nil {
			return harness.InvokeResponse{ContentText: fmt.Sprintf("create target directory %s: %v", dstBase, mErr), IsError: true}, nil
		}
	}

	var (
		totalFiles uint64
		totalDirs  uint64
		totalBytes uint64
		changes    []harness.ToolFileChange
		locs       []acp.ToolCallLocation
	)
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		if entry.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_UNSPECIFIED {
			// Skip broken symlinks (`WORKSPACE_ENTRY_KIND_UNSPECIFIED`).
			continue
		}
		rel := entry.GetRelPath()
		if err := node.ValidatePortableRelPath(rel); err != nil {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("unsafe relative path in source directory %s: %v", plan.src.nativePath, err),
				IsError:     true,
			}, nil
		}
		dstChild := node.JoinPathAnyOS(dstBase, rel)
		dstChildCheck := node.JoinPathAnyOS(dstBaseCheck, rel)
		if !node.IsStrictDescendantPathAnyOS(dstBaseCheck, dstChildCheck) {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("unsafe target path %q escapes destination directory %q", dstChild, dstBase),
				IsError:     true,
			}, nil
		}
		if isEndpointTargetBlockedByRO(plan.dst, dstChild) || isEndpointTargetBlockedByRO(plan.dst, dstChildCheck) {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("harness: target path %q falls within a read-only workspace mount on machine %q; mutating tool %q is denied", dstChild, plan.dst.nodeID, transferToolName),
				IsError:     true,
			}, nil
		}
		if entry.GetKind() == wfv1.WorkspaceEntryKind_WORKSPACE_ENTRY_KIND_FOLDER {
			if !nonEmptyDirs[rel] {
				if mErr := materializeDir(dstChild, entry.GetMode()); mErr != nil {
					return harness.InvokeResponse{ContentText: fmt.Sprintf("create target directory %s: %v", dstChild, mErr), IsError: true}, nil
				}
			}
			totalDirs++
			continue
		}
		out, tErr := h.streamSingleFileTransfer(ctx, req, srcCli, dstCli, plan.src, plan.dst, entry.GetAbsPath(), dstChild, false, false)
		if tErr != nil {
			return harness.InvokeResponse{ContentText: tErr.Error(), IsError: true}, nil
		}
		totalFiles++
		totalBytes += out.sizeBytes
		if len(changes) < 64 {
			changes = append(changes, out.change)
		}
		if len(locs) < 16 {
			locs = append(locs, acp.ToolCallLocation{Path: out.change.Path, Line: 1})
		}
	}

	srcDisp := formatEndpointPath(plan.src, srcDirEntry.GetAbsPath())
	dstDisp := formatEndpointPath(plan.dst, dstBase)
	note := ""
	if listRes.Msg.GetTruncated() {
		note = " (warning: directory listing truncated at 50,000 entries)"
	}
	return harness.InvokeResponse{
		ContentText: fmt.Sprintf("transferred %d file(s) (%d bytes total): %s -> %s%s", totalFiles, totalBytes, srcDisp, dstDisp, note),
		Locations:   locs,
		Changes:     changes,
	}, nil
}
