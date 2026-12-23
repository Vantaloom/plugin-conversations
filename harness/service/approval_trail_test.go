package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/transport"
)

// trailOf runs one call and returns the trail that came back with the answer (nil = none).
func trailOf(t *testing.T, h *Handler, mode, tool, args string, mut func(*harnessv1.CallCapabilityToolRequest)) *approvalTrail {
	t.Helper()
	req := &harnessv1.CallCapabilityToolRequest{ConversationId: "conv-1", ToolCallId: "call-1", ToolName: tool, ArgumentsJson: args, ModeId: mode, AgentKind: "vantaloom"}
	if mut != nil {
		mut(req)
	}
	res, err := h.CallCapabilityTool(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	raw := res.Header().Get(approvalTrailHeader)
	if raw == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	out := &approvalTrail{}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func setPolicy(t *testing.T, h *Handler, mut func(*PersistedPolicy)) {
	t.Helper()
	if _, _, err := h.policyStore.Update(0, func(p PersistedPolicy) (PersistedPolicy, error) {
		mut(&p)
		return p, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Every way a command can pass (or not) without a card is told, not only what auto-approval decided.
func TestEveryCommandComesBackWithItsApproval(t *testing.T) {
	aa := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{
			ConversationId: "conv-1", ToolCallId: "call-1", Command: "git push", Gate: "autoScreened", Outcome: "executed", DecidedBy: "jev", JevMs: 240,
		}}, nil
	}}
	h, _ := gateRig(t, aa)
	const push = `{"command":"git push"}`
	expect := func(name string, got *approvalTrail, source, outcome string) {
		t.Helper()
		if got == nil || got.Source != source || got.Outcome != outcome {
			t.Fatalf("%s: %+v, want %s/%s", name, got, source, outcome)
		}
	}

	expect("unrestricted", trailOf(t, h, "unrestricted", "vantaloom_exec", push, nil), trailUnrestricted, trailExecuted)
	expect("the agent's own auto mode", trailOf(t, h, "auto", "vantaloom_exec", push, func(r *harnessv1.CallCapabilityToolRequest) { r.AgentNativeAuto = true }), trailAgentAuto, trailExecuted)
	// Nobody named a mode, or named one we do not know: approval mode, never unasked.
	expect("no mode", trailOf(t, h, "", "vantaloom_exec", push, nil), trailGate, trailExecuted)
	expect("an unknown mode", trailOf(t, h, "manual", "vantaloom_exec", push, nil), trailGate, trailExecuted)

	got := trailOf(t, h, "auto", "vantaloom_exec", push, nil)
	expect("auto-approval", got, trailGate, trailExecuted)
	var rec struct {
		Gate, DecidedBy, Command, ToolCallID string
		JevMs                                int
	}
	if err := json.Unmarshal(got.Record, &rec); err != nil || rec.Gate != "autoScreened" || rec.JevMs != 240 || rec.Command != "" {
		t.Fatalf("record: %s %v", got.Record, err)
	}

	h.grants.RecordGrant("conv-1", "exec", "vantaloom_exec", true, time.Hour)
	expect("always allowed", trailOf(t, h, "auto", "vantaloom_exec", push, nil), trailGranted, trailExecuted)
	h.grants.ClearConversation("conv-1")
	setPolicy(t, h, func(p *PersistedPolicy) {
		p.Approval = &PersistedApprovalSettings{TimeoutAction: "wait", CommandAllowlist: []string{"git push"}}
	})
	expect("allowlist", trailOf(t, h, "acceptEdits", "vantaloom_exec", push, nil), trailAllowlist, trailExecuted)
	setPolicy(t, h, func(p *PersistedPolicy) {
		p.Rules = []PersistedPolicyRule{{ID: "no-push", ToolPattern: "vantaloom_exec", Action: "deny"}}
	})
	if got := trailOf(t, h, "unrestricted", "vantaloom_exec", push, nil); got == nil || got.Source != trailRule || got.Outcome != trailRefused || got.Note != "no-push" {
		t.Fatalf("rule: %+v", got)
	}
	if got := trailOf(t, h, "auto", "vantaloom_write_file", `{"path":"a"}`, nil); got != nil {
		t.Fatalf("an edit has no approval: %+v", got)
	}
}

// When auto-approval cannot answer, the trail says so instead of losing it.
func TestTrailNamesAGateThatFailed(t *testing.T) {
	down := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("plugin stopped"))
	}}
	h, _ := gateRig(t, down)
	got := trailOf(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, nil)
	if got == nil || got.Source != trailGate || got.Outcome != trailRefused || !strings.Contains(got.GateError, "plugin stopped") {
		t.Fatalf("auto mode: %+v", got)
	}
	// Approval mode falls back to a plain card: the user's answer, and why nobody reviewed it first.
	done := make(chan *approvalTrail, 1)
	go func() { done <- trailOf(t, h, "acceptEdits", "vantaloom_exec", `{"command":"git push"}`, nil) }()
	decideNext(t, h, harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, "先别推")
	if got := <-done; got == nil || got.Source != trailUser || got.Outcome != trailRejected || got.Note != "先别推" || !strings.Contains(got.GateError, "plugin stopped") {
		t.Fatalf("approval mode: %+v", got)
	}
}

