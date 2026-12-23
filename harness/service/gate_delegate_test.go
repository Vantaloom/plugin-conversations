package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

type fakeAutoApproval struct {
	mu       sync.Mutex
	decide   func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error)
	resolve  func(*aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse
	decided  []*aav1.DecideToolCallRequest
	resolved []*aav1.ResolveHumanCardRequest
}

func (f *fakeAutoApproval) DecideToolCall(_ context.Context, req *connect.Request[aav1.DecideToolCallRequest]) (*connect.Response[aav1.DecideToolCallResponse], error) {
	f.mu.Lock()
	f.decided = append(f.decided, req.Msg)
	f.mu.Unlock()
	res, err := f.decide(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (f *fakeAutoApproval) ResolveHumanCard(_ context.Context, req *connect.Request[aav1.ResolveHumanCardRequest]) (*connect.Response[aav1.ResolveHumanCardResponse], error) {
	f.mu.Lock()
	f.resolved = append(f.resolved, req.Msg)
	f.mu.Unlock()
	return connect.NewResponse(f.resolve(req.Msg)), nil
}

func gateRig(t *testing.T, aa AutoApproval) (*Handler, *int) {
	t.Helper()
	rec := &harnessConvRecorder{}
	mux := http.NewServeMux()
	cPath, cH := conversationsv1connect.NewConversationsServiceHandler(rec)
	mux.Handle(cPath, cH)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h, err := NewHandler(t.TempDir(), Options{
		ConversationsClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
		AutoApproval:        aa,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	ran := 0
	for _, def := range []harness.ToolDefinition{
		{Name: "vantaloom_exec", RiskLevel: security.RiskSystemExec, OwnerPluginID: "test"},
		{Name: "vantaloom_write_file", RiskLevel: security.RiskWorkspaceWrite, OwnerPluginID: "test"},
	} {
		def.Handler = func(context.Context, harness.InvokeRequest) (harness.InvokeResponse, error) {
			ran++
			return harness.InvokeResponse{ContentText: "ran"}, nil
		}
		h.Registry().ContributeTool(def)
	}
	return h, &ran
}

func call(t *testing.T, h *Handler, mode, tool, args string, nativeAuto bool) *harnessv1.CallCapabilityToolResponse {
	t.Helper()
	res, err := h.CallCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
		ConversationId: "conv-1", ToolCallId: "call-1", ToolName: tool, ArgumentsJson: args, ModeId: mode,
		AgentKind: "vantaloom", AgentNativeAuto: nativeAuto,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg
}

func TestAutoModeGoesToAutoApproval(t *testing.T) {
	aa := &fakeAutoApproval{decide: func(r *aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}, nil
	}}
	h, ran := gateRig(t, aa)
	if out := call(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, false); out.GetIsError() || *ran != 1 {
		t.Fatalf("execute: %+v ran=%d", out, *ran)
	}
	d := aa.decided[0]
	if d.GetToolCallId() != "call-1" || d.GetModeId() != "auto" || d.GetRiskLevel() != "system_exec" || d.GetAgentKind() != "vantaloom" {
		t.Fatalf("decide request: %+v", d)
	}
	aa.decide = func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, ResultText: "[REJECTED] 危险反思：…"}, nil
	}
	if out := call(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, false); !out.GetIsError() || out.GetContentText() != "[REJECTED] 危险反思：…" || *ran != 1 {
		t.Fatalf("reject text must be verbatim: %+v", out)
	}
	// A file edit is "normal" on the ladder: no round trip.
	if out := call(t, h, "auto", "vantaloom_write_file", `{"path":"a"}`, false); out.GetIsError() || len(aa.decided) != 2 {
		t.Fatalf("write: %+v decided=%d", out, len(aa.decided))
	}
	// The agent's own auto mode keeps guarding its calls.
	call(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, true)
	if len(aa.decided) != 2 {
		t.Fatal("a native-auto agent's call reached auto-approval")
	}
}

func TestAutoModeWithoutThePluginRefuses(t *testing.T) {
	h, ran := gateRig(t, nil)
	out := call(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, false)
	if !out.GetIsError() || out.GetContentText() != autoModeUnavailableText || *ran != 0 {
		t.Fatalf("no plugin: %+v", out)
	}
	aa := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("plugin stopped"))
	}}
	h, ran = gateRig(t, aa)
	if out := call(t, h, "auto", "vantaloom_exec", `{"command":"git push"}`, false); !out.GetIsError() || *ran != 0 {
		t.Fatalf("plugin error in auto mode must refuse: %+v", out)
	}
}

