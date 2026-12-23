package service

import (
	"context"
	"encoding/json"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
	"vantaloom.dev/sdk/go/transport"
)

// L55: core.orchestration declares the tools that change the user's sessions (fork / create / rename / archive)
// SYSTEM_EXEC, and this gate is what asks the user: approval mode asks, unrestricted mode lets them through, and
// 「始终允许」 for the tool is remembered. A one-time approval without a target never lets anything through.
func TestSessionChangingToolsAskInApprovalMode(t *testing.T) {
	h, err := NewHandler(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	def := harness.ToolDefinition{Name: "vantaloom_session_rename", RiskLevel: security.RiskSystemExec, OwnerPluginID: "core.orchestration"}
	call := func(mode string) security.Decision {
		dec, _ := h.evaluateToolPolicy(ctx, def, harness.InvokeRequest{
			ConversationID: "conv-a", ToolName: def.Name, Arguments: json.RawMessage(`{"title":"新名字"}`), ModeID: mode,
		})
		return dec
	}
	if got := call("acceptEdits"); got != security.DecisionAskOnce {
		t.Fatalf("approval mode: %v, want ask", got)
	}
	if got := call("unrestricted"); got != security.DecisionAllow {
		t.Fatalf("unrestricted mode: %v, want allow", got)
	}
	for _, id := range []string{"grant:any:*", "grant:exec:*", "grant:any:vantaloom_session_rename"} {
		if _, err := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
			ConversationId: "conv-a", ApprovalId: id, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
		})); err != nil {
			t.Fatal(err)
		}
		if got := call("acceptEdits"); got != security.DecisionAskOnce {
			t.Fatalf("one-time %s let a call through: %v", id, got)
		}
	}
	if _, err := h.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-a", ApprovalId: "grant:exec:vantaloom_session_rename", Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS,
	})); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := call("acceptEdits"); got != security.DecisionAllow {
			t.Fatalf("always allowed: %v, want allow", got)
		}
	}
}

// A call the user approved when the agent asked arrives marked by acp-host: it runs without a second card, but the
// user's deny rules still hold.
func TestAnAlreadyApprovedCallRunsWithoutASecondCard(t *testing.T) {
	aa := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, ResultText: "asked"}, nil
	}}
	h, ran := gateRig(t, aa)
	invoke := func(approved bool) *harnessv1.CallCapabilityToolResponse {
		req := connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			ConversationId: "conv-1", ToolName: "vantaloom_exec", ArgumentsJson: `{"command":"git push"}`, ModeId: "acceptEdits", PreAuthorized: approved,
		})
		req.Header().Set(transport.CallerPluginHeader, "builtin.acp")
		res, err := h.CallCapabilityTool(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	if out := invoke(true); out.GetIsError() || *ran != 1 || len(aa.decided) != 0 {
		t.Fatalf("approved call: %+v ran=%d asked=%d", out, *ran, len(aa.decided))
	}
	if out := invoke(false); !out.GetIsError() || *ran != 1 || len(aa.decided) != 1 {
		t.Fatalf("the next one asks: %+v ran=%d asked=%d", out, *ran, len(aa.decided))
	}
	if _, _, err := h.policyStore.Update(0, func(p PersistedPolicy) (PersistedPolicy, error) {
		p.Rules = []PersistedPolicyRule{{ID: "no-exec", ToolPattern: "vantaloom_exec", Action: "deny"}}
		return p, nil
	}); err != nil {
		t.Fatal(err)
	}
	if out := invoke(true); !out.GetIsError() || *ran != 1 {
		t.Fatalf("a deny rule must hold: %+v", out)
	}
}
