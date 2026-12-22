package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
)

type errQueueMultiStore struct {
	*routedMultiStore
	failAppendNode string
	deniedNode     string
	replayedEvents []*conversationsv1.ConversationEventItem
}

func (s *errQueueMultiStore) SendMessage(_ context.Context, req *connect.Request[conversationsv1.SendMessageRequest]) (*connect.Response[conversationsv1.SendMessageResponse], error) {
	return connect.NewResponse(&conversationsv1.SendMessageResponse{
		Round: &conversationsv1.RoundSummary{RoundId: "replayed-round-1"},
	}), nil
}

func (s *errQueueMultiStore) AppendConversationEvent(_ context.Context, req *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	s.replayedEvents = append(s.replayedEvents, req.Msg.GetEvent().CloneVT())
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{}), nil
}

func (s *errQueueMultiStore) StopConversationRun(_ context.Context, _ *connect.Request[conversationsv1.StopConversationRunRequest]) (*connect.Response[conversationsv1.StopConversationRunResponse], error) {
	return connect.NewResponse(&conversationsv1.StopConversationRunResponse{}), nil
}

func (s *errQueueMultiStore) AppendQueuedPrompt(ctx context.Context, req *connect.Request[conversationsv1.AppendQueuedPromptRequest]) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error) {
	if s.failAppendNode != "" && req.Msg.GetMeta().GetTargetNodeId() == s.failAppendNode {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("queue disk full"))
	}
	return s.routedMultiStore.AppendQueuedPrompt(ctx, req)
}

func (s *errQueueMultiStore) GetConversation(ctx context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	if s.deniedNode != "" && req.Msg.GetTarget().GetNodeId() == s.deniedNode {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("machine access revoked"))
	}
	return s.routedMultiStore.GetConversation(ctx, req)
}

