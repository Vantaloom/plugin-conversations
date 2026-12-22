package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/node"
)

type fakeConvReader struct {
	convs map[string]*conversationsv1.ConversationItem
}

func (f *fakeConvReader) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	c := f.convs[req.Msg.GetConversationId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{Conversation: c}), nil
}

type fakeRemoteWSServer struct {
	workspace_filesv1connect.UnimplementedWorkspaceFilesServiceHandler
	mu               sync.Mutex
	lastTargetHeader string
	lastStage2Header string
	registerCalls    int
	files            map[string][]byte
}

func (f *fakeRemoteWSServer) RegisterWorkspaceRoot(_ context.Context, _ *connect.Request[wfv1.RegisterWorkspaceRootRequest]) (*connect.Response[wfv1.RegisterWorkspaceRootResponse], error) {
	f.mu.Lock()
	f.registerCalls++
	f.mu.Unlock()
	return nil, connect.NewError(connect.CodePermissionDenied, errors.New("RegisterWorkspaceRoot MUST NEVER be called by artifacts"))
}

func (f *fakeRemoteWSServer) ReadWorkspaceBinaryStream(
	_ context.Context,
	req *connect.Request[wfv1.ReadWorkspaceBinaryStreamRequest],
	stream *connect.ServerStream[wfv1.ReadWorkspaceBinaryStreamResponse],
) error {
	f.mu.Lock()
	f.lastTargetHeader = req.Header().Get(node.HeaderTargetNode)
	f.lastStage2Header = req.Header().Get(node.HeaderHarnessStage2)
	data, ok := f.files[req.Msg.GetPath()]
	f.mu.Unlock()
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("remote file not found"))
	}
	// Verify remote path authorization against passed WorkspaceRoots / ReadableDirs.
	allowed := false
	for _, r := range append(append([]string(nil), req.Msg.GetWorkspaceRoots()...), req.Msg.GetReadableDirs()...) {
		cleanR := strings.TrimRight(r, "/")
		if cleanR != "" && strings.HasPrefix(req.Msg.GetPath(), cleanR+"/") {
			allowed = true
			break
		}
	}
	if !allowed {
		return connect.NewError(connect.CodePermissionDenied, errors.New("path outside workspace roots"))
	}
	if req.Msg.GetFailIfLarger() && req.Msg.GetMaxBytes() > 0 && uint64(len(data)) > req.Msg.GetMaxBytes() {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("file exceeds max_bytes"))
	}
	const chunk = 64 * 1024
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		eof := end == len(data)
		if err := stream.Send(&wfv1.ReadWorkspaceBinaryStreamResponse{
			Data:       data[off:end],
			Offset:     uint64(off),
			TotalBytes: uint64(len(data)),
			Eof:        eof,
		}); err != nil {
			return err
		}
	}
	return nil
}

type fakeActionGrantChecker struct {
	mu           sync.Mutex
	allow        bool
	reason       string
	allowStage2  bool
	stage2Reason string
	lastReq      *harnessv1.CheckActionGrantRequest
	lastStage2   *harnessv1.CheckActionGrantRequest
}

func (g *fakeActionGrantChecker) CheckActionGrant(_ context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if req.Header().Get(node.HeaderHarnessStage2) == "1" {
		g.lastStage2 = req.Msg
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: g.allowStage2,
			Reason:  g.stage2Reason,
		}), nil
	}
	g.lastReq = req.Msg
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
		Allowed: g.allow,
		Reason:  g.reason,
	}), nil
}

type fakeArtifactsLoomServer struct {
	loomnetv1connect.UnimplementedLoomNetServiceHandler
}

func (fakeArtifactsLoomServer) GetFleetSnapshot(_ context.Context, _ *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{
		Snapshot: &loomnetv1.LoomNetSnapshot{
			Machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "HomeBox", IsSelf: true, Online: true},
				{Id: "node-gpu-1", Name: "GPU-Cluster-1", Online: true},
			},
		},
	}), nil
}

