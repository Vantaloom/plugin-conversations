package service

import (
	"connectrpc.com/connect"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	acphost "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
)

type remoteCancelStub struct {
	rpc.AcpHostServiceClient
	confirmed bool
	empty     bool
	err       error
}

func (r *remoteCancelStub) CancelTurn(context.Context, *connect.Request[acphost.CancelTurnRequest]) (*connect.Response[acphost.CancelTurnResponse], error) {
	if r.empty || r.err != nil {
		return nil, r.err
	}
	return connect.NewResponse(&acphost.CancelTurnResponse{Cancelled: r.confirmed}), nil
}

func TestManagedStopRequiresRemoteConfirmation(t *testing.T) {
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	remote := &remoteCancelStub{}
	h.remoteHostClient = remote
	rec := foreground(h, "remote-child")
	rec.childNode = "other"
	for _, status := range []string{subagentRunning, subagentWaiting} {
		rec.status = status
		if h.stopSubagent(rec, "stop") == nil || rec.status != status || rec.stoppedByCaller {
			t.Fatal("unconfirmed cancellation marked stopped")
		}
	}
	remote.empty = true
	if h.stopSubagent(rec, "stop") == nil || rec.stoppedByCaller {
		t.Fatal("missing reply treated as cancellation")
	}
	remote.empty = false
	remote.err = context.DeadlineExceeded
	if h.stopSubagent(rec, "stop") == nil || rec.stoppedByCaller {
		t.Fatal("timeout treated as cancellation")
	}
	remote.err = nil
	remote.confirmed = true
	if err := h.stopSubagent(rec, "stop"); err != nil || rec.status != subagentStopped {
		t.Fatal("confirmed cancellation ignored", err)
	}
}

func TestManagedCommandTargets(t *testing.T) {
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	store, err := h.managedStore("parent", true)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err := reserveCommand(store, "selection", "selected", "a", "b"); !fresh || err != nil {
		t.Fatal(err)
	}
	if fresh, err := reserveCommand(store, "selection", "selected", "b", "a"); fresh || err != nil {
		t.Fatal("selection reordered", err)
	}
	if _, err := reserveCommand(store, "selection", "selected", "c"); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal("selection conflict ignored", err)
	}
	if _, err := reserveCommand(store, "selection", "tree"); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal("operation conflict ignored", err)
	}
}

func TestManagedCommandRestart(t *testing.T) {
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	store, err := h.managedStore("one", true)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err := reserveCommand(store, "op", "tree"); !fresh || err != nil {
		t.Fatal(err)
	}
	reboot := newLifecycleHandler(nil)
	reboot.dataDir = h.dataDir
	store, err = reboot.managedStore("one", false)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err := reserveCommand(store, "op", "tree"); fresh || err != nil {
		t.Fatal("replayed operation", err)
	}
	state, _ := store.Get()
	if len(state.Commands) != 1 || state.Commands[0].State != "unknown" {
		t.Fatal(state)
	}
}

func TestManagedRestartAndOutOfOrderReport(t *testing.T) {
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	if err := h.registerManaged("parent", "provider"); err != nil {
		t.Fatal(err)
	}
	rec := &subagentRec{childID: "child", parentID: "parent", childNode: "remote", parentEventID: "batch", status: subagentRunning}
	h.subagents.put(rec)
	if err := h.rememberChild(rec); err != nil {
		t.Fatal(err)
	}
	h.noteUserStop("parent")
	for _, seq := range []uint64{2, 1} {
		outcome := subagentOutcome{status: subagentFinished, report: "done"}
		if seq == 1 {
			outcome.status = subagentFailed
		}
		err := h.recordManagedReport(&acphost.WakeConversationRequest{ConversationId: "parent", SenderConversationId: "child", SenderSequence: seq, Text: subagentNotification("child", outcome)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if h.childSnapshot(rec).Report != "done" {
		t.Fatal("late report replaced the result")
	}
	reboot := newLifecycleHandler(nil)
	reboot.dataDir = h.dataDir
	children := reboot.managedChildren("parent")
	if len(children) != 1 || children[0].childNode != "remote" || children[0].status != subagentFinished || !reboot.paused("parent") {
		t.Fatal("lost parent state")
	}
}

func TestBatchOrderAndParallelism(t *testing.T) {
	h := newLifecycleHandler(nil)
	ready := make(chan struct{})
	var mu sync.Mutex
	var order []int
	var jobs []batchJob
	for i := range 8 {
		jobs = append(jobs, batchJob{"child", func(ctx context.Context) (any, error) {
			select {
			case <-ready:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			mu.Lock()
			defer mu.Unlock()
			order = append(order, i)
			return "next_step", nil
		}})
	}
	jobs = append(jobs, batchJob{"other", func(context.Context) (any, error) { close(ready); return "held", nil }})
	reply, err := h.runBatch(t.Context(), "parent", "batch", jobs)
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ Items []batchItem }
	if json.Unmarshal([]byte(reply.Content[0].Text), &data) != nil || len(data.Items) != 9 || data.Items[8].State != "held" {
		t.Fatal("missing receipts")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, []int{0, 1, 2, 3, 4, 5, 6, 7}) {
		t.Fatal(order)
	}
}
