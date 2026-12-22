package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/plugin"
)

type r1MemWFServer struct {
	workspace_filesv1connect.UnimplementedWorkspaceFilesServiceHandler
	mu      sync.Mutex
	files   map[string][]byte
	uploads map[string]struct {
		path string
		buf  []byte
	}
}

func newR1MemWFServer() *r1MemWFServer {
	return &r1MemWFServer{
		files: map[string][]byte{},
		uploads: map[string]struct {
			path string
			buf  []byte
		}{},
	}
}

func (m *r1MemWFServer) StatWorkspacePath(_ context.Context, req *connect.Request[wfv1.StatWorkspacePathRequest]) (*connect.Response[wfv1.StatWorkspacePathResponse], error) {
	m.mu.Lock()
	b, ok := m.files[req.Msg.GetPath()]
	m.mu.Unlock()
	if !ok {
		return connect.NewResponse(&wfv1.StatWorkspacePathResponse{Exists: false}), nil
	}
	return connect.NewResponse(&wfv1.StatWorkspacePathResponse{
		Exists: true,
		Entry:  &wfv1.WorkspaceRawEntry{Name: req.Msg.GetPath(), AbsPath: req.Msg.GetPath(), SizeBytes: uint64(len(b))},
	}), nil
}

func (m *r1MemWFServer) BeginWorkspaceBinaryUpload(_ context.Context, req *connect.Request[wfv1.BeginWorkspaceBinaryUploadRequest]) (*connect.Response[wfv1.BeginWorkspaceBinaryUploadResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := "up-mem-1"
	m.uploads[id] = struct {
		path string
		buf  []byte
	}{path: req.Msg.GetPath()}
	return connect.NewResponse(&wfv1.BeginWorkspaceBinaryUploadResponse{UploadId: id, AbsPath: req.Msg.GetPath()}), nil
}

func (m *r1MemWFServer) UploadWorkspaceBinaryChunk(_ context.Context, req *connect.Request[wfv1.UploadWorkspaceBinaryChunkRequest]) (*connect.Response[wfv1.UploadWorkspaceBinaryChunkResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.uploads[req.Msg.GetUploadId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("missing upload"))
	}
	end := int(req.Msg.GetOffset()) + len(req.Msg.GetData())
	if end > len(u.buf) {
		grown := make([]byte, end)
		copy(grown, u.buf)
		u.buf = grown
	}
	copy(u.buf[req.Msg.GetOffset():], req.Msg.GetData())
	m.uploads[req.Msg.GetUploadId()] = u
	return connect.NewResponse(&wfv1.UploadWorkspaceBinaryChunkResponse{WrittenBytes: uint64(len(req.Msg.GetData()))}), nil
}

func (m *r1MemWFServer) CommitWorkspaceBinaryUpload(_ context.Context, req *connect.Request[wfv1.CommitWorkspaceBinaryUploadRequest]) (*connect.Response[wfv1.CommitWorkspaceBinaryUploadResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.uploads[req.Msg.GetUploadId()]
	delete(m.uploads, req.Msg.GetUploadId())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("missing upload"))
	}
	sum := sha256.Sum256(u.buf)
	sha := hex.EncodeToString(sum[:])
	if exp := req.Msg.GetExpectedSha256Hex(); exp != "" && exp != sha {
		return nil, connect.NewError(connect.CodeDataLoss, errors.New("sha256 mismatch"))
	}
	m.files[u.path] = u.buf
	return connect.NewResponse(&wfv1.CommitWorkspaceBinaryUploadResponse{
		AbsPath:    u.path,
		SizeBytes:  uint64(len(u.buf)),
		Sha256Hex:  sha,
		MutationId: "mut-bin-1",
	}), nil
}

func (m *r1MemWFServer) ReadWorkspaceBinaryStream(_ context.Context, req *connect.Request[wfv1.ReadWorkspaceBinaryStreamRequest], stream *connect.ServerStream[wfv1.ReadWorkspaceBinaryStreamResponse]) error {
	m.mu.Lock()
	b, ok := m.files[req.Msg.GetPath()]
	m.mu.Unlock()
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	const chunk = 64 * 1024
	for off := 0; off < len(b); off += chunk {
		end := min(off+chunk, len(b))
		if err := stream.Send(&wfv1.ReadWorkspaceBinaryStreamResponse{
			AbsPath:    req.Msg.GetPath(),
			TotalBytes: uint64(len(b)),
			Offset:     uint64(off),
			Data:       b[off:end],
			Eof:        end == len(b),
		}); err != nil {
			return err
		}
	}
	return nil
}

type r1CatalogHarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
}