type targetHeaderTransport struct {
	base http.RoundTripper
}

func (t targetHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if target := node.TargetNodeFrom(req.Context()); target != "" && target != node.LocalID {
		req = req.Clone(req.Context())
		req.Header.Set(node.HeaderTargetNode, target)
	}
	return t.base.RoundTrip(req)
}

func TestL96RemoteArtifactDeliveryAuthOutsideMountGateAndLargeBinaryStream(t *testing.T) {
	largeBinary := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{0x00, 0xde, 0xad, 0xbe, 0xef, 0x0d, 0x0a}, 350*1024)...) // ~2.45 MiB binary

	wsHandler := &fakeRemoteWSServer{
		files: map[string][]byte{
			"/workspace/train/out/metrics.md": []byte("# Training Metrics\r\nloss: 0.012\r\n"),
			"/workspace/train/out/plot.png":   largeBinary,
			"/etc/passwd":                     []byte("root:x:0:0:root:/root:/bin/bash\n"),
		},
	}
	mux := http.NewServeMux()
	p, h := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(wsHandler)
	mux.Handle(p, h)
	lp, lh := loomnetv1connect.NewLoomNetServiceHandler(fakeArtifactsLoomServer{})
	mux.Handle(lp, lh)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(&http.Client{
		Transport: targetHeaderTransport{base: http.DefaultTransport},
	}, srv.URL)
	loomCli := loomnetv1connect.NewLoomNetServiceClient(srv.Client(), srv.URL)

	ledger := &fakeLedger{}
	convs := &fakeConvReader{
		convs: map[string]*conversationsv1.ConversationItem{
			"conv-mounted": {
				Id:                   "conv-mounted",
				AccessibleMachineIds: []string{"node-gpu-1"},
				RemoteWorkspaces: []*commonv1.MachinePath{
					{NodeId: "node-gpu-1", Path: "/workspace/train"},
				},
			},
			"conv-unmounted": {
				Id:                   "conv-unmounted",
				AccessibleMachineIds: []string{"node-gpu-1"},
				RemoteWorkspaces:     nil, // Empty mountRoots!
			},
		},
	}
	grantGate := &fakeActionGrantChecker{
		allow:       false,
		reason:      "rejected outside-workspace delivery",
		allowStage2: true,
	}

	capSvc := Capability{
		SelfNodeID:     "node-home",
		Ledger:         ledger,
		Conversations:  convs,
		WorkspaceFiles: wsCli,
		Harness:        grantGate,
		LoomNet:        loomCli,
	}

	// 1. Unauthorized remote machine must be denied fail-closed.
	unauthArgs, _ := json.Marshal(map[string]any{"machine": "node-intruder", "path": "/etc/passwd"})
	unauthRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-1",
		ToolName:       deliverTool,
		ArgumentsJson:  string(unauthArgs),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !unauthRes.Msg.GetIsError() || !strings.Contains(unauthRes.Msg.GetContentText(), "accessible_machine_ids") {
		t.Fatalf("expected fail-closed refusal for unauthorized machine, got: %+v", unauthRes.Msg)
	}

	// 2. C-02: Authorized machine with EMPTY mountRoots requesting `/etc/passwd` MUST trigger CheckActionGrant
	// (`deliver_outside@node-gpu-1:/etc`) and be REJECTED when unapproved (and MUST fail-closed if Harness == nil)!
	passwdArgs, _ := json.Marshal(map[string]any{"machine": "node-gpu-1", "path": "/etc/passwd"})
	deniedRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-unmounted",
		RoundId:        "r-1",
		ModeId:         "acceptEdits",
		ToolName:       deliverTool,
		ArgumentsJson:  string(passwdArgs),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !deniedRes.Msg.GetIsError() {
		t.Fatalf("expected unapproved /etc/passwd delivery with empty mountRoots to be rejected, got: %s", deniedRes.Msg.GetContentText())
	}
	grantGate.mu.Lock()
	asked := grantGate.lastReq
	grantGate.mu.Unlock()
	if asked == nil || asked.GetScopeKey() != "deliver_outside@node-gpu-1:/etc" || asked.GetTargetNodeId() != "node-gpu-1" {
		t.Fatalf("unexpected CheckActionGrant request: %+v", asked)
	}

	// Also verify nil Harness fails closed on empty mountRoots!
	noGateSvc := capSvc
	noGateSvc.Harness = nil
	nilGateRes, err := noGateSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-unmounted",
		RoundId:        "r-1",
		ToolName:       deliverTool,
		ArgumentsJson:  string(passwdArgs),
	}))
	if err != nil || !nilGateRes.Msg.GetIsError() {
		t.Fatalf("expected fail-closed refusal when Harness is nil, got err=%v msg=%+v", err, nilGateRes.Msg)
	}

	// 3. C-02 + H-05: Authorized >2 MiB binary file inside mounted remote workspace streams raw unmodified bytes
	// with zero RegisterWorkspaceRoot calls, preserving exact bytes, CRLF, and title/mime overrides!
	okArgs, _ := json.Marshal(map[string]any{
		"machine":   "node-gpu-1",
		"path":      "/workspace/train/out/plot.png",
		"title":     "Loss Curve.png",
		"mime_type": "image/png",
		"summary":   "Epoch 50 loss curve",
	})
	okRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-1",
		ToolName:       deliverTool,
		ArgumentsJson:  string(okArgs),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if okRes.Msg.GetIsError() {
		t.Fatalf("remote binary deliver failed: %s", okRes.Msg.GetContentText())
	}
	wsHandler.mu.Lock()
	regCalls := wsHandler.registerCalls
	lastTarget := wsHandler.lastTargetHeader
	lastStage2 := wsHandler.lastStage2Header
	wsHandler.mu.Unlock()
	if regCalls != 0 {
		t.Fatalf("RegisterWorkspaceRoot MUST NEVER be called, got %d calls", regCalls)
	}
	if lastTarget != "node-gpu-1" || lastStage2 != "1" {
		t.Fatalf("expected target=node-gpu-1 and Stage2=1 headers, got target=%q stage2=%q", lastTarget, lastStage2)
	}
	if len(ledger.puts) != 1 {
		t.Fatalf("expected 1 PutArtifact on home ledger, got %d", len(ledger.puts))
	}
	put := ledger.puts[0]
	if put.GetSourcePath() != "machine://node-gpu-1/workspace/train/out/plot.png" {
		t.Fatalf("source_path = %q", put.GetSourcePath())
	}
	if put.GetName() != "Loss Curve.png" || put.GetMimeType() != "image/png" || put.GetSummary() != "Epoch 50 loss curve" {
		t.Fatalf("unexpected artifact metadata: name=%q mime=%q summary=%q", put.GetName(), put.GetMimeType(), put.GetSummary())
	}
	if !bytes.Equal(put.GetData(), largeBinary) {
		t.Fatalf("2.45 MiB binary corrupted: got %d bytes, want %d bytes", len(put.GetData()), len(largeBinary))
	}

	// 4. Target-node Stage-2 DENY rule on remote machine blocks delivery even inside mounted workspace!
	grantGate.mu.Lock()
	grantGate.allowStage2 = false
	grantGate.stage2Reason = "denied by remote Stage-2 rule"
	grantGate.mu.Unlock()
	stage2Denied, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-2",
		ToolName:       deliverTool,
		ArgumentsJson:  string(okArgs),
	}))
	if err != nil || !stage2Denied.Msg.GetIsError() || !strings.Contains(stage2Denied.Msg.GetContentText(), "denied by remote Stage-2 rule") {
		t.Fatalf("expected remote Stage-2 DENY policy to reject artifact delivery, got err=%v msg=%+v", err, stage2Denied.Msg)
	}

	// 5. [MEDIUM-2] Fleet display-name resolution (`machine: "GPU-Cluster-1"` and `machine://GPU-Cluster-1/...`)!
	grantGate.mu.Lock()
	grantGate.allowStage2 = true
	grantGate.mu.Unlock()
	byNameArgs, _ := json.Marshal(map[string]any{
		"path": "machine://GPU-Cluster-1/workspace/train/out/metrics.md",
	})
	byNameRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-3",
		ToolName:       deliverTool,
		ArgumentsJson:  string(byNameArgs),
	}))
	if err != nil || byNameRes.Msg.GetIsError() {
		t.Fatalf("deliver_artifact by fleet display name failed: err=%v msg=%s", err, byNameRes.Msg.GetContentText())
	}
	if gotSrc := ledger.puts[len(ledger.puts)-1].GetSourcePath(); gotSrc != "machine://node-gpu-1/workspace/train/out/metrics.md" {
		t.Fatalf("expected canonical source_path machine://node-gpu-1/..., got %q", gotSrc)
	}

	// 6. [R4 MEDIUM-2] Extensionless `title` override (`"Loss Curve"` on `plot.png` without `mime_type` override)
	// preserves source filename extension for classification (`image/png`, `ARTIFACT_KIND_IMAGE`)!
	extlessTitleArgs, _ := json.Marshal(map[string]any{
		"path":  "machine://node-gpu-1/workspace/train/out/plot.png",
		"title": "Loss Curve",
	})
	extlessRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-4",
		ToolName:       deliverTool,
		ArgumentsJson:  string(extlessTitleArgs),
	}))
	if err != nil || extlessRes.Msg.GetIsError() {
		t.Fatalf("deliver_artifact with extensionless title failed: err=%v msg=%s", err, extlessRes.Msg.GetContentText())
	}
	extlessPut := ledger.puts[len(ledger.puts)-1]
	if extlessPut.GetName() != "Loss Curve" {
		t.Fatalf("expected artifact Name=\"Loss Curve\", got %q", extlessPut.GetName())
	}
	if extlessPut.GetMimeType() != "image/png" || extlessPut.GetKind() != "image" || !strings.HasPrefix(extlessRes.Msg.GetContentText(), "[[artifact:image ") {
		t.Fatalf("[R4 MEDIUM-2] expected image/png + kind=image when title lacks extension, got mime=%q kind=%q marker=%q",
			extlessPut.GetMimeType(), extlessPut.GetKind(), extlessRes.Msg.GetContentText())
	}

	// 7. [R5 LOW-1] Dotted title (`"Q4 Metrics v2.0"` on `metrics.md`) falls back to `sourceName` because `".0"` is not
	// a known artifact extension, preserving `text/markdown` (`kind: "report"`)!
	dottedArgs, _ := json.Marshal(map[string]any{
		"path":  "machine://node-gpu-1/workspace/train/out/metrics.md",
		"title": "Q4 Metrics v2.0",
	})
	dottedRes, err := capSvc.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-mounted",
		RoundId:        "r-5",
		ToolName:       deliverTool,
		ArgumentsJson:  string(dottedArgs),
	}))
	if err != nil || dottedRes.Msg.GetIsError() {
		t.Fatalf("deliver_artifact with dotted title failed: err=%v msg=%s", err, dottedRes.Msg.GetContentText())
	}
	dottedPut := ledger.puts[len(ledger.puts)-1]
	if dottedPut.GetName() != "Q4 Metrics v2.0" || dottedPut.GetMimeType() != "text/markdown" || dottedPut.GetKind() != "report" {
		t.Fatalf("[R5 LOW-1] expected dotted title to preserve text/markdown + kind=report, got name=%q mime=%q kind=%q",
			dottedPut.GetName(), dottedPut.GetMimeType(), dottedPut.GetKind())
	}
}
