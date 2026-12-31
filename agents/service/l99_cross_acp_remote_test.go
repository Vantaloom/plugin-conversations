package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

type l99FullCatalogHarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
}

func (l99FullCatalogHarnessStub) ListCapabilityTools(
	_ context.Context,
	_ *connect.Request[harnessv1.ListCapabilityToolsRequest],
) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	ro := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	rw := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	ex := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_whoami", RiskLevel: ro, ReadOnly: true, CrossAgent: true, AlwaysLoad: true},
			{Name: "vantaloom_read_file", RiskLevel: ro, ReadOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_write_file", RiskLevel: rw, AlwaysLoad: true},
			{Name: "vantaloom_edit_file", RiskLevel: rw, AlwaysLoad: true},
			{Name: "vantaloom_glob", RiskLevel: ro, ReadOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_grep", RiskLevel: ro, ReadOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_exec", RiskLevel: ex, AlwaysLoad: true},
			{Name: "vantaloom_process_output", RiskLevel: ro, ReadOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_process_input", RiskLevel: ex, AlwaysLoad: true},
			{Name: "vantaloom_process_kill", RiskLevel: ex, AlwaysLoad: true},
			{Name: "vantaloom_transfer_file", RiskLevel: rw, AlwaysLoad: true},
			{Name: "vantaloom_remote_read", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_write", RiskLevel: rw, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_edit", RiskLevel: rw, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_search", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_exec", RiskLevel: ex, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_process_output", RiskLevel: ro, ReadOnly: true, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_process_input", RiskLevel: ex, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_process_kill", RiskLevel: ex, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
			{Name: "vantaloom_remote_subagent", RiskLevel: ex, CrossAgent: true, RemoteMachinesOnly: true, AlwaysLoad: true},
		},
	}), nil
}