func TestTrailCarriesTheRecordAfterACard(t *testing.T) {
	aa := &fakeAutoApproval{
		decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
			return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN, HumanCard: &aav1.HumanCard{Reason: "命令含风险因素", Token: "g"}}, nil
		},
		resolve: func(*aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse {
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{Gate: "human", DecidedBy: "user", DecisionNote: "推吧"}}
		},
	}
	h, _ := gateRig(t, aa)
	done := make(chan *approvalTrail, 1)
	go func() { done <- trailOf(t, h, "acceptEdits", "vantaloom_exec", `{"command":"git push"}`, nil) }()
	decideNext(t, h, harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE, "推吧")
	got := <-done
	if got == nil || got.Source != trailGate || got.Outcome != trailExecuted || !strings.Contains(string(got.Record), "推吧") {
		t.Fatalf("trail: %+v", got)
	}
}

// decideNext answers the next card that shows up.
func decideNext(t *testing.T, h *Handler, kind harnessv1.ApprovalDecisionKind, note string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		res, _ := h.ListPendingApprovals(context.Background(), connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if len(res.Msg.GetInputs()) == 0 {
			continue
		}
		var p struct {
			ApprovalID string `json:"approvalId"`
		}
		_ = json.Unmarshal([]byte(res.Msg.GetInputs()[0].GetPayloadJson()), &p)
		if _, err := h.DecideApproval(context.Background(), connect.NewRequest(&harnessv1.DecideApprovalRequest{
			ConversationId: "conv-1", ApprovalId: p.ApprovalID, Decision: kind, Note: note,
		})); err != nil {
			t.Error(err)
		}
		return
	}
	t.Error("no card")
}

// Tools of an installed MCP server ask through CheckActionGrant: same trail. A call approved before it got here keeps
// the trail of that approval, so harness adds none.
func TestActionGrantsCarryTheTrailToo(t *testing.T) {
	aa := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, Record: &aav1.GateRecord{Gate: "selfReflection", ReflectionVerdict: "cancel"}}, nil
	}}
	h, _ := gateRig(t, aa)
	grant := func(mode string, approved bool) string {
		t.Helper()
		req := connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-1", ScopeKey: "mcp:github__create_issue", Title: "t", Detail: `{"title":"Bug"}`, ModeId: mode,
			RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_EXTERNAL_NETWORK,
		})
		if approved {
			req.Header().Set(node.HeaderHarnessStage2, "1")
		}
		res, err := h.CheckActionGrant(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := base64.StdEncoding.DecodeString(res.Header().Get(approvalTrailHeader))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := grant("auto", false); !strings.Contains(got, `"outcome":"rejected"`) || !strings.Contains(got, `"reflectionVerdict"`) {
		t.Fatalf("gate: %s", got)
	}
	if got := grant("unrestricted", false); !strings.Contains(got, `"source":"unrestricted"`) {
		t.Fatalf("unrestricted: %s", got)
	}
	if got := grant("unrestricted", true); got != "" {
		t.Fatalf("already approved: %s", got)
	}
	call := connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1", ToolCallId: "call-1", ToolName: "vantaloom_exec", ArgumentsJson: `{"command":"git push"}`, ModeId: "acceptEdits", PreAuthorized: true,
	})
	call.Header().Set(transport.CallerPluginHeader, "builtin.acp")
	res, err := h.CallCapabilityTool(context.Background(), call)
	if err != nil || res.Msg.GetIsError() || res.Header().Get(approvalTrailHeader) != "" {
		t.Fatalf("already approved call: %+v %v", res, err)
	}
}
