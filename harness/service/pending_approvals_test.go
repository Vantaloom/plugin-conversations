package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

func TestPendingApprovalsListTheWaitingApprovalUntilDecided(t *testing.T) {
	ctx := context.Background()
	rec := &harnessConvRecorder{}
	mux := http.NewServeMux()
	cPath, cH := conversationsv1connect.NewConversationsServiceHandler(rec)
	mux.Handle(cPath, cH)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h, err := NewHandler(t.TempDir(), Options{
		ConversationsClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	list := func() []*harnessv1.PendingUserInput {
		res, err := h.ListPendingApprovals(ctx, connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetInputs()
	}
	if n := len(list()); n != 0 {
		t.Fatalf("expected no pending approvals at start, got %d", n)
	}

	done := make(chan harness.ApprovalVerdict, 1)
	go func() {
		v, _ := h.awaitToolApproval(ctx, harness.ToolDefinition{Name: "vantaloom_shell", Title: "运行命令", RiskLevel: security.RiskSystemExec},
			harness.InvokeRequest{ConversationID: "conv-a", Arguments: json.RawMessage(`{"command":"rm -rf build","purpose":"清理"}`)}, "rm -rf build")
		done <- v
	}()

	var got []*harnessv1.PendingUserInput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got = list(); len(got) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(got) != 1 {
		t.Fatalf("expected the waiting approval to be listed, got %d", len(got))
	}
	in := got[0]
	if in.GetConversationId() != "conv-a" || in.GetKind() != "approval" || in.GetStatus() != "pending" ||
		!strings.HasPrefix(in.GetEventId(), "ev-appr-") || in.GetCreatedAtUnixMs() == 0 || in.GetTitle() != "运行 清理" {
		t.Fatalf("unexpected pending input: %+v", in)
	}
	var payload struct {
		ApprovalID string `json:"approvalId"`
		Approval   struct {
			Command string `json:"command"`
			Purpose string `json:"purpose"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(in.GetPayloadJson()), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Approval.Command != "rm -rf build" || payload.Approval.Purpose != "清理" || "ev-"+payload.ApprovalID != in.GetEventId() {
		t.Fatalf("payload does not match the event's: %s", in.GetPayloadJson())
	}

	// The topic payload is the same list, as protojson.
	var snap harnessv1.PendingUserInputs
	if err := protojson.Unmarshal(h.pendingInputsSnapshot().(json.RawMessage), &snap); err != nil || len(snap.GetInputs()) != 1 {
		t.Fatalf("snapshot = %v (%v)", snap.GetInputs(), err)
	}

	if _, err := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-a",
		ApprovalId:     payload.ApprovalID,
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-done:
		if !v.Approved {
			t.Fatal("expected approval")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("approval gate did not return")
	}
	if n := len(list()); n != 0 {
		t.Fatalf("expected the decided approval to leave the list, got %d", n)
	}
}

func TestClampPendingDetailKeepsRunesWhole(t *testing.T) {
	long := strings.Repeat("审", maxPendingDetailBytes) // 3 bytes each
	out := clampPendingDetail(long)
	if len(out) > maxPendingDetailBytes+len("…") || !strings.HasSuffix(out, "…") {
		t.Fatalf("clamped length %d", len(out))
	}
	if strings.ContainsRune(out, '�') {
		t.Fatal("cut through a rune")
	}
	if clampPendingDetail("short") != "short" {
		t.Fatal("short detail changed")
	}
}
