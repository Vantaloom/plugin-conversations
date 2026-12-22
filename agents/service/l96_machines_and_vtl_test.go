package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/plugin"
)

type l96MiniConvNode struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	nodeID string
	mu     sync.Mutex
	seq    int
	convs  map[string]*conversationsv1.ConversationItem
	rounds map[string][]*conversationsv1.RoundSummary
	events map[string][]*conversationsv1.ConversationEventItem
}

func newL96MiniConvNode(nodeID string) *l96MiniConvNode {
	return &l96MiniConvNode{
		nodeID: nodeID,
		convs:  map[string]*conversationsv1.ConversationItem{},
		rounds: map[string][]*conversationsv1.RoundSummary{},
		events: map[string][]*conversationsv1.ConversationEventItem{},
	}
}

func (n *l96MiniConvNode) CreateConversation(_ context.Context, req *connect.Request[conversationsv1.CreateConversationRequest]) (*connect.Response[conversationsv1.CreateConversationResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	id := req.Msg.GetConversationId()
	if id == "" {
		n.seq++
		id = fmt.Sprintf("conv-%s-%d", n.nodeID, n.seq)
	}
	item := &conversationsv1.ConversationItem{
		Id:                   id,
		Title:                req.Msg.GetTitle(),
		NodeId:               n.nodeID,
		Runtime:              req.Msg.GetRuntime(),
		RuntimeName:          req.Msg.GetRuntimeName(),
		ParentConversationId: req.Msg.GetParentConversationId(),
		ParentEventId:        req.Msg.GetParentEventId(),
		ParentNodeId:         req.Msg.GetParentNodeId(),
		WorkspaceRoots:       slices.Clone(req.Msg.GetWorkspaceRoots()),
		AccessibleMachineIds: slices.Clone(req.Msg.GetAccessibleMachineIds()),
		RemoteWorkspaces:     slices.Clone(req.Msg.GetRemoteWorkspaces()),
	}
	n.convs[id] = item
	return connect.NewResponse(&conversationsv1.CreateConversationResponse{Conversation: item}), nil
}

func (n *l96MiniConvNode) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	n.mu.Lock()
	c := n.convs[req.Msg.GetConversationId()]
	n.mu.Unlock()
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{Conversation: c}), nil
}

func (n *l96MiniConvNode) UpdateConversation(_ context.Context, req *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.convs[req.Msg.GetConversationId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	if req.Msg.SubagentStatus != nil {
		c.SubagentStatus = req.Msg.GetSubagentStatus()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{Conversation: c}), nil
}

func (n *l96MiniConvNode) SendMessage(_ context.Context, req *connect.Request[conversationsv1.SendMessageRequest]) (*connect.Response[conversationsv1.SendMessageResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seq++
	rid := fmt.Sprintf("round-%d", n.seq)
	rs := &conversationsv1.RoundSummary{RoundId: rid, RoundIndex: uint32(len(n.rounds[req.Msg.GetConversationId()]))}
	n.rounds[req.Msg.GetConversationId()] = append(n.rounds[req.Msg.GetConversationId()], rs)
	return connect.NewResponse(&conversationsv1.SendMessageResponse{Round: rs}), nil
}

func (n *l96MiniConvNode) ListRounds(_ context.Context, req *connect.Request[conversationsv1.ListRoundsRequest]) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return connect.NewResponse(&conversationsv1.ListRoundsResponse{Rounds: slices.Clone(n.rounds[req.Msg.GetConversationId()])}), nil
}

func (n *l96MiniConvNode) AppendConversationEvent(_ context.Context, req *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	ev := req.Msg.GetEvent().CloneVT()
	n.events[req.Msg.GetConversationId()] = append(n.events[req.Msg.GetConversationId()], ev)
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{Event: ev}), nil
}