func TestL96R1CrossMachineForkPortabilityKeepLastNAndSettleFastFail(t *testing.T) {
	const selfID = "node-home"
	fleet := newMultiNodeStore(selfID)
	fleet.nodes["node-linux-a"] = newFakeStore()
	fleet.nodes["node-gpu-b"] = newFakeStore()

	store := &errQueueMultiStore{
		routedMultiStore: &routedMultiStore{selfID: selfID, fleet: fleet},
	}
	waker := &routedWaker{}
	h, err := NewHandler(store, waker, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.settle.confirmDelay = 15 * time.Millisecond
	h.Configure(Config{
		SelfNodeID: selfID,
		LoomNet: &fakeLoomFleet{
			machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "HomePC", Os: "windows", IsSelf: true, Online: true},
				{Id: "node-linux-a", Name: "GPUBox", Os: "linux", Online: true},
				{Id: "node-gpu-b", Name: "ClusterB", Os: "linux", Online: true},
			},
		},
	})

	me := session("conv-me", "Main")
	me.NodeId = selfID
	me.AccessibleMachineIds = []string{"node-linux-a", "node-gpu-b"}
	fleet.nodes[selfID].put(me)

	src := session("conv-src", "Source With Local Paths")
	src.NodeId = selfID
	src.Runtime = "derived-win-profile"
	src.ConnectionPoolKey = "win-local-pool-99"
	src.LaunchConfigJson = `{"version":1,"sourceKind":"derived","runtimeId":"derived-win-profile","baseRuntimeId":"vantaloom","executablePath":"C:\\Program Files\\agent.exe","resolvedBinaryPath":"C:\\Program Files\\agent.exe","proxyId":"local-proxy-1","trackMode":"custom_gateway"}`
	src.WorkspaceRoots = []string{`C:\Users\Alice\PrivateProj`, "machine://node-linux-a/srv/linux-work"}
	src.AccessibleMachineIds = []string{"node-linux-a", "node-gpu-b"}
	src.RemoteWorkspaces = []*commonv1.MachinePath{
		{NodeId: "node-gpu-b", Path: "/mnt/datasets", ReadOnly: true},
	}
	src.RoundCount = 3
	fleet.nodes[selfID].put(src)
	danglingBlob := &commonv1.BlobRef{Sha256: []byte("0123456789abcdef0123456789abcdef")}
	fleet.nodes[selfID].rounds["conv-src"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-0", RoundIndex: 0, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "step 1"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "ans 1"}},
		{RoundId: "r-1", RoundIndex: 1, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "step 2"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "ans 2", DetailBlob: danglingBlob, RawInputBlob: danglingBlob, RawOutputBlob: danglingBlob}},
		{RoundId: "r-2", RoundIndex: 2, LeadEvent: &conversationsv1.ConversationEventItem{Kind: "user", Title: "step 3"}, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "ans 3", DetailBlob: danglingBlob}},
	}

	call := func(tool, args string) (string, bool) {
		res, cErr := h.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
			ConversationId: "conv-me",
			ToolName:       tool,
			ArgumentsJson:  args,
		}))
		if cErr != nil {
			t.Fatal(cErr)
		}
		return res.Msg.GetContentText(), res.Msg.GetIsError()
	}

	// 1. H-02: AppendQueuedPrompt failure MUST propagate (never silently swallowed).
	store.failAppendNode = "node-linux-a"
	failOut, isErr := call("vantaloom_session_fork", `{"session_id":"conv-src","target_machine":"node-linux-a","keep_last_n_rounds":2}`)
	if !isErr || !strings.Contains(failOut, "queue disk full") {
		t.Fatalf("expected AppendQueuedPrompt error to propagate, got isErr=%v out=%q", isErr, failOut)
	}
	store.failAppendNode = ""

	// 2. H-02: Cross-machine fork strips ConnectionPoolKey & Windows ExecutablePath, resolves derived runtime to baseRuntimeId,
	// honors `keep_last_n_rounds: 2` (rounds #2–#3), and reports honestly!
	okOut, isErr := call("vantaloom_session_fork", `{"session_id":"conv-src","target_machine":"node-linux-a","keep_last_n_rounds":2,"title":"Linux Fork"}`)
	if isErr {
		t.Fatalf("cross-machine fork failed: %s", okOut)
	}
	if strings.Contains(okOut, "all 3 rounds copied") || !strings.Contains(okOut, "rounds #2–#3 (2 round(s))") {
		t.Fatalf("expected honest keep_last_n_rounds handoff summary, got:\n%s", okOut)
	}
	linuxStore := fleet.nodes["node-linux-a"]
	linuxStore.mu.Lock()
	created := linuxStore.creates[len(linuxStore.creates)-1]
	queuedNote := linuxStore.appended[len(linuxStore.appended)-1].GetItem().GetContent()
	linuxStore.mu.Unlock()

	if created.GetConnectionPoolKey() != "" {
		t.Fatalf("ConnectionPoolKey leaked across machines: %q", created.GetConnectionPoolKey())
	}
	if created.GetRuntime() != "vantaloom" {
		t.Fatalf("derived runtime was not normalized to baseRuntimeId vantaloom: %q", created.GetRuntime())
	}
	if strings.Contains(created.GetLaunchConfigJson(), "agent.exe") || strings.Contains(created.GetLaunchConfigJson(), "local-proxy-1") {
		t.Fatalf("machine-local executablePath/proxyId leaked in LaunchConfigJson: %s", created.GetLaunchConfigJson())
	}
	if strings.Contains(queuedNote, "step 1") || !strings.Contains(queuedNote, "step 2") || !strings.Contains(queuedNote, "step 3") {
		t.Fatalf("handoff envelope ignored keep_last_n_rounds=2:\n%s", queuedNote)
	}
	// [HIGH-8] Verify NO reverse privilege inversion (`node-home` NOT auto-injected into AccessibleMachineIds,
	// `C:\Users\Alice\PrivateProj` NOT auto-converted into RW RemoteWorkspaces, portable `node-gpu-b` preserved,
	// and target `node-linux-a` mount converted to local WorkspaceRoots)!
	for _, m := range created.GetAccessibleMachineIds() {
		if m == selfID || m == "node-linux-a" {
			t.Fatalf("SECURITY [HIGH-8]: crossMachineFork injected forbidden machine %q into dst AccessibleMachineIds: %v", m, created.GetAccessibleMachineIds())
		}
	}
	if len(created.GetAccessibleMachineIds()) != 1 || created.GetAccessibleMachineIds()[0] != "node-gpu-b" {
		t.Fatalf("expected portable machine node-gpu-b carried over, got %v", created.GetAccessibleMachineIds())
	}
	if len(created.GetWorkspaceRoots()) != 1 || created.GetWorkspaceRoots()[0] != "/srv/linux-work" {
		t.Fatalf("expected target node mount /srv/linux-work as dst local root, got %v", created.GetWorkspaceRoots())
	}
	if len(created.GetRemoteWorkspaces()) != 1 || created.GetRemoteWorkspaces()[0].GetNodeId() != "node-gpu-b" || !created.GetRemoteWorkspaces()[0].GetReadOnly() {
		t.Fatalf("SECURITY [HIGH-8]: unexpected dst RemoteWorkspaces (must not expose src local disk!): %+v", created.GetRemoteWorkspaces())
	}
	// [HIGH-8] Verify replayed events on dstNode have all srcNode BlobRefs stripped!
	if len(store.replayedEvents) == 0 {
		t.Fatal("expected replayed events on dstNode")
	}
	for _, ev := range store.replayedEvents {
		if ev.GetDetailBlob() != nil || ev.GetRawInputBlob() != nil || ev.GetRawOutputBlob() != nil {
			t.Fatalf("dangling srcNode BlobRef leaked onto dstNode replayed event: %+v", ev)
		}
	}

	// 3. H-04: SettleWatch fires reliably when a woken round (#2) finishes (`FinalReply != nil`) even if a subsequent
	// queued prompt immediately starts round #3 (`Running: true`)!
	remConv := session("conv-rem-busy", "Remote Worker")
	remConv.NodeId = "node-linux-a"
	remConv.RoundCount = 1
	linuxStore.put(remConv)
	linuxStore.rounds["conv-rem-busy"] = []*conversationsv1.RoundSummary{
		{RoundId: "r-base", RoundIndex: 0, EndedAtUnixMs: 1000, FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "old reply"}},
	}
	if out, isErr := call("vantaloom_session_send", `{"machine":"node-linux-a","session_id":"conv-rem-busy","message":"do task A","notify_on_response":true}`); isErr || !strings.Contains(out, "Subscribed:") {
		t.Fatalf("session_send failed: %v %s", isErr, out)
	}
	// Round #2 (`r-woken`) finished, AND round #3 (`r-next`) is ALREADY running (`Live: true`, `Running: true`)!
	linuxStore.mu.Lock()
	linuxStore.convs["conv-rem-busy"].Running = true
	linuxStore.convs["conv-rem-busy"].RoundCount = 3
	linuxStore.rounds["conv-rem-busy"] = append(linuxStore.rounds["conv-rem-busy"],
		&conversationsv1.RoundSummary{
			RoundId:       "r-woken",
			RoundIndex:    1,
			Live:          false,
			EndedAtUnixMs: 2000,
			FinalReply:    &conversationsv1.ConversationEventItem{Kind: "assistant", Title: "task A completed!"},
		},
		&conversationsv1.RoundSummary{
			RoundId:    "r-next",
			RoundIndex: 2,
			Live:       true,
		},
	)
	linuxStore.mu.Unlock()

	h.settle.reconcile(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	var wokeNotice string
	for time.Now().Before(deadline) {
		waker.mu.Lock()
		for _, c := range waker.calls {
			if c.req.GetConversationId() == "conv-me" && c.req.GetSource() == sourceSessionNotice {
				wokeNotice = c.req.GetText()
			}
		}
		waker.mu.Unlock()
		if wokeNotice != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(wokeNotice, "task A completed!") {
		t.Fatalf("expected settle notice for finished round r-woken despite round r-next running, got: %q", wokeNotice)
	}

	// 4. H-04: `CodePermissionDenied` on remote `GetConversation` fails fast and terminates the subscription!
	remDenied := session("conv-rem-denied", "Revoked Target")
	remDenied.NodeId = "node-linux-a"
	remDenied.Running = true
	linuxStore.put(remDenied)
	if _, isErr := call("vantaloom_session_send", `{"machine":"node-linux-a","session_id":"conv-rem-denied","notify_on_response":true}`); isErr {
		t.Fatal("subscribe failed")
	}
	waker.mu.Lock()
	beforeCalls := len(waker.calls)
	waker.mu.Unlock()

	store.deniedNode = "node-linux-a"
	h.settle.reconcile(context.Background())
	if h.settle.hasOnNode("conv-me", "node-linux-a", "conv-rem-denied") {
		t.Fatal("subscription must be terminated immediately on CodePermissionDenied")
	}
	waker.mu.Lock()
	afterCalls := len(waker.calls)
	lastNotice := waker.calls[afterCalls-1].req.GetText()
	waker.mu.Unlock()
	if afterCalls <= beforeCalls || !strings.Contains(lastNotice, "denied or revoked") {
		t.Fatalf("expected fast-fail denial notice, got: %q", lastNotice)
	}
	_ = commonv1.NodeTarget{}
}
