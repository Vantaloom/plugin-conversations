package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	dlv1 "vantaloom.dev/proto/gen/vantaloom/plugins/downloads/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/downloads/v1/downloadsv1connect"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/plugin"
)

type recordingDownloadsStub struct {
	downloadsv1connect.UnimplementedDownloadsServiceHandler
	mu      sync.Mutex
	records []*dlv1.RecordPeerTransferRequest
}

func (r *recordingDownloadsStub) RecordPeerTransfer(
	_ context.Context,
	req *connect.Request[dlv1.RecordPeerTransferRequest],
) (*connect.Response[dlv1.RecordPeerTransferResponse], error) {
	r.mu.Lock()
	r.records = append(r.records, req.Msg.CloneVT())
	r.mu.Unlock()
	return connect.NewResponse(&dlv1.RecordPeerTransferResponse{
		Task: &dlv1.DownloadTask{
			Id:     req.Msg.GetTaskId(),
			Status: req.Msg.GetStatus(),
		},
	}), nil
}

type l99TransferConvStub struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	homeDir, remoteDir string
}

func (c *l99TransferConvStub) GetConversation(
	_ context.Context,
	req *connect.Request[convv1.GetConversationRequest],
) (*connect.Response[convv1.GetConversationResponse], error) {
	return connect.NewResponse(&convv1.GetConversationResponse{
		Conversation: &convv1.ConversationItem{
			Id:                   req.Msg.GetConversationId(),
			NodeId:               "node-home",
			WorkspaceRoots:       []string{c.homeDir},
			AccessibleMachineIds: []string{"node-gpu"},
			RemoteWorkspaces: []*commonv1.MachinePath{
				{NodeId: "node-gpu", Path: c.remoteDir},
			},
		},
	}), nil
}

type l99TransferLoomStub struct {
	loomnetv1connect.UnimplementedLoomNetServiceHandler
}

func (l99TransferLoomStub) GetFleetSnapshot(
	_ context.Context,
	_ *connect.Request[loomnetv1.GetFleetSnapshotRequest],
) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{
		Snapshot: &loomnetv1.LoomNetSnapshot{
			Machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "HomeWorkstation", IsSelf: true, Online: true},
				{Id: "node-gpu", Name: "RemoteGPUBox", Online: true},
			},
		},
	}), nil
}

type allowStage2HarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
}

func (allowStage2HarnessStub) CheckActionGrant(
	_ context.Context,
	_ *connect.Request[harnessv1.CheckActionGrantRequest],
) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

