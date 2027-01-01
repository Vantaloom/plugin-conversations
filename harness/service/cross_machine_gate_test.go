package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

type hubRouteFleet struct {
	loomnetv1connect.LoomNetServiceClient
}

func (hubRouteFleet) GetFleetSnapshot(context.Context, *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{Snapshot: &loomnetv1.LoomNetSnapshot{
		Resource: &commonv1.ResourceMeta{NodeId: "node-home"},
		Hub:      &loomnetv1.LoomHubStatus{MachineId: "11111111111111111111111111111111"},
		Machines: []*loomnetv1.LoomMachineNode{{Id: "node-ro", HubMachineId: "22222222222222222222222222222222"}},
	}}), nil
}

type l96ConvStub struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	mu     sync.Mutex
	convs  map[string]*convv1.ConversationItem
	events []*convv1.ConversationEventItem
}

func (s *l96ConvStub) GetConversation(_ context.Context, req *connect.Request[convv1.GetConversationRequest]) (*connect.Response[convv1.GetConversationResponse], error) {
	s.mu.Lock()
	c := s.convs[req.Msg.GetConversationId()]
	s.mu.Unlock()
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&convv1.GetConversationResponse{Conversation: c}), nil
}

func (s *l96ConvStub) ListRounds(_ context.Context, _ *connect.Request[convv1.ListRoundsRequest]) (*connect.Response[convv1.ListRoundsResponse], error) {
	return connect.NewResponse(&convv1.ListRoundsResponse{
		Rounds: []*convv1.RoundSummary{{RoundId: "r-1", RoundIndex: 0}},
	}), nil
}

func (s *l96ConvStub) AppendConversationEvent(_ context.Context, req *connect.Request[convv1.AppendConversationEventRequest]) (*connect.Response[convv1.AppendConversationEventResponse], error) {
	s.mu.Lock()
	s.events = append(s.events, req.Msg.GetEvent())
	s.mu.Unlock()
	return connect.NewResponse(&convv1.AppendConversationEventResponse{Event: req.Msg.GetEvent()}), nil
}

func (s *l96ConvStub) PatchConversationEvent(_ context.Context, _ *connect.Request[convv1.PatchConversationEventRequest]) (*connect.Response[convv1.PatchConversationEventResponse], error) {
	return connect.NewResponse(&convv1.PatchConversationEventResponse{}), nil
}

func (s *l96ConvStub) UpdateConversation(_ context.Context, _ *connect.Request[convv1.UpdateConversationRequest]) (*connect.Response[convv1.UpdateConversationResponse], error) {
	return connect.NewResponse(&convv1.UpdateConversationResponse{}), nil
}

type l96RemoteCapStub struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	mu      sync.Mutex
	lastReq *harnessv1.InvokeCapabilityToolRequest
}

