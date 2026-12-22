package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	dlv1 "vantaloom.dev/proto/gen/vantaloom/plugins/downloads/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/sdk/go/node"
)

type crossMachineLedgerHandle struct {
	handler    *Handler
	taskID     string
	direction  dlv1.TransferDirection
	peerID     string
	peerName   string
	filename   string
	srcPath    string
	destPath   string
	remoteDest string
	totalBytes int64
	startedAt  time.Time
	lastPushAt time.Time
	lastBytes  uint64
}

func (h *Handler) lookupPeerDisplayName(ctx context.Context, peerID string) string {
	if h.loomClient == nil || strings.TrimSpace(peerID) == "" {
		return peerID
	}
	lCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	res, err := h.loomClient.GetFleetSnapshot(lCtx, connect.NewRequest(&loomnetv1.GetFleetSnapshotRequest{}))
	if err != nil {
		return peerID
	}
	byID := node.IndexFleetByID(res.Msg.GetSnapshot().GetMachines(), h.selfNodeID())
	if mn := byID[node.NormalizeID(peerID)]; mn != nil && strings.TrimSpace(mn.GetName()) != "" {
		return strings.TrimSpace(mn.GetName())
	}
	return peerID
}

func (h *Handler) beginCrossMachineTransferLedger(
	ctx context.Context,
	convID string,
	srcEP, dstEP resolvedTransferEndpoint,
	srcPath, dstPath string,
	totalBytes uint64,
) *crossMachineLedgerHandle {
	if srcEP.nodeID == dstEP.nodeID || h.downloadsClient == nil || !h.hasDownloadsManager.Load() {
		return nil
	}
	dir := dlv1.TransferDirection_TRANSFER_DIRECTION_UPLOAD
	peerID := dstEP.nodeID
	localDest := ""
	remoteDest := dstPath
	if srcEP.isRemote && !dstEP.isRemote {
		dir = dlv1.TransferDirection_TRANSFER_DIRECTION_DOWNLOAD
		peerID = srcEP.nodeID
		localDest = dstPath
		remoteDest = ""
	}
	var idBytes [5]byte
	_, _ = rand.Read(idBytes[:])
	prefix := "xul-"
	if dir == dlv1.TransferDirection_TRANSFER_DIRECTION_DOWNLOAD {
		prefix = "xdl-"
	}
	taskID := prefix + hex.EncodeToString(idBytes[:])
	fname := path.Base(strings.ReplaceAll(dstPath, "\\", "/"))
	if fname == "" || fname == "." || fname == "/" {
		fname = path.Base(strings.ReplaceAll(srcPath, "\\", "/"))
	}
	lh := &crossMachineLedgerHandle{
		handler:    h,
		taskID:     taskID,
		direction:  dir,
		peerID:     peerID,
		peerName:   h.lookupPeerDisplayName(ctx, peerID),
		filename:   fname,
		srcPath:    srcPath,
		destPath:   localDest,
		remoteDest: remoteDest,
		totalBytes: int64(totalBytes),
		startedAt:  time.Now(),
		lastPushAt: time.Now(),
	}
	lh.push(dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_ACTIVE, 0, 0, "", "", convID)
	return lh
}

func (lh *crossMachineLedgerHandle) onProgress(written uint64) {
	if lh == nil {
		return
	}
	now := time.Now()
	if now.Sub(lh.lastPushAt) < 400*time.Millisecond && (written-lh.lastBytes) < 1024*1024 {
		return
	}
	elapsedSec := max(0.05, now.Sub(lh.startedAt).Seconds())
	speed := int64(float64(written) / elapsedSec)
	lh.lastPushAt = now
	lh.lastBytes = written
	lh.push(dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_ACTIVE, int64(written), speed, "", "", "")
}

func (lh *crossMachineLedgerHandle) finishSuccess(finalPath string, sizeBytes uint64, sha256Hex string) {
	if lh == nil {
		return
	}
	if lh.direction == dlv1.TransferDirection_TRANSFER_DIRECTION_DOWNLOAD {
		lh.destPath = finalPath
	} else {
		lh.remoteDest = finalPath
	}
	if sizeBytes > 0 {
		lh.totalBytes = int64(sizeBytes)
	}
	lh.push(dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_COMPLETED, int64(sizeBytes), 0, sha256Hex, "", "")
}

func (lh *crossMachineLedgerHandle) finishError(written uint64, err error) {
	if lh == nil || err == nil {
		return
	}
	lh.push(dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_FAILED, int64(written), 0, "", err.Error(), "")
}

func (lh *crossMachineLedgerHandle) push(
	st dlv1.DownloadTaskStatus,
	dlBytes int64,
	speed int64,
	sha string,
	errMsg string,
	convID string,
) {
	rCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var origin *dlv1.DownloadCallerOrigin
	if convID != "" {
		origin = &dlv1.DownloadCallerOrigin{
			CallerPluginId:   "core.harness",
			CallerPluginName: "跨机文件传输",
			ArtifactKey:      "conv:" + convID,
		}
	}
	_, _ = lh.handler.downloadsClient.RecordPeerTransfer(rCtx, connect.NewRequest(&dlv1.RecordPeerTransferRequest{
		Meta:             &commonv1.CommandMeta{TargetNodeId: "local"},
		TaskId:           lh.taskID,
		Direction:        lh.direction,
		PeerNodeId:       lh.peerID,
		PeerNodeName:     lh.peerName,
		Filename:         lh.filename,
		SourcePath:       lh.srcPath,
		DestPath:         lh.destPath,
		RemoteDestPath:   lh.remoteDest,
		TotalBytes:       lh.totalBytes,
		DownloadedBytes:  dlBytes,
		SpeedBytesPerSec: speed,
		Status:           st,
		ActualSha256:     sha,
		ErrorMessage:     errMsg,
		Origin:           origin,
	}))
}
