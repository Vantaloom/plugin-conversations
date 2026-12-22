package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

type r3ReadDenyHarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
	mu           sync.Mutex
	stage1Calls  int
	grantScopes  []string
	grantDetails []string
	lastCallPre  bool
	lastCallStg2 string
	lastCallTool string
}

func (s *r3ReadDenyHarnessStub) CheckActionGrant(_ context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	s.mu.Lock()
	s.stage1Calls++
	s.grantScopes = append(s.grantScopes, req.Msg.GetScopeKey())
	s.grantDetails = append(s.grantDetails, req.Msg.GetDetail())
	s.mu.Unlock()
	if strings.Contains(req.Msg.GetDetail(), ".env") {
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: false,
			Reason:  "denied reading .env by home-node Stage-1 policy",
		}), nil
	}
	if req.Msg.GetScopeKey() == "vantaloom_glob" && strings.Contains(req.Msg.GetDetail(), "secret-dir") {
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: false,
			Reason:  "denied listing secret-dir by vantaloom_glob policy",
		}), nil
	}
	if req.Msg.GetScopeKey() == "vantaloom_write_file" && strings.Contains(req.Msg.GetDetail(), "forbidden.txt") {
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: false,
			Reason:  "denied writing forbidden.txt by vantaloom_write_file policy",
		}), nil
	}
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

func (s *r3ReadDenyHarnessStub) CallCapabilityTool(_ context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	s.mu.Lock()
	s.lastCallPre = req.Msg.GetPreAuthorized()
	s.lastCallStg2 = req.Header().Get(node.HeaderHarnessStage2)
	s.lastCallTool = req.Msg.GetToolName()
	s.mu.Unlock()
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{ContentText: "line1\nline2\n"}), nil
}

type r3SubagentLoomStub struct {
	loomnetv1connect.UnimplementedLoomNetServiceHandler
}

func (r3SubagentLoomStub) GetFleetSnapshot(_ context.Context, _ *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{
		Snapshot: &loomnetv1.LoomNetSnapshot{
			Machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "Home", IsSelf: true, Online: true},
				{Id: "node-ro", Name: "CorpusRO", Online: true},
				{Id: "node-gpu", Name: "GPUBox", Online: true},
			},
		},
	}), nil
}