func (n *l96MiniConvNode) PatchConversationEvent(_ context.Context, req *connect.Request[conversationsv1.PatchConversationEventRequest]) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ev := range n.events[req.Msg.GetConversationId()] {
		if ev.GetId() == req.Msg.GetEventId() {
			if req.Msg.Title != nil {
				ev.Title = req.Msg.GetTitle()
			}
			if req.Msg.Detail != nil {
				ev.Detail = req.Msg.GetDetail()
			}
			if req.Msg.Status != nil {
				ev.Status = req.Msg.GetStatus()
			}
			if req.Msg.PayloadJson != nil {
				ev.PayloadJson = req.Msg.GetPayloadJson()
			}
		}
	}
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{}), nil
}

func (n *l96MiniConvNode) GetRoundEvents(_ context.Context, req *connect.Request[conversationsv1.GetRoundEventsRequest]) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []*conversationsv1.ConversationEventItem
	for _, ev := range n.events[req.Msg.GetConversationId()] {
		if req.Msg.GetRoundId() == "" || ev.GetRoundId() == req.Msg.GetRoundId() {
			out = append(out, ev.CloneVT())
		}
	}
	return connect.NewResponse(&conversationsv1.GetRoundEventsResponse{Events: out}), nil
}

type l96LoomStub struct {
	loomnetv1connect.UnimplementedLoomNetServiceHandler
}

func (l *l96LoomStub) GetFleetSnapshot(_ context.Context, _ *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{
		Snapshot: &loomnetv1.LoomNetSnapshot{
			Machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "HomeBox", Os: "windows", IsSelf: true, Online: true},
				{Id: "node-gpu-1", Name: "GPUCluster", Os: "linux", Online: true},
			},
		},
	}), nil
}

type l96HarnessStub struct {
	harnessv1connect.UnimplementedHarnessServiceHandler
	mu       sync.Mutex
	lastCall *harnessv1.CallCapabilityToolRequest
}

func (s *l96HarnessStub) ListCapabilityTools(_ context.Context, _ *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{
		StaticSystemContract: "test contract",
		PrefixSha256:         "abc",
		Tools: []*harnessv1.CapabilityToolDescriptor{
			{Name: "vantaloom_whoami", Title: "Whoami", ReadOnly: true, CrossAgent: true, AlwaysLoad: true, InputSchemaJson: `{"type":"object","properties":{}}`},
			{Name: "vantaloom_remote_read", Title: "Remote Read", ReadOnly: true, CrossAgent: true, AlwaysLoad: true, RemoteMachinesOnly: true, InputSchemaJson: `{"type":"object","properties":{"path":{"type":"string"},"machine":{"type":"string"}}}`},
			{Name: "vantaloom_remote_search", Title: "Remote Search", ReadOnly: true, CrossAgent: true, AlwaysLoad: true, RemoteMachinesOnly: true, InputSchemaJson: `{"type":"object","properties":{"pattern":{"type":"string"},"machine":{"type":"string"}}}`},
		},
	}), nil
}

func (s *l96HarnessStub) CallCapabilityTool(_ context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	s.mu.Lock()
	s.lastCall = req.Msg
	s.mu.Unlock()
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{
		ContentText: "edited remote file",
		Changes: []*harnessv1.CapabilityToolFileChange{
			{
				Path:        "machine://node-gpu-1/workspace/app.py",
				NodeId:      "node-gpu-1",
				Kind:        "modified",
				UnifiedDiff: "@@ -1 +1 @@\n-print(1)\n+print(2)\n",
				Additions:   1,
				Deletions:   1,
				MutationId:  "mut-99",
			},
		},
	}), nil
}

type l96RemoteHostStub struct {
	acp_hostv1connect.AcpHostServiceClient
	onStartTurn func(ctx context.Context, req *acphostv1.StartTurnRequest)
}

func (r *l96RemoteHostStub) ListAgentRuntimes(_ context.Context, _ *connect.Request[acphostv1.ListAgentRuntimesRequest]) (*connect.Response[acphostv1.ListAgentRuntimesResponse], error) {
	return connect.NewResponse(&acphostv1.ListAgentRuntimesResponse{}), nil
}

