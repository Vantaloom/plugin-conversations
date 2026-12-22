package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/sdk/go/node"
)

type multiNodeStore struct {
	nodes   map[string]*fakeStore
	offline map[string]bool
}

func newMultiNodeStore(selfID string) *multiNodeStore {
	return &multiNodeStore{
		nodes: map[string]*fakeStore{
			selfID: newFakeStore(),
		},
		offline: map[string]bool{},
	}
}

func (m *multiNodeStore) storeFor(ctx context.Context, selfID string) (*fakeStore, string, error) {
	tNode := node.TargetNodeFrom(ctx)
	if node.IsLocal(tNode, selfID) {
		tNode = selfID
	}
	if m.offline[tNode] {
		return nil, tNode, connect.NewError(connect.CodeUnavailable, errors.New("node offline"))
	}
	st := m.nodes[tNode]
	if st == nil {
		return nil, tNode, connect.NewError(connect.CodeNotFound, errors.New("unknown node "+tNode))
	}
	return st, tNode, nil
}

type routedMultiStore struct {
	selfID string
	fleet  *multiNodeStore
}

func (r *routedMultiStore) GetConversation(ctx context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.GetConversation(ctx, req)
}

func (r *routedMultiStore) ListConversations(ctx context.Context, req *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.ListConversations(ctx, req)
}

func (r *routedMultiStore) GetTimelineIndex(ctx context.Context, req *connect.Request[conversationsv1.GetTimelineIndexRequest]) (*connect.Response[conversationsv1.GetTimelineIndexResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.GetTimelineIndex(ctx, req)
}

func (r *routedMultiStore) ListRounds(ctx context.Context, req *connect.Request[conversationsv1.ListRoundsRequest]) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.ListRounds(ctx, req)
}

func (r *routedMultiStore) GetRoundEvents(ctx context.Context, req *connect.Request[conversationsv1.GetRoundEventsRequest]) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.GetRoundEvents(ctx, req)
}

func (r *routedMultiStore) ReadConversationBlob(ctx context.Context, req *connect.Request[conversationsv1.ReadConversationBlobRequest]) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.ReadConversationBlob(ctx, req)
}

func (r *routedMultiStore) AppendQueuedPrompt(ctx context.Context, req *connect.Request[conversationsv1.AppendQueuedPromptRequest]) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.AppendQueuedPrompt(ctx, req)
}