func TestL96R3SubagentReadOnlyGuardDisplayNameFoldersAndVtlLocalReadPolicy(t *testing.T) {
	ctx := context.Background()

	hStub := &r3ReadDenyHarnessStub{}
	wfMem := newR1MemWFServer()
	wfMem.files[".env"] = []byte("SECRET=top")
	wfMem.files["readme.txt"] = []byte("public")

	mux := http.NewServeMux()
	p1, h1 := harnessv1connect.NewHarnessServiceHandler(hStub)
	p2, h2 := loomnetv1connect.NewLoomNetServiceHandler(r3SubagentLoomStub{})
	p3, h3 := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(wfMem)
	mux.Handle(p1, h1)
	mux.Handle(p2, h2)
	mux.Handle(p3, h3)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	host, err := NewHandler(t.TempDir(), Options{
		Env:               plugin.RuntimeEnv{NodeID: "node-home"},
		HarnessClient:     harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		LoomNetClient:     loomnetv1connect.NewLoomNetServiceClient(srv.Client(), srv.URL),
		WorkspaceFilesRaw: workspace_filesv1connect.NewWorkspaceFilesServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	host.toolSwitchMu.Lock()
	host.toolSwitches["conv-r3"] = &cachedToolSwitches{disabled: map[string]bool{}}
	host.toolSwitchMu.Unlock()
	host.sessMu.Lock()
	host.convRoots["conv-r3"] = []string{"/ws"}
	host.sessMu.Unlock()

	parent := &conversationsv1.ConversationItem{
		Id:                   "conv-parent",
		AccessibleMachineIds: []string{"node-gpu"}, // `node-ro` is NOT in AccessibleMachineIds!
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-ro", Path: "/mnt/ro-data", ReadOnly: true},
			{NodeId: "node-gpu", Path: "/srv/gpu-rw", ReadOnly: false},
			{NodeId: "node-gpu", Path: "/mnt/gpu-ro", ReadOnly: true},
		},
	}

	// 1. [HIGH-1] Spawning a sub-agent onto `node-ro` (only mounted ReadOnly: true) MUST be refused!
	if _, _, _, rErr := host.authorizeSubagentMachineAndFolders(ctx, parent, subagentSpec{machine: "CorpusRO"}); rErr == nil || !strings.Contains(rErr.Error(), "read-only") {
		t.Fatalf("SECURITY [HIGH-1]: expected spawn_subagent on read-only machine to be denied, got %v", rErr)
	}

	// 2. [HIGH-1] Defaulting folders on `node-gpu` excludes `/mnt/gpu-ro` (`ReadOnly: true`) and excludes `node-ro` from `childAccessible`!
	tNode, roots, childAcc, err := host.authorizeSubagentMachineAndFolders(ctx, parent, subagentSpec{machine: "GPUBox"})
	if err != nil {
		t.Fatalf("authorizeSubagentMachineAndFolders on GPUBox failed: %v", err)
	}
	if tNode != "node-gpu" || !slices.Equal(roots, []string{"/srv/gpu-rw"}) {
		t.Fatalf("expected target=node-gpu and only writable root [/srv/gpu-rw], got target=%q roots=%v", tNode, roots)
	}
	if slices.Contains(childAcc, "node-ro") {
		t.Fatalf("SECURITY [HIGH-1]: childAccessible escalated read-only node-ro: %v", childAcc)
	}

	// 3. [HIGH-1 + R5 HIGH-2] Explicit `folders: ["machine://GPUBox/srv/gpu-rw"]` resolves cleanly, whereas passing a
	// `ReadOnly: true` mount (`/mnt/gpu-ro`) or escaping writable mounts when `AccessibleMachineIds` is scoped MUST be refused!
	_, namedRoots, _, err := host.authorizeSubagentMachineAndFolders(ctx, parent, subagentSpec{
		machine: "node-gpu",
		folders: []string{"machine://GPUBox/srv/gpu-rw"},
	})
	if err != nil || !slices.Equal(namedRoots, []string{"/srv/gpu-rw"}) {
		t.Fatalf("expected machine://GPUBox/... display name folder to resolve cleanly, got err=%v roots=%v", err, namedRoots)
	}
	if _, _, _, roDirErr := host.authorizeSubagentMachineAndFolders(ctx, parent, subagentSpec{
		machine: "node-gpu",
		folders: []string{"/mnt/gpu-ro/sub"},
	}); roDirErr == nil || !strings.Contains(roDirErr.Error(), "read-only") {
		t.Fatalf("SECURITY [R5 HIGH-2]: expected spawn_subagent with explicit read-only folder on mixed machine to fail, got %v", roDirErr)
	}
	scopedParent := &conversationsv1.ConversationItem{
		Id: "conv-scoped-mounts",
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-gpu", Path: "/srv/gpu-rw", ReadOnly: false},
			{NodeId: "node-gpu", Path: "/mnt/gpu-ro", ReadOnly: true},
		},
	}
	if _, _, _, escErr := host.authorizeSubagentMachineAndFolders(ctx, scopedParent, subagentSpec{
		machine: "node-gpu",
		folders: []string{"/etc"},
	}); escErr == nil || !strings.Contains(escErr.Error(), "outside writable mounted workspaces") {
		t.Fatalf("SECURITY [R5 HIGH-2]: expected spawn_subagent escaping writable mounts without full machine grant to fail, got %v", escErr)
	}

	// [R7 HIGH-3] Folder-scoped writable mounts MUST NOT escalate into whole-machine `childAccessible`, third-machine
	// `RemoteWorkspaces` (including `ReadOnly: true`) MUST carry over on remote sub-agents, and spawning onto a target
	// root that encloses a nested `ReadOnly: true` sub-mount MUST be refused!
	scopedMultiParent := &conversationsv1.ConversationItem{
		Id:                   "conv-r7-sub",
		AccessibleMachineIds: []string{"node-gpu"},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-gpu", Path: "/srv/gpu-rw", ReadOnly: false},
			{NodeId: "node-gpu", Path: "/srv/gpu-rw/ro-nested", ReadOnly: true},
			{NodeId: "node-ro", Path: "/mnt/ro- third", ReadOnly: true},
		},
	}
	if _, _, _, encErr := host.authorizeSubagentMachineAndFolders(ctx, scopedMultiParent, subagentSpec{machine: "node-gpu"}); encErr == nil || !strings.Contains(encErr.Error(), "encloses read-only sub-mount") {
		t.Fatalf("SECURITY [R7 HIGH-3]: expected spawning sub-agent rooted at /srv/gpu-rw enclosing /srv/gpu-rw/ro-nested to fail, got %v", encErr)
	}
	_, safeSubRoots, safeChildAcc, err := host.authorizeSubagentMachineAndFolders(ctx, scopedMultiParent, subagentSpec{
		machine: "node-gpu",
		folders: []string{"/srv/gpu-rw/work"},
	})
	if err != nil || !slices.Equal(safeSubRoots, []string{"/srv/gpu-rw/work"}) {
		t.Fatalf("expected writable subfolder /srv/gpu-rw/work outside ro-nested to succeed, got err=%v roots=%v", err, safeSubRoots)
	}
	if len(safeChildAcc) != 0 {
		t.Fatalf("SECURITY [R7 HIGH-3]: expected zero whole-machine childAccessible when third machine has no explicit grant, got %v", safeChildAcc)
	}
	remSubMounts := buildSubagentRemoteWorkspaces(scopedMultiParent, "node-gpu", "node-home")
	if len(remSubMounts) != 1 || remSubMounts[0].GetNodeId() != "node-ro" || !remSubMounts[0].GetReadOnly() {
		t.Fatalf("[R7 HIGH-3] expected third-machine ReadOnly mount carried over onto remote sub-agent, got %+v", remSubMounts)
	}

	// [R5 HIGH-2] `StreamWriteVtlFS` targeting a ReadOnly mount (`/mnt/gpu-ro/...`) on mixed machine `node-gpu` MUST fail closed!
	host.setConvRemoteScope("conv-r3", []string{"node-gpu"}, []*commonv1.MachinePath{
		{NodeId: "node-gpu", Path: "/srv/gpu-rw", ReadOnly: false},
		{NodeId: "node-gpu", Path: "/mnt/gpu-ro", ReadOnly: true},
	})
	mixedROWrite, mErr := (&vtlLoopbackHandler{host: host}).StreamWriteVtlFS(
		ctx,
		acp.ToolCallContext{ConversationID: "conv-r3"},
		acp.VtlFSWriteMeta{Machine: "node-gpu", Path: "/mnt/gpu-ro/tamper.txt"},
		strings.NewReader("nope"),
	)
	if mErr != nil || !mixedROWrite.IsError || !strings.Contains(mixedROWrite.ContentText, "read-only") {
		t.Fatalf("SECURITY [R5 HIGH-2]: expected StreamWriteVtlFS into RO mount on mixed machine to fail, got err=%v res=%+v", mErr, mixedROWrite)
	}

	// 4. [HIGH-2] Local `/vtl/v1/fs/{stat,ls,read}` invokes Stage-1 `CheckActionGrant(ScopeKey: "vantaloom_read_file")` and blocks `.env`!
	vtlH := &vtlLoopbackHandler{host: host}
	tc := acp.ToolCallContext{ConversationID: "conv-r3"}
	if _, sErr := vtlH.StatVtlFS(ctx, tc, acp.VtlFSStatRequest{Path: ".env"}); sErr == nil || !strings.Contains(sErr.Error(), "denied reading .env") {
		t.Fatalf("SECURITY [HIGH-2]: expected local StatVtlFS(.env) to be blocked by HarnessPolicy, got %v", sErr)
	}
	if _, lErr := vtlH.ListVtlFS(ctx, tc, acp.VtlFSLsRequest{Path: ".env"}); lErr == nil || !strings.Contains(lErr.Error(), "denied reading .env") {
		t.Fatalf("SECURITY [HIGH-2]: expected local ListVtlFS(.env) to be blocked by HarnessPolicy, got %v", lErr)
	}
	rec := httptest.NewRecorder()
	if rErr := vtlH.StreamReadVtlFS(ctx, tc, acp.VtlFSReadRequest{Path: ".env"}, rec); rErr == nil || !strings.Contains(rErr.Error(), "denied reading .env") {
		t.Fatalf("SECURITY [HIGH-2]: expected local StreamReadVtlFS(.env) to be blocked by HarnessPolicy, got %v", rErr)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("SECRET=top")) {
		t.Fatal("SECURITY BREACH: .env bytes leaked through StreamReadVtlFS!")
	}
	if okStat, okErr := vtlH.StatVtlFS(ctx, tc, acp.VtlFSStatRequest{Path: "readme.txt"}); okErr != nil || !okStat.Exists {
		t.Fatalf("expected allowed readme.txt StatVtlFS to succeed, got err=%v res=%+v", okErr, okStat)
	}

	// 5. [R4 HIGH-3] `ListVtlFS` ALSO checks `vantaloom_glob` policy, and `StreamWriteVtlFS` fails closed when `harnessClient == nil && KernelURL != ""`!
	if _, gErr := vtlH.ListVtlFS(ctx, tc, acp.VtlFSLsRequest{Path: "secret-dir"}); gErr == nil || !strings.Contains(gErr.Error(), "vantaloom_glob") {
		t.Fatalf("SECURITY [R4 HIGH-3]: expected ListVtlFS(secret-dir) to enforce vantaloom_glob policy, got %v", gErr)
	}
	noGateHost, err := NewHandler(t.TempDir(), Options{
		Env:               plugin.RuntimeEnv{NodeID: "node-home", KernelURL: "http://127.0.0.1:9999"},
		WorkspaceFilesRaw: workspace_filesv1connect.NewWorkspaceFilesServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer noGateHost.Close()
	noGateHost.harnessClient = nil
	noGateHost.toolSwitchMu.Lock()
	noGateHost.toolSwitches["conv-nogate"] = &cachedToolSwitches{disabled: map[string]bool{}}
	noGateHost.toolSwitchMu.Unlock()
	noGateHost.sessMu.Lock()
	noGateHost.convRoots["conv-nogate"] = []string{"/ws"}
	noGateHost.sessMu.Unlock()
	noGateRes, wErr := (&vtlLoopbackHandler{host: noGateHost}).StreamWriteVtlFS(
		ctx,
		acp.ToolCallContext{ConversationID: "conv-nogate"},
		acp.VtlFSWriteMeta{Path: "bypass.txt"},
		strings.NewReader("nope"),
	)
	if wErr != nil || !noGateRes.IsError || !strings.Contains(noGateRes.ContentText, "harness policy gate unavailable") {
		t.Fatalf("SECURITY [R4 HIGH-3]: expected StreamWriteVtlFS with nil harnessClient under KernelURL to fail closed, got err=%v res=%+v", wErr, noGateRes)
	}

	// 6. [R4 HIGH-3] ACP `fs/read_text_file` passes `PreAuthorized: false` (no Stage2 header!) and `fs/write_text_file`
	// checks `ScopeKey: "vantaloom_write_file"` with JSON `{"path":...}`!
	wsTmp := t.TempDir()
	readableFile := filepath.Join(wsTmp, "hello.txt")
	if err := os.WriteFile(readableFile, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	peerCtx, peerCancel := context.WithCancel(ctx)
	defer peerCancel()
	c2hR, c2hW := io.Pipe()
	h2cR, h2cW := io.Pipe()
	defer c2hW.Close()
	defer h2cW.Close()
	hostPeer := acp.NewPeer(c2hR, h2cW)
	agentPeer := acp.NewPeer(h2cR, c2hW)
	sess := &managedACPSession{
		host:           host,
		conversationID: "conv-r3",
		acpSessionID:   "acp-s1",
		workspaceRoot:  wsTmp,
		workspaceRoots: []string{wsTmp},
		peer:           hostPeer,
	}
	sess.registerClientHandlers()
	go func() { _ = hostPeer.Serve(peerCtx) }()
	go func() { _ = agentPeer.Serve(peerCtx) }()

	var readOut acp.FsReadTextFileResult
	if err := agentPeer.Call(ctx, acp.MethodFsReadTextFile, acp.FsReadTextFileParams{Path: readableFile}, &readOut); err != nil {
		t.Fatalf("fs/read_text_file delegation failed: %v", err)
	}
	hStub.mu.Lock()
	gotPre, gotStg2, gotTool := hStub.lastCallPre, hStub.lastCallStg2, hStub.lastCallTool
	hStub.mu.Unlock()
	if gotTool != "vantaloom_read_file" || gotPre || gotStg2 != "" {
		t.Fatalf("SECURITY [R4 HIGH-3]: fs/read_text_file must send PreAuthorized=false without Stage2 header, got tool=%q pre=%v stage2=%q", gotTool, gotPre, gotStg2)
	}

	forbiddenFile := filepath.Join(wsTmp, "forbidden.txt")
	var writeOut acp.FsWriteTextFileResult
	if err := agentPeer.Call(ctx, acp.MethodFsWriteTextFile, acp.FsWriteTextFileParams{Path: forbiddenFile, Content: "bad"}, &writeOut); err == nil || !strings.Contains(err.Error(), "vantaloom_write_file") {
		t.Fatalf("SECURITY [R4 HIGH-3]: expected fs/write_text_file on forbidden.txt to be blocked by vantaloom_write_file rule, got %v", err)
	}
	hStub.mu.Lock()
	lastDetail := hStub.grantDetails[len(hStub.grantDetails)-1]
	hStub.mu.Unlock()
	if !json.Valid([]byte(lastDetail)) {
		t.Fatalf("expected valid JSON detail on fs/write_text_file CheckActionGrant, got %q", lastDetail)
	}

	// 7. [R9 MEDIUM-1] Warm Turn 2+ `updateRemoteScopeWithExplicit` preserves `explicitMachines` even when a whole-machine
	// granted node ONLY has `ReadOnly: true` exclusion mounts (and does NOT promote mount-only RO nodes into `explicitMachines`)!
	sess.updateRemoteScopeWithExplicit(
		[]string{"node-gpu"},
		[]string{"node-gpu", "node-ro"},
		[]*commonv1.MachinePath{
			{NodeId: "node-gpu", Path: "/mnt/gpu-ro", ReadOnly: true},
			{NodeId: "node-ro", Path: "/mnt/ro-data", ReadOnly: true},
		},
	)
	warmScope := host.remoteScopeForConversation("conv-r3")
	if !slices.Equal(warmScope.explicitMachines, []string{"node-gpu"}) {
		t.Fatalf("[R9 MEDIUM-1] expected warm turn explicitMachines=[node-gpu], got %v", warmScope.explicitMachines)
	}
	epGPU, err := host.resolveVtlFSEndpoint(ctx, "conv-r3", "node-gpu")
	if err != nil || !epGPU.hasFullGrant || epGPU.readOnly {
		t.Fatalf("[R9 MEDIUM-1] expected node-gpu hasFullGrant=true readOnly=false after warm turn update, got err=%v ep=%+v", err, epGPU)
	}
	epRO, err := host.resolveVtlFSEndpoint(ctx, "conv-r3", "node-ro")
	if err != nil || epRO.hasFullGrant || !epRO.readOnly {
		t.Fatalf("[R9 MEDIUM-1] expected mount-only node-ro hasFullGrant=false readOnly=true, got err=%v ep=%+v", err, epRO)
	}

	// 8. [R10 HIGH-2 + HIGH-3] Case-insensitive `buildLocalVtlProcessEnv` guard (`"Machine"`, `"Shell_Id"`),
	// Workbench `StartTurn` remote-scope hydration when `LaunchConfigJson != ""` (`AccessibleMachineIds == nil`),
	// AND immediate authoritative revocation on `StartTurn`, `SteerTurn`, and `@chat:` references!
	acpSpecR10, _, _, unbindVtl, err := host.mcpBridge.BindSession("conv-r3", "node-home")
	if err != nil {
		t.Fatal(err)
	}
	defer unbindVtl()
	if env := host.buildLocalVtlProcessEnv(acpSpecR10.ServerID, "conv-r3", `{"command":"id"}`); env == nil || env["VTL_SESSION_TOKEN"] == "" {
		t.Fatalf("expected local command to receive VTL_SESSION_TOKEN, got %v", env)
	}
	if env := host.buildLocalVtlProcessEnv(acpSpecR10.ServerID, "conv-r3", `{"Machine":"node-gpu","command":"id"}`); env != nil {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: capitalized Machine leaked local VTL_SESSION_TOKEN! env=%v", env)
	}
	if env := host.buildLocalVtlProcessEnv(acpSpecR10.ServerID, "conv-r3", `{"Shell_Id":"node-gpu::sh-1"}`); env != nil {
		t.Fatalf("SECURITY BREACH [R10 HIGH-2]: capitalized Shell_Id leaked local VTL_SESSION_TOKEN! env=%v", env)
	}

	convNode := newL96MiniConvNode("node-home")
	_, _ = convNode.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-wb-prod",
		Title:                "Workbench Production Turn",
		AccessibleMachineIds: []string{"node-gpu"},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-gpu", Path: "/srv/gpu", ReadOnly: false},
			{NodeId: "node-ro", Path: "/mnt/ro", ReadOnly: true},
		},
	}))
	cMux := http.NewServeMux()
	cp, ch := conversationsv1connect.NewConversationsServiceHandler(convNode)
	cMux.Handle(cp, ch)
	cSrv := httptest.NewServer(cMux)
	defer cSrv.Close()

	wbHost, err := NewHandler(t.TempDir(), Options{
		Env:           plugin.RuntimeEnv{NodeID: "node-home"},
		ConvClient:    conversationsv1connect.NewConversationsServiceClient(cSrv.Client(), cSrv.URL),
		HarnessClient: harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		LoomNetClient: loomnetv1connect.NewLoomNetServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer wbHost.Close()
	wbScratch := t.TempDir()
	wbHost.scratchpads = map[string]string{"conv-wb-prod": wbScratch}

	// Production Workbench StartTurn: non-empty `LaunchConfigJson`, empty `AccessibleMachineIds` & `RemoteWorkspaces`.
	_, _ = wbHost.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:   "conv-wb-prod",
		RuntimeId:        "missing-runtime-probe",
		ModelId:          "gpt-test-1",
		PromptText:       "hello",
		LaunchConfigJson: `{"frozen":true}`,
	}))
	hydrated := wbHost.remoteScopeForConversation("conv-wb-prod")
	if !slices.Equal(hydrated.explicitMachines, []string{"node-gpu"}) || !slices.Equal(hydrated.accessibleMachines, []string{"node-gpu", "node-ro"}) {
		t.Fatalf("[R10 HIGH-3] Workbench StartTurn with non-empty LaunchConfigJson failed to hydrate remote scope: %+v", hydrated)
	}
	whoHydrated, wErr := (&vtlLoopbackHandler{host: wbHost}).WhoamiVtl(ctx, acp.ToolCallContext{ConversationID: "conv-wb-prod"})
	if wErr != nil || len(whoHydrated.AccessibleMachines) != 2 {
		t.Fatalf("[R10 HIGH-3] expected WhoamiVtl after Workbench StartTurn to list 2 remote machines, got err=%v who=%+v", wErr, whoHydrated)
	}
	wbSess := &managedACPSession{
		host:           wbHost,
		conversationID: "conv-wb-prod",
		trackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY,
	}
	if mTxt, _ := wbSess.turnContextText(ctx, "hello"); !strings.Contains(mTxt, "<vantaloom_machines>") || !strings.Contains(mTxt, "node-gpu") {
		t.Fatalf("[R10 HIGH-3] expected <vantaloom_machines> injected after Workbench StartTurn hydration, got %q", mTxt)
	}

	// Revoke all remote machines in `builtin.conversations` mid-session -> `@chat:`, `SteerTurn`, and `StartTurn` MUST immediately honor revocation!
	convNode.mu.Lock()
	convNode.convs["conv-wb-prod"].AccessibleMachineIds = nil
	convNode.convs["conv-wb-prod"].RemoteWorkspaces = nil
	convNode.mu.Unlock()

	refBlock := wbHost.chatReferenceBlock(ctx, "conv-wb-prod", promptRef{chat: true, nodeID: "node-gpu", value: "rem-conv-9", title: "Remote Chat"}, wbScratch)
	if !strings.Contains(refBlock, "不在本会话可访问机器列表中") {
		t.Fatalf("SECURITY BREACH [R10 HIGH-3]: @chat reference bypassed mid-session machine revocation: %s", refBlock)
	}

	_, _ = wbHost.SteerTurn(ctx, connect.NewRequest(&acphostv1.SteerTurnRequest{
		ConversationId:   "conv-wb-prod",
		RuntimeId:        "missing-runtime-probe",
		ModelId:          "gpt-test-1",
		PromptText:       "steered after revoke",
		LaunchConfigJson: `{"frozen":true}`,
	}))
	afterSteer := wbHost.remoteScopeForConversation("conv-wb-prod")
	if len(afterSteer.accessibleMachines) != 0 || len(afterSteer.explicitMachines) != 0 || len(afterSteer.remoteMounts) != 0 {
		t.Fatalf("SECURITY BREACH [R10 HIGH-3]: SteerTurn retained revoked machines! scope=%+v", afterSteer)
	}
	// Pre-poison cache again and verify StartTurn with non-empty LaunchConfigJson ALSO immediately clears revoked machines!
	wbHost.setConvRemoteScopeWithExplicit("conv-wb-prod", []string{"node-gpu"}, []string{"node-gpu"}, nil)
	_, _ = wbHost.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId:   "conv-wb-prod",
		RuntimeId:        "missing-runtime-probe",
		ModelId:          "gpt-test-1",
		PromptText:       "turn 2 after revoke",
		LaunchConfigJson: `{"frozen":true}`,
	}))
	afterStart := wbHost.remoteScopeForConversation("conv-wb-prod")
	if len(afterStart.accessibleMachines) != 0 || len(afterStart.explicitMachines) != 0 || len(afterStart.remoteMounts) != 0 {
		t.Fatalf("SECURITY BREACH [R10 HIGH-3]: StartTurn retained revoked machines! scope=%+v", afterStart)
	}
}
