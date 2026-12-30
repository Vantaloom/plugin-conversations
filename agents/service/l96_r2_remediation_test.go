package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1/agent_processesv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

type r2ScopedHarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
	mu           sync.Mutex
	tools        []*harnessv1.CapabilityToolDescriptor
	called       []string
	allowStage2  bool
	stage2Reason string
	stage2Checks int
}

func (s *r2ScopedHarnessStub) ListCapabilityTools(_ context.Context, _ *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{Tools: s.tools}), nil
}

func (s *r2ScopedHarnessStub) CallCapabilityTool(_ context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	s.mu.Lock()
	s.called = append(s.called, req.Msg.GetToolName())
	s.mu.Unlock()
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{ContentText: "executed:" + req.Msg.GetToolName()}), nil
}

func (s *r2ScopedHarnessStub) CheckActionGrant(_ context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Header().Get(node.HeaderHarnessStage2) == "1" {
		s.stage2Checks++
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{
			Allowed: s.allowStage2,
			Reason:  s.stage2Reason,
		}), nil
	}
	return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
}

type r2RemoteCleanupStub struct {
	agent_processesv1connect.UnimplementedAgentProcessServiceHandler
	ptyv1connect.UnimplementedTerminalSessionsServiceHandler
	acp_hostv1connect.UnimplementedAcpHostServiceHandler

	mu              sync.Mutex
	killedShells    []string
	closedTerms     []string
	closedSubagents []string
	runtimes        []*acphostv1.AgentRuntimeDescriptor
}

func (s *r2RemoteCleanupStub) ListAgentProcesses(_ context.Context, req *connect.Request[agentprocessesv1.ListAgentProcessesRequest]) (*connect.Response[agentprocessesv1.ListAgentProcessesResponse], error) {
	target := req.Msg.GetMeta().GetTargetNodeId()
	if target == "node-offline" {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("peer offline"))
	}
	if target == "node-gpu" {
		return connect.NewResponse(&agentprocessesv1.ListAgentProcessesResponse{
			Processes: []*agentprocessesv1.AgentProcess{
				{ShellId: "sh-rem-bg-1", Running: true, Background: true, Command: "python train.py"},
			},
		}), nil
	}
	return connect.NewResponse(&agentprocessesv1.ListAgentProcessesResponse{}), nil
}

func (s *r2RemoteCleanupStub) KillAgentProcess(_ context.Context, req *connect.Request[agentprocessesv1.KillAgentProcessRequest]) (*connect.Response[agentprocessesv1.KillAgentProcessResponse], error) {
	s.mu.Lock()
	s.killedShells = append(s.killedShells, req.Msg.GetMeta().GetTargetNodeId()+"::"+req.Msg.GetShellId())
	s.mu.Unlock()
	return connect.NewResponse(&agentprocessesv1.KillAgentProcessResponse{}), nil
}

func (s *r2RemoteCleanupStub) ListTerminalSessions(_ context.Context, req *connect.Request[ptyv1.ListTerminalSessionsRequest]) (*connect.Response[ptyv1.ListTerminalSessionsResponse], error) {
	target := req.Msg.GetTarget().GetNodeId()
	if target == "node-offline" {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("peer offline"))
	}
	if target == "node-gpu" {
		return connect.NewResponse(&ptyv1.ListTerminalSessionsResponse{
			Sessions: []*ptyv1.TerminalSessionInfo{
				{Id: "term-gpu-1", ConversationIds: []string{"conv-close-r2"}},
			},
		}), nil
	}
	return connect.NewResponse(&ptyv1.ListTerminalSessionsResponse{}), nil
}

func (s *r2RemoteCleanupStub) CloseTerminalSession(_ context.Context, req *connect.Request[ptyv1.CloseTerminalSessionRequest]) (*connect.Response[ptyv1.CloseTerminalSessionResponse], error) {
	s.mu.Lock()
	s.closedTerms = append(s.closedTerms, req.Msg.GetMeta().GetTargetNodeId()+"::"+req.Msg.GetSessionId())
	s.mu.Unlock()
	return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
}