func (s *r1CatalogHarnessStub) ListCapabilityTools(_ context.Context, _ *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	ro := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	rw := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{
		StaticSystemContract: "vantaloom-contract",
		PrefixSha256:         strings.Repeat("b", 64),
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_read_file", RiskLevel: ro, ReadOnly: true},
			{Name: "vantaloom_write_file", RiskLevel: rw},
			{Name: "vantaloom_edit_file", RiskLevel: rw},
			{Name: "vantaloom_grep", RiskLevel: ro, ReadOnly: true},
			{Name: "vantaloom_transfer_file", RiskLevel: rw, AlwaysLoad: true},
			{Name: "vantaloom_whoami", RiskLevel: ro, ReadOnly: true, CrossAgent: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_read", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_search", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_write", RiskLevel: rw, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_edit", RiskLevel: rw, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
		},
	}), nil
}

func (s *r1CatalogHarnessStub) CheckActionGrant(_ context.Context, _ *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

func TestL96R1NativeScopingZeroSingleMachineRPCsSSEAndWokenRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var getConvCalls atomic.Int32
	convNode := newL96MiniConvNode("node-home")
	_, convHTTP := conversationsv1connect.NewConversationsServiceHandler(convNode)
	convSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetConversation") {
			getConvCalls.Add(1)
		}
		convHTTP.ServeHTTP(w, r)
	}))
	defer convSrv.Close()
	convCli := conversationsv1connect.NewConversationsServiceClient(convSrv.Client(), convSrv.URL)

	hMux := http.NewServeMux()
	hPath, hHTTP := harnessv1connect.NewHarnessServiceHandler(&r1CatalogHarnessStub{})
	hMux.Handle(hPath, hHTTP)
	hSrv := httptest.NewServer(hMux)
	defer hSrv.Close()
	harnessCli := harnessv1connect.NewHarnessServiceClient(hSrv.Client(), hSrv.URL)

	lMux := http.NewServeMux()
	lPath, lHTTP := loomnetv1connect.NewLoomNetServiceHandler(&l96LoomStub{})
	lMux.Handle(lPath, lHTTP)
	lSrv := httptest.NewServer(lMux)
	defer lSrv.Close()
	loomCli := loomnetv1connect.NewLoomNetServiceClient(lSrv.Client(), lSrv.URL)

	wsDir := t.TempDir()
	wfMux := http.NewServeMux()
	wfPath, wfHTTP := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(newR1MemWFServer())
	wfMux.Handle(wfPath, wfHTTP)
	wfSrv := httptest.NewServer(wfMux)
	defer wfSrv.Close()
	wfCli := workspace_filesv1connect.NewWorkspaceFilesServiceClient(wfSrv.Client(), wfSrv.URL)

	host, err := NewHandler(t.TempDir(), Options{
		Env:               plugin.RuntimeEnv{NodeID: "node-home"},
		ConvClient:        convCli,
		HarnessClient:     harnessCli,
		LoomNetClient:     loomCli,
		WorkspaceFiles:    wfCli,
		WorkspaceFilesRaw: wfCli,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	host.toolSwitchMu.Lock()
	for _, cid := range []string{"conv-vtl", "conv-pi", "conv-single", "conv-revoke", "conv-fs"} {
		host.toolSwitches[cid] = &cachedToolSwitches{disabled: map[string]bool{}}
	}
	host.toolSwitchMu.Unlock()

	invoker := &harnessMCPInvoker{host: host}

	// 1. C-05: Vantaloom Agent (`mountScope{}`) NEVER gets duplicate `vantaloom_remote_*` tools AND its tool-list
	// fingerprint (`B1` KV-cache) does NOT change when remote machines are toggled mid-session!
	acpVtl, _, _, unbindVtl, _ := host.mcpBridge.BindSession("conv-vtl", "node-home")
	defer unbindVtl()
	vtlScope0 := mountScope{hasRemoteMachines: false}
	host.setMountScope(acpVtl.ServerID, vtlScope0)
	host.setConvRemoteScope("conv-vtl", nil, nil)
	view0, err := host.refreshMCPView(ctx, "conv-vtl", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if err != nil {
		t.Fatal(err)
	}
	vtlSess := &managedACPSession{
		host:           host,
		conversationID: "conv-vtl",
		mcpServerID:    acpVtl.ServerID,
		mountScope:     vtlScope0,
		loadedToolsFP:  view0.effectiveFingerprint(vtlScope0),
	}

	vtlSess.updateRemoteScope([]string{"node-gpu-1"}, nil)
	view1, err := host.refreshMCPView(ctx, "conv-vtl", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if err != nil {
		t.Fatal(err)
	}
	if vtlSess.needsRespawnForTools(view1) || view0.effectiveFingerprint(vtlSess.mountScope) != view1.effectiveFingerprint(vtlSess.mountScope) {
		t.Fatalf("Vantaloom Agent B1 fingerprint busted on machine toggle: fp0=%q fp1=%q",
			view0.effectiveFingerprint(vtlScope0), view1.effectiveFingerprint(vtlSess.mountScope))
	}
	vtlTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpVtl.ServerID, ConversationID: "conv-vtl"})
	if err != nil {
		t.Fatal(err)
	}
	var vtlToolNames []string
	for _, ts := range vtlTools {
		vtlToolNames = append(vtlToolNames, ts.Name)
		if strings.HasPrefix(ts.Name, "vantaloom_remote_") {
			t.Fatalf("Vantaloom Agent MUST NEVER be offered duplicate tool %s", ts.Name)
		}
	}
	if !slices.Contains(vtlToolNames, "vantaloom_transfer_file") {
		t.Fatalf("Vantaloom Agent must always offer vantaloom_transfer_file, got %v", vtlToolNames)
	}

	// 2. C-05 + H-08 + H-11: External native-preserving agent (`crossAgentOnly: true`) gets 0 remote tools when
	// single-machine, receives `notifications/tools/list_changed` over MCP SSE when a remote machine is added,
	// and then lists `vantaloom_remote_{read,search,write,edit}` + `vantaloom_transfer_file`!
	acpPi, httpPi, _, unbindPi, _ := host.mcpBridge.BindSession("conv-pi", "node-home")
	defer unbindPi()
	piScope0 := mountScope{crossAgentOnly: true, hasRemoteMachines: false}
	host.setMountScope(acpPi.ServerID, piScope0)
	piSingleTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpPi.ServerID, ConversationID: "conv-pi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ts := range piSingleTools {
		if strings.HasPrefix(ts.Name, "vantaloom_remote_") || ts.Name == "vantaloom_transfer_file" {
			t.Fatalf("single-machine pi mount must NOT offer %s", ts.Name)
		}
	}

	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, httpPi.URL, nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseReq.Header.Set(httpPi.Headers[0].Name, httpPi.Headers[0].Value)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("MCP SSE GET failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authenticated SSE GET, got %d", sseResp.StatusCode)
	}

	sseLines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			sseLines <- sc.Text()
		}
	}()

	piSess := &managedACPSession{
		host:           host,
		conversationID: "conv-pi",
		mcpServerID:    acpPi.ServerID,
		mountScope:     piScope0,
	}
	piSess.updateRemoteScope([]string{"node-gpu-1"}, nil)

	sawListChanged := false
	sseDeadline := time.After(2 * time.Second)
	for !sawListChanged {
		select {
		case line := <-sseLines:
			if strings.Contains(line, `"notifications/tools/list_changed"`) {
				sawListChanged = true
			}
		case <-sseDeadline:
			t.Fatal("timed out waiting for MCP SSE notifications/tools/list_changed")
		}
	}

	piMultiTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpPi.ServerID, ConversationID: "conv-pi"})
	if err != nil {
		t.Fatal(err)
	}
	var piNames []string
	for _, ts := range piMultiTools {
		piNames = append(piNames, ts.Name)
	}
	for _, want := range []string{"vantaloom_remote_read", "vantaloom_remote_search", "vantaloom_remote_write", "vantaloom_remote_edit", "vantaloom_transfer_file"} {
		if !slices.Contains(piNames, want) {
			t.Fatalf("multi-machine pi mount missing %s in %v", want, piNames)
		}
	}

	officialSess := &managedACPSession{
		host:               host,
		conversationID:     "conv-pi",
		trackMode:          acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION,
		accessibleMachines: []string{"node-gpu-1"},
	}
	if offTxt, oErr := officialSess.turnContextText(ctx, "hello"); oErr != nil || strings.Contains(offTxt, "<vantaloom_machines>") {
		t.Fatalf("Official Subscription prompt was polluted with <vantaloom_machines>: err=%v txt=%q", oErr, offTxt)
	}

	// 3. H-09: Single-machine turns cache `convRemoteScope{loaded: true}` and make 0 `GetConversation` HTTP RPCs!
	host.setConvRemoteScope("conv-single", nil, nil)
	getConvCalls.Store(0)
	singleSess := &managedACPSession{
		host:           host,
		conversationID: "conv-single",
		trackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}
	for range 3 {
		if txt, tErr := singleSess.turnContextText(ctx, "hi"); tErr != nil || txt != "" {
			t.Fatalf("unexpected single-machine turn context: err=%v txt=%q", tErr, txt)
		}
	}
	if gotCalls := getConvCalls.Load(); gotCalls != 0 {
		t.Fatalf("expected 0 GetConversation RPCs on single-machine turns, got %d", gotCalls)
	}

	// 4. H-14: Immediate machine revocation on woken turns (`afterTurnSettled` clears `lastReq` machines & replaces from record)!
	_, _ = convCli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-revoke",
		Title:                "Revoke Test",
		Runtime:              "vantaloom",
		AccessibleMachineIds: []string{"node-gpu-1"},
	}))
	host.afterTurnSettled("conv-revoke", &acphostv1.StartTurnRequest{
		ConversationId:       "conv-revoke",
		RuntimeId:            "vantaloom",
		AccessibleMachineIds: []string{"node-gpu-1"},
		RemoteWorkspaces:     []*commonv1.MachinePath{{NodeId: "node-gpu-1", Path: "/workspace"}},
	})
	host.inbox.mu.Lock()
	savedLast := host.inbox.lastReq["conv-revoke"]
	host.inbox.mu.Unlock()
	if len(savedLast.GetAccessibleMachineIds()) != 0 || len(savedLast.GetRemoteWorkspaces()) != 0 {
		t.Fatalf("lastReq retained stale machine grants: %+v", savedLast)
	}
	revSess := &managedACPSession{
		host:               host,
		conversationID:     "conv-revoke",
		trackMode:          acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
		accessibleMachines: []string{"node-gpu-1"},
	}
	host.setConvRemoteScope("conv-revoke", []string{"node-gpu-1"}, nil)
	if txt, _ := revSess.turnContextText(ctx, "turn 1"); !strings.Contains(txt, "node-gpu-1") {
		t.Fatalf("expected initial machine block, got %q", txt)
	}
	convNode.mu.Lock()
	convNode.convs["conv-revoke"].AccessibleMachineIds = nil
	convNode.convs["conv-revoke"].RemoteWorkspaces = nil
	convNode.mu.Unlock()
	revScope := host.authoritativeRemoteScope(ctx, "conv-revoke")
	revSess.updateRemoteScope(revScope.accessibleMachines, revScope.remoteMounts)
	if txt, _ := revSess.turnContextText(ctx, "woken turn"); !strings.Contains(txt, "Remote machine access was removed") {
		t.Fatalf("expected revocation notice on woken turn, got %q", txt)
	}

	// 5. C-01 / H-01: `/vtl/v1/fs/{write,read}` streams >120 KiB binary intact and projects ONE clean write event (0 pre-read cards)!
	_, _ = convCli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: "conv-fs",
		Title:          "Loopback FS",
		Runtime:        "vantaloom",
		WorkspaceRoots: []string{wsDir},
	}))
	sentFS, err := convCli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-fs",
		Text:           "write binary",
	}))
	if err != nil {
		t.Fatal(err)
	}
	host.sessMu.Lock()
	host.convRoots["conv-fs"] = []string{wsDir}
	host.sessMu.Unlock()

	_, httpFS, _, unbindFS, _ := host.mcpBridge.BindSession("conv-fs", "node-home")
	defer unbindFS()
	tokenHeader := httpFS.Headers[0].Value
	baseURL := host.mcpBridge.BaseURL()

	binData := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{0x00, 0xfe, 0x0d, 0x0a}, 31000)...)
	sum := sha256.Sum256(binData)
	wantSha := hex.EncodeToString(sum[:])

	metaJSON, _ := json.Marshal(acp.VtlFSWriteMeta{Path: "out/hero.png", Mode: 0o755, ExpectedSHA256Hex: wantSha})
	wReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/vtl/v1/fs/write", bytes.NewReader(binData))
	wReq.Header.Set("Authorization", tokenHeader)
	wReq.Header.Set(acp.HeaderVtlFSMetaB64, base64.StdEncoding.EncodeToString(metaJSON))
	wResp, err := http.DefaultClient.Do(wReq)
	if err != nil {
		t.Fatal(err)
	}
	defer wResp.Body.Close()
	if wResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(wResp.Body)
		t.Fatalf("loopback fs/write HTTP %d: %s", wResp.StatusCode, string(body))
	}

	rBody, _ := json.Marshal(acp.VtlFSReadRequest{Path: "out/hero.png"})
	rReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/vtl/v1/fs/read", bytes.NewReader(rBody))
	rReq.Header.Set("Authorization", tokenHeader)
	rResp, err := http.DefaultClient.Do(rReq)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, _ := io.ReadAll(rResp.Body)
	_ = rResp.Body.Close()
	if !bytes.Equal(gotBytes, binData) {
		t.Fatalf("loopback fs/read binary mismatch: got %d bytes, want %d bytes", len(gotBytes), len(binData))
	}

	evsRes, err := convCli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "conv-fs",
		RoundId:        sentFS.Msg.GetRound().GetRoundId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(evsRes.Msg.GetEvents()) != 1 || evsRes.Msg.GetEvents()[0].GetStatus() != "done" || evsRes.Msg.GetEvents()[0].GetKind() != "change" {
		t.Fatalf("expected exactly 1 done write event (0 pre-read error cards), got: %+v", evsRes.Msg.GetEvents())
	}
}