func TestL99CrossAcpRemoteToolsOfficialInstructionsAndRemoteSubagent(t *testing.T) {
	ctx := context.Background()
	homeConv := newL96MiniConvNode("node-home")
	gpuConv := newL96MiniConvNode("node-gpu-1")

	_, homeHTTP := conversationsv1connect.NewConversationsServiceHandler(homeConv)
	_, gpuHTTP := conversationsv1connect.NewConversationsServiceHandler(gpuConv)
	convSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(node.HeaderTargetNode) == "node-gpu-1" {
			gpuHTTP.ServeHTTP(w, r)
			return
		}
		homeHTTP.ServeHTTP(w, r)
	}))
	defer convSrv.Close()

	routedCli := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if tNode := node.TargetNodeFrom(req.Context()); tNode != "" && tNode != node.LocalID {
				req = req.Clone(req.Context())
				req.Header.Set(node.HeaderTargetNode, tNode)
			}
			return http.DefaultTransport.RoundTrip(req)
		}),
	}
	convCli := conversationsv1connect.NewConversationsServiceClient(routedCli, convSrv.URL)

	hMux := http.NewServeMux()
	hp, hh := harnessv1connect.NewHarnessServiceHandler(l99FullCatalogHarnessStub{})
	lp, lh := loomnetv1connect.NewLoomNetServiceHandler(&l96LoomStub{})
	hMux.Handle(hp, hh)
	hMux.Handle(lp, lh)
	hSrv := httptest.NewServer(hMux)
	defer hSrv.Close()

	var host *Handler
	remoteHost := &l96RemoteHostStub{
		onStartTurn: func(_ context.Context, _ *acphostv1.StartTurnRequest) {
			go func() {
				time.Sleep(25 * time.Millisecond)
				_, _ = host.WakeConversation(context.Background(), connect.NewRequest(&acphostv1.WakeConversationRequest{
					ConversationId: "conv-cc-official",
					Source:         "subagent-report",
					SourceLabel:    "Remote Audit",
					Text:           subagentNotification("Remote Audit", subagentOutcome{status: subagentFinished, report: "verified on node-gpu-1"}),
				}))
			}()
		},
	}

	var err error
	host, err = NewHandler(t.TempDir(), Options{
		Env:           plugin.RuntimeEnv{NodeID: "node-home"},
		ConvClient:    convCli,
		HarnessClient: harnessv1connect.NewHarnessServiceClient(hSrv.Client(), hSrv.URL),
		LoomNetClient: loomnetv1connect.NewLoomNetServiceClient(hSrv.Client(), hSrv.URL),
		RemoteHostClient: func(targetNode string) acp_hostv1connect.AcpHostServiceClient {
			if targetNode == "node-gpu-1" {
				return remoteHost
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	_, err = convCli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-cc-official",
		Title:                "Claude Official Multi-Machine",
		Runtime:              "claude-code",
		RuntimeName:          "Claude Code",
		AccessibleMachineIds: []string{"node-gpu-1"},
		RemoteWorkspaces:     []*commonv1.MachinePath{{NodeId: "node-gpu-1", Path: "/srv/app"}},
	}))
	if err != nil {
		t.Fatal(err)
	}

	host.toolSwitchMu.Lock()
	for _, cid := range []string{"conv-vtl-native", "conv-pi-direct", "conv-cc-official"} {
		host.toolSwitches[cid] = &cachedToolSwitches{disabled: map[string]bool{}}
	}
	host.toolSwitchMu.Unlock()
	invoker := &harnessMCPInvoker{host: host}

	// 1. Vantaloom Native Agent: 0 `vantaloom_remote_*` tools ("one tool per job").
	acpVtl, _, _, unbindVtl, _ := host.mcpBridge.BindSession("conv-vtl-native", "node-home")
	defer unbindVtl()
	host.setMountScope(acpVtl.ServerID, mountScope{hasRemoteMachines: true})
	vtlTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpVtl.ServerID, ConversationID: "conv-vtl-native"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ts := range vtlTools {
		if strings.HasPrefix(ts.Name, "vantaloom_remote_") {
			t.Fatalf("Vantaloom Native Agent must never receive duplicate %s", ts.Name)
		}
	}

	// 2. Pi Direct Endpoint (`extra` has `vantaloom_exec` / `vantaloom_process_*`): gets remote file tools, NO duplicate remote_exec!
	acpPi, _, _, unbindPi, _ := host.mcpBridge.BindSession("conv-pi-direct", "node-home")
	defer unbindPi()
	host.setMountScope(acpPi.ServerID, mountScope{
		crossAgentOnly:    true,
		hasRemoteMachines: true,
		extra:             omitSet([]string{"vantaloom_exec", "vantaloom_process_output", "vantaloom_process_input", "vantaloom_process_kill"}),
	})
	piTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpPi.ServerID, ConversationID: "conv-pi-direct"})
	if err != nil {
		t.Fatal(err)
	}
	var piNames []string
	for _, ts := range piTools {
		piNames = append(piNames, ts.Name)
	}
	if !slices.Contains(piNames, "vantaloom_remote_read") || slices.Contains(piNames, "vantaloom_remote_exec") || slices.Contains(piNames, "vantaloom_remote_subagent") {
		t.Fatalf("unexpected Pi direct tool set: %v", piNames)
	}

	// 3. 3rd-Party Official Subscription (`claude-code` / `codex` / `antigravity`):
	//    - Gets full `vantaloom_remote_read/write/edit/search/exec/process_*/subagent` + `vantaloom_transfer_file`;
	//    - User prompt stays 100% untouched (`turnContextText == ""`);
	//    - MCP HTTP `initialize` returns `"instructions"` with authorized remote machine roster & `vtl` CLI syntax!
	acpCC, httpCC, _, unbindCC, _ := host.mcpBridge.BindSession("conv-cc-official", "node-home")
	defer unbindCC()
	host.setConvRemoteScope("conv-cc-official", []string{"node-gpu-1"}, []*commonv1.MachinePath{{NodeId: "node-gpu-1", Path: "/srv/app"}})
	host.setMountScope(acpCC.ServerID, mountScope{official: true, noHostSubagents: true, hasRemoteMachines: true})

	ccTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpCC.ServerID, ConversationID: "conv-cc-official"})
	if err != nil {
		t.Fatal(err)
	}
	var ccNames []string
	for _, ts := range ccTools {
		ccNames = append(ccNames, ts.Name)
	}
	for _, want := range []string{
		"vantaloom_remote_read", "vantaloom_remote_write", "vantaloom_remote_edit", "vantaloom_remote_search",
		"vantaloom_remote_exec", "vantaloom_remote_process_output", "vantaloom_remote_process_input", "vantaloom_remote_process_kill",
		"vantaloom_remote_subagent", "vantaloom_transfer_file",
	} {
		if !slices.Contains(ccNames, want) {
			t.Fatalf("3rd-party official mount missing %s in %v", want, ccNames)
		}
	}

	initReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpCC.URL, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	initReq.Header.Set("Content-Type", "application/json")
	for _, h := range httpCC.Headers {
		initReq.Header.Set(h.Name, h.Value)
	}
	initResp, err := http.DefaultClient.Do(initReq)
	if err != nil {
		t.Fatal(err)
	}
	defer initResp.Body.Close()
	rawInit, _ := io.ReadAll(initResp.Body)
	if !strings.Contains(string(rawInit), `"instructions"`) || !strings.Contains(string(rawInit), `GPUCluster`) || !strings.Contains(string(rawInit), `vtl exec -m`) {
		t.Fatalf("expected MCP initialize instructions to include authorized remote machine roster and vtl CLI, got: %s", string(rawInit))
	}

	// 4. `vantaloom_remote_subagent` capability rejects local machine and executes remote foreground sub-agent on `node-gpu-1`!
	capHandler := NewCapabilityHandler(host)
	localRej, err := capHandler.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-cc-official",
		ToolName:       remoteSubagentToolName,
		ArgumentsJson:  `{"machine":"local","prompt":"check local"}`,
	}))
	if err != nil || !localRej.Msg.GetIsError() {
		t.Fatalf("expected local machine to be rejected on vantaloom_remote_subagent, got err=%v msg=%+v", err, localRej)
	}

	remSubRes, err := capHandler.InvokeCapabilityTool(ctx, connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-cc-official",
		ToolName:       remoteSubagentToolName,
		ArgumentsJson:  `{"machine":"node-gpu-1","description":"Remote Audit","prompt":"verify GPU cluster"}`,
	}))
	if err != nil || remSubRes.Msg.GetIsError() {
		t.Fatalf("vantaloom_remote_subagent failed: err=%v msg=%s", err, remSubRes.Msg.GetContentText())
	}
	if !strings.Contains(remSubRes.Msg.GetContentText(), "verified on node-gpu-1") {
		t.Fatalf("expected remote sub-agent report in output, got: %s", remSubRes.Msg.GetContentText())
	}
	t.Run("managed batch over MCP", func(t *testing.T) {
		const parent = "conv-cc-official"
		if err := host.registerManaged(parent, "example"); err != nil {
			t.Fatal(err)
		}
		started := make(chan string, 8)
		remoteHost.onStartTurn = func(_ context.Context, q *acphostv1.StartTurnRequest) {
			started <- q.ConversationId
		}
		tc := acp.ToolCallContext{ServerID: acpCC.ServerID, ConversationID: parent, ToolCallID: "call"}
		host.setMountScope(tc.ServerID, mountScope{batchPrefix: "example", crossAgentOnly: true, hasRemoteMachines: true, noHostSubagents: true})
		tools, err := invoker.ListTools(ctx, tc)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		if !slices.Contains(names, "example_dispatch") || slices.Contains(names, remoteSubagentToolName) {
			t.Fatal("inconsistent dispatch tools", names)
		}
		session := &managedACPSession{host: host, conversationID: parent, mcpServerID: tc.ServerID, activeTurn: &turnState{
			reqSnap:   &acphostv1.StartTurnRequest{ConversationId: parent},
			openTools: map[string]*trackedToolEvent{"call": {eventID: "dispatch-event"}},
		}}
		host.sessMu.Lock()
		host.sessions[parent] = session
		host.sessMu.Unlock()
		defer func() { host.sessMu.Lock(); delete(host.sessions, parent); host.sessMu.Unlock() }()
		tasks := make([]acp.SubagentRunParams, 8)
		for i := range tasks {
			tasks[i].Prompt = "review"
		}
		data, _ := json.Marshal(batchInput{Machine: "node-gpu-1", Tasks: tasks})
		reply, err := invoker.CallTool(ctx, tc, "example_dispatch", data)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(reply.Content[0].Text, "Do not poll or resend") {
			t.Fatal("missing guidance")
		}
		timeout := time.After(5 * time.Second)
		for range tasks {
			select {
			case id := <-started:
				if rec := host.subagents.get(id); rec == nil || rec.parentEventID != "dispatch-event" || rec.waiter != nil {
					t.Fatal("lost dispatch relation")
				}
			case <-timeout:
				t.Fatal("missing child", reply.Content[0].Text)
			}
		}
	})
}