func (s *r2RemoteCleanupStub) CloseSession(_ context.Context, req *connect.Request[acphostv1.CloseSessionRequest]) (*connect.Response[acphostv1.CloseSessionResponse], error) {
	if req.Msg.GetMeta().GetTargetNodeId() == "node-offline" {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("peer offline"))
	}
	s.mu.Lock()
	s.closedSubagents = append(s.closedSubagents, req.Msg.GetMeta().GetTargetNodeId()+"::"+req.Msg.GetConversationId())
	s.mu.Unlock()
	return connect.NewResponse(&acphostv1.CloseSessionResponse{Closed: true}), nil
}

func (s *r2RemoteCleanupStub) ListAgentRuntimes(_ context.Context, _ *connect.Request[acphostv1.ListAgentRuntimesRequest]) (*connect.Response[acphostv1.ListAgentRuntimesResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return connect.NewResponse(&acphostv1.ListAgentRuntimesResponse{Runtimes: s.runtimes}), nil
}

func TestL96R2OfficialScopeEnforcementCloseCleanupLaunchSanitizeAndVtlStage2Deny(t *testing.T) {
	ctx := context.Background()

	hStub := &r2ScopedHarnessStub{
		tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_deliver_artifact", CrossAgent: true},
			{Name: "vantaloom_update_memory", CrossAgent: true},
			{Name: "vantaloom_install_mcp_server", CrossAgent: true},
			{Name: "vantaloom_write_file", CrossAgent: false},
			{Name: "vantaloom_remote_read", CrossAgent: true, RemoteMachinesOnly: true},
		},
		allowStage2:  false,
		stage2Reason: "denied by target-node Stage-2 policy",
	}
	remStub := &r2RemoteCleanupStub{
		runtimes: []*acphostv1.AgentRuntimeDescriptor{{Id: "derived-shared-profile"}},
	}

	mux := http.NewServeMux()
	p1, h1 := harnessv1connect.NewHarnessServiceHandler(hStub)
	p2, h2 := agent_processesv1connect.NewAgentProcessServiceHandler(remStub)
	p3, h3 := ptyv1connect.NewTerminalSessionsServiceHandler(remStub)
	p4, h4 := acp_hostv1connect.NewAcpHostServiceHandler(remStub)
	mux.Handle(p1, h1)
	mux.Handle(p2, h2)
	mux.Handle(p3, h3)
	mux.Handle(p4, h4)
	wfMem := newR1MemWFServer()
	p5, h5 := workspace_filesv1connect.NewWorkspaceFilesServiceHandler(wfMem)
	mux.Handle(p5, h5)
	convNode := newL96MiniConvNode("node-home")
	p6, h6 := conversationsv1connect.NewConversationsServiceHandler(convNode)
	mux.Handle(p6, h6)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	host, err := NewHandler(t.TempDir(), Options{
		Env:               plugin.RuntimeEnv{NodeID: "node-home"},
		HarnessClient:     harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL),
		ConvClient:        conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		ProcClient:        agent_processesv1connect.NewAgentProcessServiceClient(srv.Client(), srv.URL),
		TermClient:        ptyv1connect.NewTerminalSessionsServiceClient(srv.Client(), srv.URL),
		WorkspaceFilesRaw: workspace_filesv1connect.NewWorkspaceFilesServiceClient(srv.Client(), srv.URL),
		RemoteHostClient: func(string) acp_hostv1connect.AcpHostServiceClient {
			return acp_hostv1connect.NewAcpHostServiceClient(srv.Client(), srv.URL)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	scratchDir := t.TempDir()
	host.sessMu.Lock()
	for _, cid := range []string{"conv-off", "conv-vtl-s2", "conv-close-r2", "conv-steer-scope", "conv-woken-empty"} {
		host.scratchpads[cid] = scratchDir
	}
	host.sessMu.Unlock()
	host.toolSwitchMu.Lock()
	for _, cid := range []string{"conv-off", "conv-vtl-s2", "conv-close-r2", "conv-steer-scope", "conv-woken-empty"} {
		host.toolSwitches[cid] = &cachedToolSwitches{disabled: map[string]bool{}}
	}
	host.toolSwitchMu.Unlock()

	// 1. [HIGH-7] Official-subscription scope MUST block `officialExcludedTools`, non-cross-agent work tools, and unmounted RemoteMachinesOnly tools!
	inv := &harnessMCPInvoker{host: host}
	const srvOfficial = "vantaloom:conv-off:1"
	host.setMountScope(srvOfficial, mountScope{official: true, hasRemoteMachines: false})
	tc := acp.ToolCallContext{ServerID: srvOfficial, ConversationID: "conv-off"}

	for _, blocked := range []string{"vantaloom_update_memory", "vantaloom_install_mcp_server", "vantaloom_write_file", "vantaloom_remote_read"} {
		if _, cErr := inv.CallTool(ctx, tc, blocked, json.RawMessage(`{}`)); cErr == nil || !strings.Contains(cErr.Error(), "not mounted for this agent") {
			t.Fatalf("SECURITY [HIGH-7]: expected official-subscription mount to block %q as 'not mounted for this agent', got err=%v", blocked, cErr)
		}
	}
	if res, cErr := inv.CallTool(ctx, tc, "vantaloom_deliver_artifact", json.RawMessage(`{"path":"a.md"}`)); cErr != nil || res.IsError {
		t.Fatalf("expected allowed cross-agent tool vantaloom_deliver_artifact to execute, got err=%v res=%+v", cErr, res)
	}

	// 2. [MEDIUM-4] sanitizeLaunchForRemote consults `remoteHostFor(targetNode)` (`remoteHostFn`)!
	gotRt, shared := host.sanitizeLaunchForRemote(ctx, "node-gpu", "derived-shared-profile", `{"version":1,"runtimeId":"derived-shared-profile","baseRuntimeId":"vantaloom","executablePath":"C:\\local\\bin.exe","trackMode":"direct","directOptions":{"search":true}}`)
	if frozenDirectOptions(gotRt, shared) != `{"search":true}` {
		t.Fatal("lost the shared agent's direct options")
	}
	if gotRt != "derived-shared-profile" {
		t.Fatalf("expected remoteHostFn to confirm derived-shared-profile on target node, got %q", gotRt)
	}
	fallbackRt, fallback := host.sanitizeLaunchForRemote(ctx, "node-gpu", "derived-local-only", `{"version":1,"runtimeId":"derived-local-only","baseRuntimeId":"vantaloom","trackMode":"direct","directOptions":{"search":true}}`)
	if frozenDirectOptions(fallbackRt, fallback) != "" {
		t.Fatal("the base agent inherited a different profile's direct options")
	}
	if fallbackRt != "vantaloom" {
		t.Fatalf("expected missing derived runtime to fall back to vantaloom, got %q", fallbackRt)
	}

	// 3. [CRITICAL-1] Remote `/vtl/v1/fs/write` checks target-node Stage-2 `CheckActionGrant` and aborts on target DENY!
	host.setConvRemoteScope("conv-vtl-s2", []string{"node-gpu"}, []*commonv1.MachinePath{{NodeId: "node-gpu", Path: "/ws", ReadOnly: false}})
	vtlH := &vtlLoopbackHandler{host: host}
	wRes, wErr := vtlH.StreamWriteVtlFS(ctx, acp.ToolCallContext{ConversationID: "conv-vtl-s2"}, acp.VtlFSWriteMeta{
		Machine: "node-gpu",
		Path:    "/ws/blocked.txt",
	}, strings.NewReader("must-not-upload"))
	if wErr != nil || !wRes.IsError || !strings.Contains(wRes.ContentText, "denied by target-node Stage-2 policy") {
		t.Fatalf("expected target-node Stage-2 DENY to block remote vtl fs write, got err=%v res=%+v", wErr, wRes)
	}
	hStub.mu.Lock()
	s2Count := hStub.stage2Checks
	hStub.mu.Unlock()
	if s2Count != 1 {
		t.Fatalf("expected 1 Stage-2 CheckActionGrant call, got %d", s2Count)
	}

	// 4. [HIGH-6] CloseSession cleans up remote commands, remote terminals, and remote sub-agents without failing when an offline node is also in scope!
	host.setConvRemoteScope("conv-close-r2", []string{"node-gpu", "node-offline"}, nil)
	var watchCancelled atomic.Bool
	host.subagents.put(&subagentRec{
		childID:   "sub-rem-1",
		childNode: "node-gpu",
		parentID:  "conv-close-r2",
		name:      "gpu-worker",
		status:    subagentRunning,
		remoteWatchCancel: func() {
			watchCancelled.Store(true)
		},
	})
	host.subagents.put(&subagentRec{
		childID:   "sub-offline-1",
		childNode: "node-offline",
		parentID:  "conv-close-r2",
		name:      "offline-worker",
		status:    subagentRunning,
	})

	if _, err := host.CloseSession(ctx, connect.NewRequest(&acphostv1.CloseSessionRequest{ConversationId: "conv-close-r2"})); err != nil {
		t.Fatalf("CloseSession blocked or failed despite best-effort offline remote peer: %v", err)
	}
	if !watchCancelled.Load() {
		t.Fatal("expected remote child sub-agent watchCancel to be invoked on CloseSession")
	}
	remStub.mu.Lock()
	killed := append([]string(nil), remStub.killedShells...)
	closedT := append([]string(nil), remStub.closedTerms...)
	closedSub := append([]string(nil), remStub.closedSubagents...)
	remStub.mu.Unlock()
	if len(killed) != 1 || killed[0] != "node-gpu::sh-rem-bg-1" {
		t.Fatalf("expected remote background command killed on CloseSession, got %v", killed)
	}
	if len(closedT) != 1 || closedT[0] != "node-gpu::term-gpu-1" {
		t.Fatalf("expected remote terminal closed on CloseSession, got %v", closedT)
	}
	if len(closedSub) != 1 || closedSub[0] != "node-gpu::sub-rem-1" {
		t.Fatalf("expected remote sub-agent CloseSession called on node-gpu, got %v", closedSub)
	}

	// 5. [HIGH-5] SteerTurn preserves active remote machine scope, and wokenTurn clears removed WorkspaceRoots!
	_, _ = convNode.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-woken-empty",
		Title:                "Woken After Root Removal",
		WorkspaceRoots:       nil, // User removed the last workspace root while idle!
		AccessibleMachineIds: nil,
	}))
	// Launch fails cleanly before spawn because no adapter binary is configured, AFTER StartTurn updates `convRoots` & `convRemote`!
	host.setConvRemoteScope("conv-steer-scope", []string{"node-gpu"}, []*commonv1.MachinePath{{NodeId: "node-gpu", Path: "/srv/gpu"}})
	_, _ = host.SteerTurn(ctx, connect.NewRequest(&acphostv1.SteerTurnRequest{
		ConversationId: "conv-steer-scope",
		RuntimeId:      "missing-runtime-probe",
		ModelId:        "gpt-test-1",
		PromptText:     "steer without dropping remote machines",
	}))
	afterSteerScope := host.remoteScopeForConversation("conv-steer-scope")
	if len(afterSteerScope.accessibleMachines) != 1 || afterSteerScope.accessibleMachines[0] != "node-gpu" {
		t.Fatalf("SteerTurn wiped active remote machines scope: %+v", afterSteerScope)
	}

	host.sessMu.Lock()
	host.convRoots["conv-woken-empty"] = []string{"/stale/removed/root"}
	host.sessMu.Unlock()
	_, _ = host.StartTurn(hostStartedTurn(ctx), connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "conv-woken-empty",
		RuntimeId:      "missing-runtime-probe",
		ModelId:        "gpt-test-1",
		PromptText:     "wake after last root removed",
		WorkspaceRoots: []string{"/stale/removed/root"},
	}))
	host.sessMu.Lock()
	wokenRoots := append([]string(nil), host.convRoots["conv-woken-empty"]...)
	host.sessMu.Unlock()
	for _, r := range wokenRoots {
		if r == "/stale/removed/root" {
			t.Fatalf("wokenTurn retained removed workspace root /stale/removed/root in %v", wokenRoots)
		}
	}
}