// The guardrail window: auto-approval asks for a card with its own countdown; at zero harness hands the timeout back.
func TestGateCardCountdownIsHandedBack(t *testing.T) {
	aa := &fakeAutoApproval{
		decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
			return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN, HumanCard: &aav1.HumanCard{
				Reason: "安全护栏：命令含风险因素。1 秒内可拒绝，超时将自动放行。", WaitSeconds: 1, TimeoutAction: "approve", Token: "gate-1",
			}, Record: &aav1.GateRecord{Safety: "risky", RiskFactors: []string{"force_flag"}}}, nil
		},
		resolve: func(r *aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse {
			if r.GetTimedOut() {
				return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{
					Gate: "dangerWindow", DecidedBy: "timeout", Reason: "强制推送会改写远端历史",
				}}
			}
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, ResultText: "[REJECTED] 用户拒绝"}
		},
	}
	h, ran := gateRig(t, aa)
	done := make(chan *harnessv1.CallCapabilityToolResponse, 1)
	go func() { done <- call(t, h, "auto", "vantaloom_exec", `{"command":"git push --force"}`, false) }()

	var payload struct {
		Approval struct {
			Summary        string   `json:"summary"`
			GateReason     string   `json:"gateReason"`
			TimeoutAction  string   `json:"timeoutAction"`
			DeadlineUnixMs int64    `json:"deadlineUnixMs"`
			Command        string   `json:"command"`
			Classification string   `json:"classification"`
			RiskFactors    []string `json:"riskFactors"`
		} `json:"approval"`
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		res, _ := h.ListPendingApprovals(context.Background(), connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if len(res.Msg.GetInputs()) == 1 {
			_ = json.Unmarshal([]byte(res.Msg.GetInputs()[0].GetPayloadJson()), &payload)
			break
		}
	}
	if payload.Approval.GateReason == "" || payload.Approval.TimeoutAction != "approve" || payload.Approval.DeadlineUnixMs == 0 || payload.Approval.Command != "git push --force" {
		t.Fatalf("card payload: %+v", payload.Approval)
	}
	// What the gate found in the command, not the level the tool declares: the card tells high-risk calls apart by it.
	if payload.Approval.Classification != "risky" || len(payload.Approval.RiskFactors) != 1 || payload.Approval.RiskFactors[0] != "force_flag" {
		t.Fatalf("card risk: %+v", payload.Approval)
	}
	select {
	case out := <-done:
		if out.GetIsError() || *ran != 1 || len(aa.resolved) != 1 || !aa.resolved[0].GetTimedOut() || aa.resolved[0].GetToken() != "gate-1" {
			t.Fatalf("window timeout: %+v resolved=%+v", out, aa.resolved)
		}
		// The agent learns next to the result that nobody had looked at the call.
		if text := out.GetContentText(); !strings.HasPrefix(text, "ran\n\n<system-reminder>") || !strings.Contains(text, "强制推送会改写远端历史") || !strings.Contains(text, "let through") {
			t.Fatalf("result after the timeout: %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the card did not time out")
	}
}

// Only a call nobody looked at gets the note: not one the user approved, not one the gate cleared by itself, and not
// approval mode, where letting a call through at the end of the countdown is the user's own setting.
func TestOnlyAnUnseenAutoModeCallIsToldSo(t *testing.T) {
	for _, tc := range []struct{ mode, decidedBy string }{{"auto", "user"}, {"auto", "mechanical"}, {"acceptEdits", "timeout"}} {
		h, ran := gateRig(t, &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
			return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE, Record: &aav1.GateRecord{Gate: "human", DecidedBy: tc.decidedBy, Reason: "x"}}, nil
		}})
		if out := call(t, h, tc.mode, "vantaloom_exec", `{"command":"git push"}`, false); out.GetContentText() != "ran" || *ran != 1 {
			t.Fatalf("%+v: %q", tc, out.GetContentText())
		}
	}
}

// Approval mode: a plain human card (wait 0); the user's click goes back to auto-approval for the record and text.
func TestApprovalModeHumanCardDecision(t *testing.T) {
	aa := &fakeAutoApproval{
		decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
			return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN, HumanCard: &aav1.HumanCard{Reason: "命令含风险因素", Token: "gate-2"}}, nil
		},
		resolve: func(r *aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse {
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, ResultText: "[REJECTED] 用户拒绝了此工具调用。反馈: " + r.GetNote()}
		},
	}
	h, ran := gateRig(t, aa)
	done := make(chan *harnessv1.CallCapabilityToolResponse, 1)
	go func() { done <- call(t, h, "acceptEdits", "vantaloom_exec", `{"command":"git push --force"}`, false) }()
	var approvalID string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && approvalID == ""; time.Sleep(10 * time.Millisecond) {
		res, _ := h.ListPendingApprovals(context.Background(), connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if len(res.Msg.GetInputs()) == 1 {
			var p struct {
				ApprovalID string `json:"approvalId"`
			}
			_ = json.Unmarshal([]byte(res.Msg.GetInputs()[0].GetPayloadJson()), &p)
			approvalID = p.ApprovalID
		}
	}
	if _, err := h.DecideApproval(context.Background(), connect.NewRequest(&harnessv1.DecideApprovalRequest{
		ConversationId: "conv-1", ApprovalId: approvalID, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, Note: "别强推",
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if !out.GetIsError() || out.GetContentText() != "[REJECTED] 用户拒绝了此工具调用。反馈: 别强推" || *ran != 0 || aa.resolved[0].GetApproved() {
			t.Fatalf("user reject: %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no answer")
	}
}

// A command an agent runs through the client's terminal (ACP terminal/create) reaches the gate as a command, whatever
// program it starts: without it the gate would take it for an operation without one and let auto mode run it unreviewed.
func TestActionGrantCommandsReachTheGateAsCommands(t *testing.T) {
	aa := &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REFUSE, ResultText: "[REFUSED]"}, nil
	}}
	h, _ := gateRig(t, aa)
	check := func(scope, detail string, risk harnessv1.CapabilityRiskLevel) *aav1.DecideToolCallRequest {
		t.Helper()
		res, err := h.CheckActionGrant(context.Background(), connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-1", ScopeKey: scope, Title: scope, Detail: detail, RiskLevel: risk, ModeId: "auto",
		}))
		if err != nil || res.Msg.GetAllowed() {
			t.Fatalf("%s: %+v %v", scope, res, err)
		}
		return aa.decided[len(aa.decided)-1]
	}
	exec, network := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC, harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_EXTERNAL_NETWORK
	if got := check("rm", `{"command":"rm -rf /"}`, exec); got.GetCommand() != "rm -rf /" {
		t.Fatalf("terminal/create: %+v", got)
	}
	// An installed MCP server's tool is not a command, whatever its arguments are called.
	if got := check("mcp:deploy", `{"command":"status"}`, network); got.GetCommand() != "" {
		t.Fatalf("mcp tool: %+v", got)
	}
}