func (r *routedMultiStore) ForkConversation(ctx context.Context, req *connect.Request[conversationsv1.ForkConversationRequest]) (*connect.Response[conversationsv1.ForkConversationResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.ForkConversation(ctx, req)
}

func (r *routedMultiStore) CreateConversation(ctx context.Context, req *connect.Request[conversationsv1.CreateConversationRequest]) (*connect.Response[conversationsv1.CreateConversationResponse], error) {
	st, nID, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	res, cErr := st.CreateConversation(ctx, req)
	if cErr == nil && res.Msg.GetConversation() != nil {
		st.mu.Lock()
		if c := st.convs[res.Msg.GetConversation().GetId()]; c != nil {
			c.NodeId = nID
			res.Msg.Conversation = proto.Clone(c).(*conversationsv1.ConversationItem)
		}
		st.mu.Unlock()
	}
	return res, cErr
}

func (r *routedMultiStore) UpdateConversation(ctx context.Context, req *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	st, _, err := r.fleet.storeFor(ctx, r.selfID)
	if err != nil {
		return nil, err
	}
	return st.UpdateConversation(ctx, req)
}

type routedWaker struct {
	mu    sync.Mutex
	calls []struct {
		targetNode string
		req        *acphostv1.WakeConversationRequest
	}
}

func (w *routedWaker) WakeConversation(ctx context.Context, req *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error) {
	w.mu.Lock()
	w.calls = append(w.calls, struct {
		targetNode string
		req        *acphostv1.WakeConversationRequest
	}{targetNode: node.TargetNodeFrom(ctx), req: req.Msg})
	w.mu.Unlock()
	return connect.NewResponse(&acphostv1.WakeConversationResponse{Delivery: "woke"}), nil
}

type fakeLoomFleet struct {
	machines []*loomnetv1.LoomMachineNode
}

func (f *fakeLoomFleet) GetFleetSnapshot(_ context.Context, _ *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return connect.NewResponse(&loomnetv1.GetFleetSnapshotResponse{
		Snapshot: &loomnetv1.LoomNetSnapshot{Machines: f.machines},
	}), nil
}

// L96 SH-7: verifies cross-machine whoami, fail-closed authorizeMachineTarget, session_list "*" fan-out + offline note
// + machine-qualified deep links, session_events auto-probe, cross-OS remote session_create + subset-checked accessible_machines,
// cross-machine session_fork, and cross-machine session_send (from_machine) + cross-node SettleWatch!
func TestL96CrossMachineOrchestrationSuite(t *testing.T) {
	const selfID = "node-home"
	fleet := newMultiNodeStore(selfID)
	fleet.nodes["node-linux-a"] = newFakeStore()
	fleet.nodes["node-offline-b"] = newFakeStore()
	fleet.nodes["node-secret-c"] = newFakeStore()
	fleet.offline["node-offline-b"] = true

	store := &routedMultiStore{selfID: selfID, fleet: fleet}
	waker := &routedWaker{}
	h, err := NewHandler(store, waker, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.settle.confirmDelay = 25 * time.Millisecond
	h.Configure(Config{
		SelfNodeID: selfID,
		LoomNet: &fakeLoomFleet{
			machines: []*loomnetv1.LoomMachineNode{
				{Id: "node-home", Name: "HomePC", Os: "windows", IsSelf: true, Online: true},
				{Id: "node-linux-a", Name: "GPUBox", Os: "linux", Online: true},
				{Id: "node-offline-b", Name: "LaptopB", Os: "darwin", Online: false},
				{Id: "node-secret-c", Name: "SecretServer", Os: "linux", Online: true},
			},
		},
	})

	me := session("conv-me", "Main Coordinator")
	me.NodeId = selfID
	me.AccessibleMachineIds = []string{"node-linux-a", "node-offline-b"}
	me.RemoteWorkspaces = []*commonv1.MachinePath{{NodeId: "node-linux-a", Path: "/srv/train"}}
	fleet.nodes[selfID].put(me)

	remSess := session("conv-rem-1", "Remote Trainer")
	remSess.NodeId = "node-linux-a"
	remSess.RoundCount = 1
	fleet.nodes["node-linux-a"].put(remSess)
	fleet.nodes["node-linux-a"].rounds["conv-rem-1"] = []*conversationsv1.RoundSummary{
		{
			RoundId:    "r-rem-0",
			RoundIndex: 0,
			LeadEvent:  &conversationsv1.ConversationEventItem{Id: "u1", Kind: "user", Title: "train model"},
			FinalReply: &conversationsv1.ConversationEventItem{Id: "a1", Kind: "assistant", Title: "accuracy 99.1%"},
		},
	}
	fleet.nodes["node-secret-c"].put(session("conv-sec", "Secret"))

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

	// 1. whoami includes machine and accessible_machines.
	who, isErr := call("vantaloom_whoami", `{}`)
	if isErr || !strings.Contains(who, "machine: node-home") || !strings.Contains(who, "accessible_machines: node-linux-a, node-offline-b") {
		t.Fatalf("whoami failed: isErr=%v\n%s", isErr, who)
	}

	// 2. Unauthorized machine fails closed across tools (even by display name "SecretServer").
	for _, tool := range []string{"vantaloom_session_list", "vantaloom_session_events", "vantaloom_session_send", "vantaloom_session_create"} {
		out, isErr := call(tool, `{"machine":"SecretServer","session_id":"conv-sec","message":"hi","title":"x"}`)
		if !isErr || !strings.Contains(out, "accessible_machine_ids") {
			t.Fatalf("%s must fail closed for unauthorized machine, got isErr=%v out=%q", tool, isErr, out)
		}
	}

	// 3. session_list with machine="*" fans out concurrently, emits vantaloom://machines/... deep links, and notes offline nodes!
	listAll, isErr := call("vantaloom_session_list", `{"machine":"*"}`)
	if isErr {
		t.Fatalf("session_list *: %s", listAll)
	}
	for _, want := range []string{
		"vantaloom://sessions/conv-me",
		"vantaloom://machines/node-linux-a/sessions/conv-rem-1",
		"Note: skipped unreachable machines: node-offline-b",
	} {
		if !strings.Contains(listAll, want) {
			t.Fatalf("session_list * missing %q:\n%s", want, listAll)
		}
	}

	// 4. session_events auto-probes accessible_machine_ids when machine is omitted, and emits machine-qualified round links!
	evs, isErr := call("vantaloom_session_events", `{"session_id":"conv-rem-1"}`)
	if isErr || !strings.Contains(evs, "vantaloom://machines/node-linux-a/sessions/conv-rem-1/rounds/r-rem-0") {
		t.Fatalf("session_events auto-probe failed: isErr=%v\n%s", isErr, evs)
	}

	// 5. session_create on remote machine by display name ("GPUBox") accepts POSIX paths on Windows without os.Stat,
	// and rejects subset violations in accessible_machines!
	badCreate, isErr := call("vantaloom_session_create", `{"machine":"GPUBox","title":"Bad","accessible_machines":["node-secret-c"]}`)
	if !isErr || !strings.Contains(badCreate, "accessible_machine_ids") {
		t.Fatalf("expected subset violation on session_create, got: isErr=%v %q", isErr, badCreate)
	}
	okCreate, isErr := call("vantaloom_session_create", `{"machine":"GPUBox","title":"Worker 2","folders":["/opt/nonexistent-locally/project"]}`)
	if isErr || !strings.Contains(okCreate, "vantaloom://machines/node-linux-a/sessions/") {
		t.Fatalf("remote session_create failed: isErr=%v\n%s", isErr, okCreate)
	}

	// 6. Cross-machine session_fork (from node-linux-a to node-home).
	forkOut, isErr := call("vantaloom_session_fork", `{"machine":"node-linux-a","session_id":"conv-rem-1","target_machine":"node-home","title":"Local Fork"}`)
	if isErr || !strings.Contains(forkOut, "forked:") {
		t.Fatalf("cross-machine fork failed: isErr=%v\n%s", isErr, forkOut)
	}

	// 7. Cross-machine session_send carries `from_machine="node-home"` and cross-node SettleWatch fires `<session-notice ... from_machine="node-linux-a">`!
	sendOut, isErr := call("vantaloom_session_send", `{"machine":"node-linux-a","session_id":"conv-rem-1","message":"run eval","notify_on_response":true}`)
	if isErr || !strings.Contains(sendOut, "Subscribed:") {
		t.Fatalf("cross-machine send failed: isErr=%v\n%s", isErr, sendOut)
	}
	waker.mu.Lock()
	if len(waker.calls) != 1 || waker.calls[0].targetNode != "node-linux-a" || !strings.Contains(waker.calls[0].req.GetText(), `from_machine="node-home"`) {
		t.Fatalf("expected cross-node WakeConversation with from_machine, got: %+v", waker.calls)
	}
	waker.mu.Unlock()

	// Simulate remote session settling via reconcile!
	h.settle.reconcile(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	var gotNotice string
	for time.Now().Before(deadline) {
		waker.mu.Lock()
		for _, c := range waker.calls {
			if c.req.GetConversationId() == "conv-me" && c.req.GetSource() == sourceSessionNotice {
				gotNotice = c.req.GetText()
			}
		}
		waker.mu.Unlock()
		if gotNotice != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(gotNotice, `from_machine="node-linux-a"`) || !strings.Contains(gotNotice, "accuracy 99.1%") {
		t.Fatalf("expected cross-node settle notice with from_machine and last reply, got:\n%s", gotNotice)
	}
}