func (c *l96RemoteCapStub) DescribeCapabilities(_ context.Context, _ *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	ro := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	rw := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	ex := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId: "test.l96.cap",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_remote_read", Title: "Remote Read", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, InputSchemaJson: `{"type":"object","properties":{"path":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_write_file", Title: "Write File", RiskLevel: rw, InputSchemaJson: `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_exec", Title: "Exec", RiskLevel: ex, InputSchemaJson: `{"type":"object","properties":{"command":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_process_output", Title: "Process Output", RiskLevel: ro, ReadOnly: true, InputSchemaJson: `{"type":"object","properties":{"shell_id":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_browser_open", Title: "Browser Open", RiskLevel: ro, ReadOnly: true, InputSchemaJson: `{"type":"object","properties":{"url":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_browser_inspect", Title: "Browser Inspect", RiskLevel: ro, ReadOnly: true, InputSchemaJson: `{"type":"object","properties":{"page_id":{"type":"string"},"machine":{"type":"string"}}}`},
		},
	}), nil
}

func (c *l96RemoteCapStub) InvokeCapabilityTool(_ context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	c.mu.Lock()
	c.lastReq = req.Msg
	c.mu.Unlock()

	switch req.Msg.GetToolName() {
	case "vantaloom_remote_read":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "read from " + req.Msg.GetWorkspaceRoot() + " args=" + req.Msg.GetArgumentsJson(),
		}), nil
	case "vantaloom_write_file":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: "wrote file",
			Changes: []*harnessv1.CapabilityToolFileChange{
				{Path: "/srv/app/main.go", Kind: "modified", UnifiedDiff: "@@ -1 +1 @@\n-old\n+new\n", Additions: 1, Deletions: 1, MutationId: "m-1"},
			},
		}), nil
	case "vantaloom_exec":
		zero := 0
		snap, _ := json.Marshal(map[string]any{"shellId": "sh-77", "running": true, "exitCode": &zero, "output": "started"})
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: string(snap)}), nil
	case "vantaloom_process_output":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: "args=" + req.Msg.GetArgumentsJson()}), nil
	case "vantaloom_browser_open":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: "Opened page page-9 on remote browser."}), nil
	case "vantaloom_browser_inspect":
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: "inspected args=" + req.Msg.GetArgumentsJson()}), nil
	default:
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: "ok"}), nil
	}
}

// L96 SH-6: verifies fail-closed accessible_machine_ids enforcement, read_only mount write rejection,
// isolated (convID, targetNode) grants, [Machine: ...] approval card prefix, Stage 2 forwarding + machine:// Changes,
// and <nodeId>::<id> stateful handle affinity!
func TestL96TwoStageCrossMachineGateIsolationAndHandleAffinity(t *testing.T) {
	ctx := context.Background()

	convStub := &l96ConvStub{
		convs: map[string]*convv1.ConversationItem{
			"conv-1": {
				Id:                   "conv-1",
				NodeId:               "node-home",
				AccessibleMachineIds: []string{"node-rw", "node-ro"},
				RemoteWorkspaces: []*commonv1.MachinePath{
					{NodeId: "node-rw", Path: "/srv/app", ReadOnly: false},
					{NodeId: "node-ro", Path: "/var/log/app", ReadOnly: true},
				},
			},
		},
	}
	cMux := http.NewServeMux()
	cPath, cHandler := conversationsv1connect.NewConversationsServiceHandler(convStub)
	cMux.Handle(cPath, cHandler)
	convSrv := httptest.NewServer(cMux)
	defer convSrv.Close()
	convCli := conversationsv1connect.NewConversationsServiceClient(convSrv.Client(), convSrv.URL)

	// Stand up homecapability + two remote target HarnessService instances (node-rw & node-ro).
	homeCap := &l96RemoteCapStub{}
	rwCap := &l96RemoteCapStub{}
	roCap := &l96RemoteCapStub{}

	makeCapClient := func(stub *l96RemoteCapStub) (harnessv1connect.HarnessCapabilityServiceClient, func()) {
		mux := http.NewServeMux()
		p, h := harnessv1connect.NewHarnessCapabilityServiceHandler(stub)
		mux.Handle(p, h)
		srv := httptest.NewServer(mux)
		return harnessv1connect.NewHarnessCapabilityServiceClient(srv.Client(), srv.URL), srv.Close
	}
	homeCapCli, closeHomeCap := makeCapClient(homeCap)
	defer closeHomeCap()
	rwCapCli, closeRWCap := makeCapClient(rwCap)
	defer closeRWCap()
	roCapCli, closeROCap := makeCapClient(roCap)
	defer closeROCap()

	makeRemoteHarness := func(nodeID string, capCli harnessv1connect.HarnessCapabilityServiceClient) (harnessv1connect.HarnessServiceClient, *Handler, func()) {
		rh, err := NewHandler(t.TempDir(), Options{
			Env:                plugin.RuntimeEnv{NodeID: nodeID},
			DirectCapabilities: map[string]harnessv1connect.HarnessCapabilityServiceClient{"harness.capability.test": capCli},
		})
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		p, h := harnessv1connect.NewHarnessServiceHandler(rh)
		mux.Handle(p, h)
		srv := httptest.NewServer(mux)
		return harnessv1connect.NewHarnessServiceClient(srv.Client(), srv.URL), rh, func() {
			srv.Close()
			_ = rh.Close()
		}
	}

	rwHarnessCli, _, closeRW := makeRemoteHarness("node-rw", rwCapCli)
	defer closeRW()
	roHarnessCli, _, closeRO := makeRemoteHarness("node-ro", roCapCli)
	defer closeRO()

	var capturedTargetCtx string
	home, err := NewHandler(t.TempDir(), Options{
		Env:                 plugin.RuntimeEnv{NodeID: "node-home"},
		LoomNetClient:       hubRouteFleet{},
		ConversationsClient: convCli,
		DirectCapabilities:  map[string]harnessv1connect.HarnessCapabilityServiceClient{"harness.capability.test": homeCapCli},
		RemoteHarnessClient: func(targetNode string) harnessv1connect.HarnessServiceClient {
			capturedTargetCtx = targetNode
			switch targetNode {
			case "node-rw":
				return rwHarnessCli
			case "node-ro":
				return roHarnessCli
			default:
				return nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()

	// Refresh the local capability registry as a new ACP session would.
	listed, err := home.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{ConversationId: "conv-1"}))
	if err != nil {
		t.Fatal(err)
	}

	// Legacy tool arguments from a previous turn still name the Hub registration.
	localRoot := t.TempDir()
	local, err := home.prepareAndInvokeCall(ctx, &harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1", ToolName: "vantaloom_exec", ToolCallId: "legacy-local",
		WorkspaceRoot: localRoot, WorkspaceRoots: []string{localRoot},
		ArgumentsJson: `{"machine":"11111111111111111111111111111111","command":"pwd"}`,
	}, true)
	if err != nil || local.IsError || capturedTargetCtx != "" || homeCap.lastReq.GetWorkspaceRoot() != localRoot {
		t.Fatalf("legacy shell did not reach local provider: %v %+v, remote=%q", err, local, capturedTargetCtx)
	}
	peerRead, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1", ToolName: "vantaloom_remote_read", ToolCallId: "legacy-peer",
		ArgumentsJson: `{"machine":"22222222222222222222222222222222","path":"/var/log/app/sys.log"}`,
	}))
	if err != nil || peerRead.Msg.GetIsError() || capturedTargetCtx != "node-ro" {
		t.Fatalf("remote Hub registration did not reach its paired node: %v %v, remote=%q", err, peerRead, capturedTargetCtx)
	}

	// Verify RemoteMachinesOnly is propagated on ListCapabilityTools.
	foundRemoteOnly := false
	for _, td := range listed.Msg.GetTools() {
		if td.GetName() == "vantaloom_remote_read" && td.GetRemoteMachinesOnly() {
			foundRemoteOnly = true
		}
	}
	if !foundRemoteOnly {
		t.Fatalf("expected vantaloom_remote_read to propagate RemoteMachinesOnly=true")
	}

	// 1. Fail-closed refusal on unauthorized machine (never prompts user, never hits remote).
	unauthRes, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-unauth",
		ToolName:       "vantaloom_remote_read",
		ArgumentsJson:  `{"machine":"node-evil","path":"/etc/shadow"}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !unauthRes.Msg.GetIsError() || !strings.Contains(unauthRes.Msg.GetContentText(), "accessible_machine_ids") {
		t.Fatalf("expected fail-closed refusal, got: %+v", unauthRes.Msg)
	}

	// 2. Read-only mount allows read tools and immediately rejects mutating tools!
	roRead, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-ro-read",
		ToolName:       "vantaloom_remote_read",
		ArgumentsJson:  `{"machine":"node-ro","path":"/var/log/app/sys.log"}`,
	}))
	if err != nil || roRead.Msg.GetIsError() || !strings.Contains(roRead.Msg.GetContentText(), "/var/log/app") {
		t.Fatalf("expected read on node-ro to succeed, got err=%v msg=%+v", err, roRead.Msg)
	}

	roWrite, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-ro-write",
		ToolName:       "vantaloom_write_file",
		ArgumentsJson:  `{"machine":"node-ro","path":"/var/log/app/hack.txt","content":"x"}`,
		ModeId:         "unrestricted",
	}))
	if err != nil || !roWrite.Msg.GetIsError() || !strings.Contains(roWrite.Msg.GetContentText(), "read-only") {
		t.Fatalf("expected write on read_only mount to fail closed, got err=%v msg=%+v", err, roWrite.Msg)
	}

	// 3. Isolated (convID, scopeKind@targetNode) grants + [Machine: node-rw] approval card prefix!
	// Record an APPROVE_ALWAYS grant for LOCAL vantaloom_exec: it MUST NOT auto-approve remote node-rw!
	home.grants.RecordGrant("conv-1", "exec", "vantaloom_exec", true, time.Hour)

	execDone := make(chan *harnessv1.CallCapabilityToolResponse, 1)
	go func() {
		res, cErr := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId:  "conv-1",
			ToolCallId:      "tc-rem-exec",
			ToolName:        "vantaloom_exec",
			ModeId:          "approval",
			ArgumentsJson:   `{"machine":"node-rw","command":"uname -a","_vtl_session_token":"secret-loopback-tok"}`,
			LocalProcessEnv: map[string]string{"VTL_SESSION_TOKEN": "secret-loopback-tok", "VTL_SESSION_URL": "http://127.0.0.1:9999"},
		}))
		if cErr != nil {
			t.Errorf("remote exec error: %v", cErr)
			execDone <- nil
			return
		}
		execDone <- res.Msg
	}()

	// Wait for the approval card to appear on home harness, verify [Machine: node-rw] prefix and that _vtl_session_token is stripped!
	var pending []*harnessv1.PendingUserInput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pRes, _ := home.ListPendingApprovals(ctx, connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if pending = pRes.Msg.GetInputs(); len(pending) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("local grant must NOT auto-approve remote node-rw; expected 1 pending approval, got %d", len(pending))
	}
	if !strings.HasPrefix(pending[0].GetTitle(), "[Machine: node-rw] ") || !strings.HasPrefix(pending[0].GetDetail(), "[Machine: node-rw] ") {
		t.Fatalf("expected [Machine: node-rw] prefix on approval card, got title=%q detail=%q", pending[0].GetTitle(), pending[0].GetDetail())
	}
	if strings.Contains(pending[0].GetDetail(), "secret-loopback-tok") {
		t.Fatalf("_vtl_session_token must NEVER appear in approval card detail: %s", pending[0].GetDetail())
	}

	// Approve ALWAYS on node-rw.
	_, err = home.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-1",
		ApprovalId:     strings.TrimPrefix(pending[0].GetEventId(), "ev-"),
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS,
	}))
	if err != nil {
		t.Fatal(err)
	}
	execMsg := <-execDone
	if execMsg == nil || execMsg.GetIsError() {
		t.Fatalf("remote exec after approval failed: %+v", execMsg)
	}
	if capturedTargetCtx != "node-rw" {
		t.Fatalf("Stage 2 target = %q, want node-rw", capturedTargetCtx)
	}
	rwCap.mu.Lock()
	gotStage2 := rwCap.lastReq
	rwCap.mu.Unlock()
	if gotStage2.GetCallerNodeId() != "node-home" || gotStage2.GetTargetNodeId() != "node-rw" {
		t.Fatalf("Stage 2 CallerNodeId=%q TargetNodeId=%q", gotStage2.GetCallerNodeId(), gotStage2.GetTargetNodeId())
	}
	if strings.Contains(gotStage2.GetArgumentsJson(), "secret-loopback-tok") || len(gotStage2.GetLocalProcessEnv()) > 0 {
		t.Fatalf("local loopback token leaked to remote machine: args=%s env=%v", gotStage2.GetArgumentsJson(), gotStage2.GetLocalProcessEnv())
	}

	// 4. Handle affinity: returned shellId must be prefixed `node-rw::sh-77`, and follow-up process_output WITHOUT `machine`
	// routes deterministically to `node-rw` while stripping `node-rw::` for the target capability!
	if !strings.Contains(execMsg.GetContentText(), `"shellId":"node-rw::sh-77"`) {
		t.Fatalf("expected prefixed shellId in remote exec response, got: %s", execMsg.GetContentText())
	}
	outRes, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-proc-out",
		ToolName:       "vantaloom_process_output",
		ArgumentsJson:  `{"shell_id":"node-rw::sh-77"}`,
	}))
	if err != nil || outRes.Msg.GetIsError() || !strings.Contains(outRes.Msg.GetContentText(), `"shell_id":"sh-77"`) {
		t.Fatalf("handle affinity routing/stripping failed: err=%v msg=%+v", err, outRes.Msg)
	}

	// Conflicting machine vs handle prefix fails closed!
	conflictRes, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-conflict",
		ToolName:       "vantaloom_process_output",
		ArgumentsJson:  `{"machine":"node-ro","shell_id":"node-rw::sh-77"}`,
	}))
	if err != nil || !conflictRes.Msg.GetIsError() || !strings.Contains(conflictRes.Msg.GetContentText(), "conflicting") {
		t.Fatalf("expected fail-closed conflict error, got: err=%v msg=%+v", err, conflictRes.Msg)
	}

	// Browser page_id handle affinity (`page-9` -> `node-rw::page-9` -> stripped `page-9`).
	bOpen, _ := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolName:       "vantaloom_browser_open",
		ArgumentsJson:  `{"machine":"node-rw","url":"https://example.com"}`,
	}))
	if !strings.Contains(bOpen.Msg.GetContentText(), "node-rw::page-9") {
		t.Fatalf("expected browser page handle prefixed, got: %s", bOpen.Msg.GetContentText())
	}
	bInsp, _ := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolName:       "vantaloom_browser_inspect",
		ArgumentsJson:  `{"page_id":"node-rw::page-9"}`,
	}))
	rwCap.mu.Lock()
	gotBrowserArgs := rwCap.lastReq.GetArgumentsJson()
	rwCap.mu.Unlock()
	if !strings.Contains(gotBrowserArgs, `"page_id":"page-9"`) || strings.Contains(gotBrowserArgs, "node-rw::") {
		t.Fatalf("expected browser page_id stripped on target request, got: %s", gotBrowserArgs)
	}
	if !strings.Contains(bInsp.Msg.GetContentText(), "node-rw::page-9") {
		t.Fatalf("expected browser page_id re-prefixed in Stage 2 output, got: %s", bInsp.Msg.GetContentText())
	}

	// 5. Stage 2 write on node-rw returns CapabilityToolFileChange formatted as `machine://node-rw/...` with NodeId="node-rw".
	wRes, err := home.CallCapabilityTool(ctx, connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1",
		ToolCallId:     "tc-write-rw",
		ToolName:       "vantaloom_write_file",
		ArgumentsJson:  `{"machine":"node-rw","path":"/srv/app/main.go","content":"package main"}`,
		ModeId:         "unrestricted",
	}))
	if err != nil || wRes.Msg.GetIsError() || len(wRes.Msg.GetChanges()) != 1 {
		t.Fatalf("remote write failed: err=%v msg=%+v", err, wRes.Msg)
	}
	ch := wRes.Msg.GetChanges()[0]
	if ch.GetNodeId() != "node-rw" || ch.GetPath() != node.FormatWorkspaceURI("node-rw", "/srv/app/main.go") {
		t.Fatalf("unexpected remote change: node=%q path=%q", ch.GetNodeId(), ch.GetPath())
	}
}
