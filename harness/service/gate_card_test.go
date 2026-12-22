package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

// The approval gate's card (H5, checked in the browser): the title is the caption and the caller's detail — what is
// installed, from where, the names it carries, the reason — is the body, not the title a second time.
func TestApprovalGateCardShowsTheDetail(t *testing.T) {
	ctx := context.Background()
	rec := &harnessConvRecorder{}
	mux := http.NewServeMux()
	cPath, cH := conversationsv1connect.NewConversationsServiceHandler(rec)
	mux.Handle(cPath, cH)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h, err := NewHandler(t.TempDir(), Options{ConversationsClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	detail := "命令：node -e setInterval(()=>{},1000)\n理由：测试审批门"
	done := make(chan *harnessv1.CheckActionGrantResponse, 1)
	go func() {
		res, err := h.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-g", ScopeKey: "mcp.install:h5probe", Title: "安装 MCP 服务 h5probe（会话级）", Detail: detail,
			RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC, ModeId: "acceptEdits",
		}))
		if err != nil {
			t.Error(err)
		}
		done <- res.Msg
	}()

	var in *harnessv1.PendingUserInput
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		res, err := h.ListPendingApprovals(ctx, connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.GetInputs()) == 1 {
			in = res.Msg.GetInputs()[0]
			break
		}
	}
	if in == nil {
		t.Fatal("the gate did not ask")
	}
	var payload struct {
		ApprovalID string `json:"approvalId"`
		Approval   struct {
			Summary string `json:"summary"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(in.GetPayloadJson()), &payload); err != nil {
		t.Fatal(err)
	}
	if in.GetTitle() != "安装 MCP 服务 h5probe（会话级）" || payload.Approval.Summary != detail {
		t.Fatalf("card: title %q, body %q", in.GetTitle(), payload.Approval.Summary)
	}
	if _, err := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-g", ApprovalId: payload.ApprovalID, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.GetAllowed() {
			t.Fatal("rejected, yet allowed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the gate did not return")
	}
}
