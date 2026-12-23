package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	drv1 "vantaloom.dev/proto/gen/vantaloom/plugins/danger_reflection/v1"
)

const installKey = "vantaloom_plugin_install"

type decided struct {
	res *connect.Response[harnessv1.CheckActionGrantResponse]
	err error
}

func askUserInPerson(ctx context.Context, h *Handler, mode string) <-chan decided {
	done := make(chan decided, 1)
	go func() {
		res, err := h.CheckActionGrant(ctx, connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-1", ScopeKey: installKey, Title: "安装插件 示例", Detail: "example.plugin 1.0.0",
			RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC, ModeId: mode, UserDecides: true,
		}))
		done <- decided{res, err}
	}()
	return done
}

func answered(t *testing.T, done <-chan decided) *connect.Response[harnessv1.CheckActionGrantResponse] {
	t.Helper()
	select {
	case d := <-done:
		if d.err != nil {
			t.Fatal(d.err)
		}
		return d.res
	case <-time.After(3 * time.Second):
		t.Fatal("still waiting")
		return nil
	}
}

// userOnlyRig: whatever else could approve is ready to, and must not be asked.
func userOnlyRig(t *testing.T) *Handler {
	h, _ := gateRig(t, neverAsk(t))
	h.reflector = &fakeReflector{answer: &drv1.ReflectResponse{Verdict: drv1.ReflectVerdict_REFLECT_VERDICT_CONFIRM}}
	h.grants.RecordGrant("conv-1", "exec", "*", true, time.Hour)
	setPolicy(t, h, func(p *PersistedPolicy) {
		p.Rules = []PersistedPolicyRule{{ID: "all", ToolPattern: "*", Action: "allow"}}
		p.Approval = &PersistedApprovalSettings{TimeoutSeconds: 1, TimeoutAction: "approve"}
	})
	return h
}

func TestOnlyTheUserDecidesInEveryMode(t *testing.T) {
	for _, mode := range []string{"unrestricted", "auto", "acceptEdits", ""} {
		h := userOnlyRig(t)
		done := askUserInPerson(context.Background(), h, mode)
		// Past the end of the countdown that would have approved it.
		select {
		case d := <-done:
			t.Fatalf("%q decided without the user: %+v %v", mode, d.res, d.err)
		case <-time.After(1300 * time.Millisecond):
		}
		card := answerCard(t, h, harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS, "装吧")
		var p struct{ Approval map[string]any }
		if err := json.Unmarshal([]byte(card.GetPayloadJson()), &p); err != nil || p.Approval["deadlineUnixMs"] != nil || p.Approval["timeoutAction"] != nil || p.Approval["summary"] != "example.plugin 1.0.0" {
			t.Fatalf("card %s", card.GetPayloadJson())
		}
		res := answered(t, done)
		if tr, _ := trailIn(t, res.Header()); !res.Msg.GetAllowed() || res.Msg.GetReason() != "装吧" || tr.Source != trailUser || tr.Outcome != trailExecuted {
			t.Fatalf("%q: %+v, trail %+v", mode, res.Msg, tr)
		}
		// An answer is for that request: the next one asks again.
		done = askUserInPerson(context.Background(), h, mode)
		answerCard(t, h, harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, "先别装")
		res = answered(t, done)
		if tr, _ := trailIn(t, res.Header()); res.Msg.GetAllowed() || !strings.Contains(res.Msg.GetReason(), "先别装") || tr.Outcome != trailRejected {
			t.Fatalf("%q rejected: %+v, trail %+v", mode, res.Msg, tr)
		}
	}
}

func TestTheUsersOwnRuleRefusesBeforeAsking(t *testing.T) {
	h := userOnlyRig(t)
	setPolicy(t, h, func(p *PersistedPolicy) {
		p.Rules = []PersistedPolicyRule{{ID: "no-installs", ToolPattern: installKey, Action: "deny"}}
	})
	res := answered(t, askUserInPerson(context.Background(), h, "unrestricted"))
	if tr, _ := trailIn(t, res.Header()); res.Msg.GetAllowed() || tr.Source != trailRule || tr.Outcome != trailRefused || tr.Note != "no-installs" {
		t.Fatalf("%+v, trail %+v", res.Msg, tr)
	}
}

func TestStoppedRunTakesTheUsersCardAway(t *testing.T) {
	h := userOnlyRig(t)
	ctx, stop := context.WithCancel(context.Background())
	done := askUserInPerson(ctx, h, "unrestricted")
	pending := func() int {
		res, err := h.ListPendingApprovals(context.Background(), connect.NewRequest(&harnessv1.ListPendingApprovalsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Msg.GetInputs())
	}
	for deadline := time.Now().Add(3 * time.Second); pending() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no card")
		}
	}
	stop()
	if d := <-done; d.err == nil || connect.CodeOf(d.err) != connect.CodeAborted {
		t.Fatalf("stopped: %+v %v", d.res, d.err)
	}
	if n := pending(); n != 0 {
		t.Fatalf("%d cards left", n)
	}
}

// A request that does not ask for the user in person goes through the modes as before.
func TestWithoutUserDecidesTheModeCounts(t *testing.T) {
	h, _ := gateRig(t, &fakeAutoApproval{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}, nil
	}})
	for _, mode := range []string{"unrestricted", "auto"} {
		res, err := h.CheckActionGrant(context.Background(), connect.NewRequest(&harnessv1.CheckActionGrantRequest{
			ConversationId: "conv-1", ScopeKey: installKey, ModeId: mode, RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
		}))
		if err != nil || !res.Msg.GetAllowed() {
			t.Fatalf("%s: %+v, %v", mode, res, err)
		}
	}
}