func TestL99CrossMachineTransferSyncsDownloadsLedger(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	remoteDir := t.TempDir()

	payload := []byte("cross-machine-binary-payload-vantaloom-l99")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	srcLocalFile := filepath.Join(homeDir, "artifact.bin")
	if err := os.WriteFile(srcLocalFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	wfStub := newDiskBackedWFStub()
	dlStub := &recordingDownloadsStub{}
	mux := http.NewServeMux()
	p1, h1 := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(wfStub)
	p2, h2 := downloadsv1connect.NewDownloadsServiceHandler(dlStub)
	p3, h3 := conversationsv1connect.NewConversationsServiceHandler(&l99TransferConvStub{homeDir: homeDir, remoteDir: remoteDir})
	p4, h4 := loomnetv1connect.NewLoomNetServiceHandler(l99TransferLoomStub{})
	p5, h5 := harnessv1connect.NewHarnessServiceHandler(allowStage2HarnessStub{})
	mux.Handle(p1, h1)
	mux.Handle(p2, h2)
	mux.Handle(p3, h3)
	mux.Handle(p4, h4)
	mux.Handle(p5, h5)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wfCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(srv.Client(), srv.URL)
	h, err := NewHandler(t.TempDir(), Options{
		Env:                  plugin.RuntimeEnv{NodeID: "node-home"},
		ConversationsClient:  conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		LoomNetClient:        loomnetv1connect.NewLoomNetServiceClient(srv.Client(), srv.URL),
		WorkspaceFilesClient: wfCli,
		RemoteWorkspaceFilesClient: func(string) workspace_filesv1connect.WorkspaceFilesServiceClient {
			return wfCli
		},
		RemoteHarnessClient: func(string) harnessv1connect.HarnessServiceClient {
			return harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL)
		},
		DownloadsClient: downloadsv1connect.NewDownloadsServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Local -> Local transfer must NOT pollute `builtin.downloads` peer-transfer ledger.
	localArgs, _ := json.Marshal(map[string]any{
		"source_path": "artifact.bin",
		"target_path": "local-copy.bin",
	})
	resLocal, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-xfer",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ArgumentsJson:  string(localArgs),
		PreAuthorized:  true,
	}))
	if err != nil || resLocal.Msg.GetIsError() {
		t.Fatalf("local transfer failed: err=%v msg=%s", err, resLocal.Msg.GetContentText())
	}
	dlStub.mu.Lock()
	if len(dlStub.records) != 0 {
		t.Fatalf("expected 0 peer transfer ledger entries for local->local copy, got %d", len(dlStub.records))
	}
	dlStub.mu.Unlock()

	// 2. Local -> Remote upload records ACTIVE -> COMPLETED (UPLOAD, RemoteGPUBox, exact SHA-256).
	upArgs, _ := json.Marshal(map[string]any{
		"source_path":    "artifact.bin",
		"target_machine": "node-gpu",
		"target_path":    "uploaded.bin",
	})
	resUp, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-xfer",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ArgumentsJson:  string(upArgs),
		PreAuthorized:  true,
	}))
	if err != nil || resUp.Msg.GetIsError() {
		t.Fatalf("upload transfer failed: err=%v msg=%s", err, resUp.Msg.GetContentText())
	}

	dlStub.mu.Lock()
	recs := append([]*dlv1.RecordPeerTransferRequest(nil), dlStub.records...)
	dlStub.records = nil
	dlStub.mu.Unlock()
	if len(recs) < 2 {
		t.Fatalf("expected start + completion RecordPeerTransfer calls, got %d", len(recs))
	}
	lastUp := recs[len(recs)-1]
	if lastUp.GetDirection() != dlv1.TransferDirection_TRANSFER_DIRECTION_UPLOAD ||
		lastUp.GetPeerNodeId() != "node-gpu" ||
		lastUp.GetPeerNodeName() != "RemoteGPUBox" ||
		lastUp.GetStatus() != dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_COMPLETED ||
		lastUp.GetActualSha256() != wantSHA ||
		lastUp.GetDownloadedBytes() != int64(len(payload)) {
		t.Fatalf("unexpected upload ledger completion entry: %+v", lastUp)
	}

	// 3. Remote -> Local download records ACTIVE -> COMPLETED (DOWNLOAD).
	downArgs, _ := json.Marshal(map[string]any{
		"source_machine": "node-gpu",
		"source_path":    "uploaded.bin",
		"target_path":    "pulled-back.bin",
	})
	resDown, err := h.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-xfer",
		WorkspaceRoot:  homeDir,
		WorkspaceRoots: []string{homeDir},
		ToolName:       transferToolName,
		ArgumentsJson:  string(downArgs),
		PreAuthorized:  true,
	}))
	if err != nil || resDown.Msg.GetIsError() {
		t.Fatalf("download transfer failed: err=%v msg=%s", err, resDown.Msg.GetContentText())
	}
	dlStub.mu.Lock()
	downRecs := append([]*dlv1.RecordPeerTransferRequest(nil), dlStub.records...)
	dlStub.mu.Unlock()
	if len(downRecs) < 2 {
		t.Fatalf("expected start + completion RecordPeerTransfer calls for download, got %d", len(downRecs))
	}
	lastDown := downRecs[len(downRecs)-1]
	if lastDown.GetDirection() != dlv1.TransferDirection_TRANSFER_DIRECTION_DOWNLOAD ||
		lastDown.GetPeerNodeId() != "node-gpu" ||
		lastDown.GetStatus() != dlv1.DownloadTaskStatus_DOWNLOAD_TASK_STATUS_COMPLETED ||
		lastDown.GetActualSha256() != wantSHA {
		t.Fatalf("unexpected download ledger completion entry: %+v", lastDown)
	}
}