func (r *l96RemoteHostStub) StartTurn(ctx context.Context, req *connect.Request[acphostv1.StartTurnRequest]) (*connect.Response[acphostv1.StartTurnResponse], error) {
	if r.onStartTurn != nil {
		r.onStartTurn(ctx, req.Msg)
	}
	return connect.NewResponse(&acphostv1.StartTurnResponse{}), nil
}

func TestL96MachinesTurnContextDynamicMountAndVtlLoopbackDiffProjection(t *testing.T) {
	ctx := context.Background()

	homeConvNode := newL96MiniConvNode("node-home")
	gpuConvNode := newL96MiniConvNode("node-gpu-1")

	_, homeConvHTTP := conversationsv1connect.NewConversationsServiceHandler(homeConvNode)
	_, gpuConvHTTP := conversationsv1connect.NewConversationsServiceHandler(gpuConvNode)
	convSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(node.HeaderTargetNode) == "node-gpu-1" {
			gpuConvHTTP.ServeHTTP(w, r)
			return
		}
		homeConvHTTP.ServeHTTP(w, r)
	}))
	defer convSrv.Close()

	routedHTTPCli := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if tNode := node.TargetNodeFrom(req.Context()); tNode != "" && tNode != node.LocalID {
				req = req.Clone(req.Context())
				req.Header.Set(node.HeaderTargetNode, tNode)
			}
			return http.DefaultTransport.RoundTrip(req)
		}),
	}
	convCli := conversationsv1connect.NewConversationsServiceClient(routedHTTPCli, convSrv.URL)

	hStub := &l96HarnessStub{}
	hMux := http.NewServeMux()
	hPath, hHTTP := harnessv1connect.NewHarnessServiceHandler(hStub)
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

	var host *Handler
	remoteHost := &l96RemoteHostStub{
		onStartTurn: func(_ context.Context, _ *acphostv1.StartTurnRequest) {
			go func() {
				time.Sleep(25 * time.Millisecond)
				_, _ = host.WakeConversation(context.Background(), connect.NewRequest(&acphostv1.WakeConversationRequest{
					ConversationId: "conv-parent",
					Source:         "subagent-report",
					SourceLabel:    "GPU Check",
					Text:           subagentNotification("GPU Check", subagentOutcome{status: subagentFinished, report: "CUDA 12.8 ready on node-gpu-1"}),
				}))
			}()
		},
	}

	var err error
	host, err = NewHandler(t.TempDir(), Options{
		Env:           plugin.RuntimeEnv{NodeID: "node-home"},
		ConvClient:    convCli,
		HarnessClient: harnessCli,
		LoomNetClient: loomCli,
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

	// 1. SH-5: 0 local roots (`machine://node-gpu-1/workspace/repo`) -> localRoots is empty!
	localRoots, remoteMounts, remoteNodes := node.PartitionWorkspaces(
		[]string{"machine://node-gpu-1/workspace/repo"},
		nil,
		host.env.EffectiveNodeID(),
	)
	if len(localRoots) != 0 || len(remoteMounts) != 1 || remoteMounts[0].GetPath() != "/workspace/repo" || !slices.Equal(remoteNodes, []string{"node-gpu-1"}) {
		t.Fatalf("unexpected partition: local=%v mounts=%+v nodes=%v", localRoots, remoteMounts, remoteNodes)
	}

	// 2. SH-8: <vantaloom_machines> zero-noise single-machine + SHA-256 fingerprint dedup + revocation notice!
	sess := &managedACPSession{
		host:           host,
		conversationID: "conv-single",
		trackMode:      acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT,
	}
	if txt0, tErr := sess.turnContextText(ctx, "hello"); tErr != nil || strings.Contains(txt0, "<vantaloom_machines>") {
		t.Fatalf("single-machine chat must inject 0 <vantaloom_machines> tokens, got err=%v txt=%q", tErr, txt0)
	}
	sess.accessibleMachines = []string{"node-gpu-1"}
	sess.remoteMounts = []*commonv1.MachinePath{{NodeId: "node-gpu-1", Path: "/workspace/repo"}}
	if txt1, tErr := sess.turnContextText(ctx, "check gpu"); tErr != nil || !strings.Contains(txt1, "<vantaloom_machines>") || !strings.Contains(txt1, `name="GPUCluster"`) || !strings.Contains(txt1, "os=linux") {
		t.Fatalf("expected <vantaloom_machines> block, got err=%v txt=%q", tErr, txt1)
	}
	if txt2, tErr := sess.turnContextText(ctx, "turn 2"); tErr != nil || strings.Contains(txt2, "<vantaloom_machines>") {
		t.Fatalf("unchanged fingerprint must inject 0 duplicate tokens, got: %q", txt2)
	}
	sess.accessibleMachines = nil
	sess.remoteMounts = nil
	if txt3, tErr := sess.turnContextText(ctx, "turn 3"); tErr != nil || !strings.Contains(txt3, "Remote machine access was removed") {
		t.Fatalf("expected revocation notice, got: %q", txt3)
	}

	// 3. SH-8: dynamic mountScope RemoteMachinesOnly filtering!
	host.toolSwitchMu.Lock()
	host.toolSwitches["conv-single"] = &cachedToolSwitches{disabled: map[string]bool{}}
	host.toolSwitches["conv-parent"] = &cachedToolSwitches{disabled: map[string]bool{}}
	host.toolSwitchMu.Unlock()
	acpSingle, _, _, unbindSingle, _ := host.mcpBridge.BindSession("conv-single", "node-home")
	defer unbindSingle()
	invoker := &harnessMCPInvoker{host: host}
	host.setMountScope(acpSingle.ServerID, mountScope{crossAgentOnly: true, hasRemoteMachines: false})
	singleTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpSingle.ServerID, ConversationID: "conv-single"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ts := range singleTools {
		if ts.Name == "vantaloom_remote_read" || ts.Name == "vantaloom_remote_search" {
			t.Fatalf("single-machine crossAgentOnly mount must NOT expose %s", ts.Name)
		}
	}
	host.setMountScope(acpSingle.ServerID, mountScope{crossAgentOnly: true, hasRemoteMachines: true})
	multiTools, err := invoker.ListTools(ctx, acp.ToolCallContext{ServerID: acpSingle.ServerID, ConversationID: "conv-single"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, ts := range multiTools {
		names = append(names, ts.Name)
	}
	if !slices.Contains(names, "vantaloom_remote_read") || !slices.Contains(names, "vantaloom_remote_search") {
		t.Fatalf("multi-machine crossAgentOnly mount must expose remote read/search, got %v", names)
	}

	// 4. SH-7: Cross-machine spawn_subagent authorization + ParentNodeId + foreground completion!
	_, _ = convCli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-parent",
		Title:                "Parent Session",
		Runtime:              "vantaloom",
		RuntimeName:          "Vantaloom",
		AccessibleMachineIds: []string{"node-gpu-1"},
		RemoteWorkspaces:     []*commonv1.MachinePath{{NodeId: "node-gpu-1", Path: "/workspace/repo"}},
	}))
	sentParent, err := convCli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-parent",
		Text:           "Run GPU check and edit app.py",
	}))
	if err != nil {
		t.Fatal(err)
	}
	roundID := sentParent.Msg.GetRound().GetRoundId()

	if _, badErr := host.runSubagent(ctx, subagentSpec{
		parentID: "conv-parent", parentEventID: "ev-tool-1",
		template: &acphostv1.StartTurnRequest{RuntimeId: "vantaloom"},
		title:    "Bad Subagent", prompt: "do evil", machine: "node-unauthorized",
	}); badErr == nil || !strings.Contains(badErr.Error(), "accessible_machine_ids") {
		t.Fatalf("expected fail-closed refusal for unauthorized spawn_subagent machine, got: %v", badErr)
	}

	subRes, err := host.runSubagent(ctx, subagentSpec{
		parentID: "conv-parent", parentEventID: "ev-tool-1",
		template: &acphostv1.StartTurnRequest{RuntimeId: "vantaloom"},
		title:    "GPU Check", prompt: "verify cuda", machine: "GPUCluster", folders: []string{"/workspace/repo"},
	})
	if err != nil || subRes.Machine != "node-gpu-1" || subRes.Status != subagentFinished || !strings.Contains(subRes.Report, "CUDA 12.8 ready") {
		t.Fatalf("cross-machine runSubagent failed: err=%v res=%+v", err, subRes)
	}
	gpuConvNode.mu.Lock()
	remoteChild := gpuConvNode.convs[subRes.ConversationID]
	gpuConvNode.mu.Unlock()
	if remoteChild == nil || remoteChild.GetParentNodeId() != "node-home" {
		t.Fatalf("remote child conversation missing or parent_node_id != node-home: %+v", remoteChild)
	}

	// 5. SH-9: Loopback `/vtl/v1/whoami` & `/vtl/v1/invoke` + timeline assimilated tool row & unified diff projection + revocation!
	vtlBinDir := t.TempDir()
	vtlBinName := "vtl"
	if filepath.Separator == '\\' {
		vtlBinName = "vtl.exe"
	}
	if err := os.WriteFile(filepath.Join(vtlBinDir, vtlBinName), []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	host.extraBinDirs = []string{vtlBinDir}
	if gotDir := host.resolveVtlBinaryDir(); gotDir != vtlBinDir {
		t.Fatalf("resolveVtlBinaryDir = %q, want %q", gotDir, vtlBinDir)
	}

	sessURL, sessTok, unbindVtl, err := host.BindVtlSession("conv-parent")
	if err != nil {
		t.Fatal(err)
	}
	postVtl := func(path, tok, body string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, sessURL+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, body := postVtl("/vtl/v1/whoami", sessTok, `{}`); code != http.StatusOK || !strings.Contains(body, `"id":"node-gpu-1"`) {
		t.Fatalf("/vtl/v1/whoami failed: code=%d body=%s", code, body)
	}
	invPayload, _ := json.Marshal(acp.VtlInvokeRequest{
		ToolName:  "vantaloom_edit_file",
		Arguments: json.RawMessage(`{"machine":"node-gpu-1","path":"/workspace/app.py","old_string":"print(1)","new_string":"print(2)"}`),
	})
	if code, body := postVtl("/vtl/v1/invoke", sessTok, string(invPayload)); code != http.StatusOK || !strings.Contains(body, "edited remote file") || !strings.Contains(body, "mut-99") {
		t.Fatalf("/vtl/v1/invoke failed: code=%d body=%s", code, body)
	}

	roundEvs, err := convCli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "conv-parent",
		RoundId:        roundID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	foundProjectedDiff := false
	for _, ev := range roundEvs.Msg.GetEvents() {
		if strings.HasPrefix(ev.GetId(), "tc-vtl-") && ev.GetStatus() == "done" &&
			strings.Contains(ev.GetPayloadJson(), "machine://node-gpu-1/workspace/app.py") &&
			strings.Contains(ev.GetPayloadJson(), "+print(2)") {
			foundProjectedDiff = true
		}
	}
	if !foundProjectedDiff {
		t.Fatalf("expected assimilated vtl tool event + unified diff projected into round %s, got: %+v", roundID, roundEvs.Msg.GetEvents())
	}

	unbindVtl()
	if code, _ := postVtl("/vtl/v1/whoami", sessTok, `{}`); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after revocation, got %d", code)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
