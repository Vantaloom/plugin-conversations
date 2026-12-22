package service

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

func listPending(t *testing.T, h *Handler) []*harnessv1.PendingUserInput {
	t.Helper()
	res, err := h.ListPendingInputs(context.Background(), connect.NewRequest(&acphostv1.ListPendingInputsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.GetInputs()
}

func waitPending(t *testing.T, h *Handler, n int) []*harnessv1.PendingUserInput {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := listPending(t, h)
		if len(got) == n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %d pending inputs, got %d: %v", n, len(got), got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (m *memConvRecorder) pendingFlag(cid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pendingApproval[cid]
}

// A permission request and a question in one conversation are both listed (as the events that show them); settling
// one keeps the conversation's "waits on the user" flag for the other; settling both empties the list and the flag.
func TestPendingInputsListApprovalsAndQuestionsAndKeepTheFlagHonest(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-wait", true)
	inR, _ := io.Pipe()
	_, outW := io.Pipe()
	sess.peer = acp.NewPeer(inR, outW)

	if n := len(listPending(t, h)); n != 0 {
		t.Fatalf("expected nothing pending, got %d", n)
	}

	opts := []acp.PermissionOption{{OptionID: "allow_once", Kind: "allow_once"}, {OptionID: "reject_once", Kind: "reject_once"}}
	permDone := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := sess.handlePermissionRequest(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.PermissionToolCall{ToolCallID: "t1", Title: "Bash", Kind: "execute", RawInput: json.RawMessage(`{"command":"git push","description":"推送"}`)},
			Options:  opts,
		})
		permDone <- res
	}()
	got := waitPending(t, h, 1)
	ap := got[0]
	// Listed under the flow row's words for that call (approval_caption.go), not the agent's tool name.
	if ap.GetConversationId() != "c-wait" || ap.GetKind() != "approval" || ap.GetStatus() != "pending" || ap.GetTitle() != "运行 推送" ||
		!strings.HasPrefix(ap.GetEventId(), "ev-ap-") || ap.GetCreatedAtUnixMs() == 0 {
		t.Fatalf("approval listed as %+v", ap)
	}
	var apPayload struct {
		ApprovalID string `json:"approvalId"`
		Approval   struct {
			Command string `json:"command"`
			AcpKind string `json:"acpKind"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(ap.GetPayloadJson()), &apPayload); err != nil || apPayload.Approval.Command != "git push" ||
		apPayload.Approval.AcpKind != "execute" || "ev-"+apPayload.ApprovalID != ap.GetEventId() {
		t.Fatalf("approval payload = %s (%v)", ap.GetPayloadJson(), err)
	}

	raw, _ := json.Marshal(map[string]any{
		"message": "",
		"_meta": map[string]any{"vantaloom/questions": []map[string]any{
			{"id": "q1", "question": "用哪个分支？", "options": []map[string]any{{"label": "main"}, {"label": "dev"}}},
		}},
	})
	qDone := make(chan any, 1)
	go func() {
		res, _ := sess.handleElicitation(context.Background(), raw)
		qDone <- res
	}()
	got = waitPending(t, h, 2)
	var q *harnessv1.PendingUserInput
	for _, in := range got {
		if in.GetKind() == "question" {
			q = in
		}
	}
	if q == nil || q.GetTitle() != "用哪个分支？" || q.GetStatus() != "running" || !strings.HasPrefix(q.GetEventId(), "q-el-") {
		t.Fatalf("question listed as %+v", q)
	}
	var qPayload struct {
		Question struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"question"`
	}
	if err := json.Unmarshal([]byte(q.GetPayloadJson()), &qPayload); err != nil || qPayload.Question.Status != "pending" || "q-"+qPayload.Question.ID != q.GetEventId() {
		t.Fatalf("question payload = %s (%v)", q.GetPayloadJson(), err)
	}

	// The topic snapshot is the same list.
	var snap harnessv1.PendingUserInputs
	if err := protojson.Unmarshal(h.pendingInputsSnapshot().(json.RawMessage), &snap); err != nil || len(snap.GetInputs()) != 2 {
		t.Fatalf("snapshot = %v (%v)", snap.GetInputs(), err)
	}

	// Answer the question: the permission request still waits, so the flag stays up.
	if _, err := h.AnswerElicitation(context.Background(), connect.NewRequest(&acphostv1.AnswerElicitationRequest{
		ConversationId: "c-wait", ElicitationId: qPayload.Question.ID, Action: "accept", ContentJson: `{"answers":[{"id":"q1","selected":["main"]}]}`,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-qDone:
	case <-time.After(3 * time.Second):
		t.Fatal("question did not end")
	}
	if got := waitPending(t, h, 1); got[0].GetKind() != "approval" {
		t.Fatalf("left = %+v", got)
	}
	if !rec.pendingFlag("c-wait") {
		t.Fatal("answering the question cleared the flag of the permission request still waiting")
	}

	// Decide the permission request: nothing waits any more.
	if _, err := h.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
		ConversationId: "c-wait", ApprovalId: apPayload.ApprovalID, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-permDone:
		if res.Outcome.OptionID != "allow_once" {
			t.Fatalf("permission outcome %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("permission request did not end")
	}
	waitPending(t, h, 0)
	deadline := time.Now().Add(2 * time.Second)
	for rec.pendingFlag("c-wait") {
		if time.Now().After(deadline) {
			t.Fatal("flag still up with nothing waiting")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNextTurnSettingsOverlayHostStartedTurnsAndAreSpentByAnyTurn(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()

	// The last turn ran with A; the user picked B while it ran.
	h.inbox.mu.Lock()
	h.inbox.lastReq["c-next"] = &acphostv1.StartTurnRequest{ConversationId: "c-next", RuntimeId: "claude-code", ModelId: "model-a", ModeId: "default", Effort: "low"}
	h.inbox.mu.Unlock()
	if _, err := h.SetNextTurnSettings(context.Background(), connect.NewRequest(&acphostv1.SetNextTurnSettingsRequest{
		ConversationId: "c-next", ModelId: "model-b", ModeId: "acceptEdits", Effort: "high",
	})); err != nil {
		t.Fatal(err)
	}
	tpl, err := h.turnTemplate("c-next")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.GetModelId() != "model-b" || tpl.GetModeId() != "acceptEdits" || tpl.GetEffort() != "high" || tpl.GetRuntimeId() != "claude-code" {
		t.Fatalf("host-started turn template = %+v", tpl)
	}
	// Peeking does not spend them; a turn start does.
	if _, ok := h.nextTurn.peek("c-next"); !ok {
		t.Fatal("template read spent the picks")
	}
	if err := h.nextTurn.clear("c-next"); err != nil {
		t.Fatal(err)
	}
	if tpl, _ := h.turnTemplate("c-next"); tpl.GetModelId() != "model-a" {
		t.Fatalf("spent picks still applied: %+v", tpl)
	}

	if _, err := h.SetNextTurnSettings(context.Background(), connect.NewRequest(&acphostv1.SetNextTurnSettingsRequest{})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("missing conversation id: %v", err)
	}

	h.recordTurnSettings("c-next", &acphostv1.StartTurnRequest{ModelId: " model-b ", ModeId: "acceptEdits", Effort: "high"})
	rec.mu.Lock()
	got := rec.activeSettings["c-next"]
	rec.mu.Unlock()
	if got != [3]string{"model-b", "acceptEdits", "high"} {
		t.Fatalf("recorded turn settings = %v", got)
	}
}
