package service

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

// Some requests are the user's alone to decide (user_decides: installing a plugin). Their own policy may still refuse
// one; past that nothing stands in for them — no permission mode, allowlist, earlier 「始终允许」, approval model,
// reflection or countdown — and an answer is for this request only.

func (h *Handler) checkUserDecision(ctx context.Context, msg *harnessv1.CheckActionGrantRequest, def harness.ToolDefinition, req harness.InvokeRequest) (*harnessv1.CheckActionGrantResponse, error) {
	if h.convClient == nil || strings.TrimSpace(req.ConversationID) == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("only the user may decide this, and there is no conversation to ask them in"))
	}
	verdict, err := h.decideInPerson(ctx, def, req, gateCardBody(msg.GetTitle(), msg.GetDetail()))
	if err != nil {
		return nil, connect.NewError(connect.CodeAborted, err)
	}
	decision := security.DecisionAllow
	out := &harnessv1.CheckActionGrantResponse{Allowed: verdict.Approved, Reason: strings.TrimSpace(verdict.Note)}
	if !verdict.Approved {
		decision = security.DecisionDeny
		if out.Reason = verdict.ResultText; out.Reason == "" {
			out.Reason = harness.RejectedByUserText(def.Name, verdict.Note)
		}
	}
	_, _ = h.audit.Append(security.AuditRecord{
		PluginID: "core.harness", SessionID: req.ConversationID, NodeID: h.selfNodeID(),
		Action: "grant.user:" + def.Name, Risk: def.RiskLevel, Decision: decision, DetailJSON: msg.GetDetail(),
	})
	return out, nil
}

func (h *Handler) decideInPerson(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest, body string) (harness.ApprovalVerdict, error) {
	// Only a refusal counts here. Without its conversation the look at the policy spends no one-time grant.
	look := req
	look.ConversationID = ""
	if v := h.toolPolicy(def, look); v.decision == security.DecisionDeny {
		noteTrail(ctx, approvalTrail{Source: v.source, Outcome: trailRefused, Note: strings.TrimSpace(v.note)})
		return harness.ApprovalVerdict{ResultText: v.reason}, nil
	}
	out, settle, err := h.showApprovalCard(ctx, def, req, body, &gateCard{noCountdown: true})
	if err != nil {
		noteTrail(ctx, approvalTrail{Source: trailUser, Outcome: trailStopped})
		settle("failed", "")
		return harness.ApprovalVerdict{}, err
	}
	approved := out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE ||
		out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS
	trail, status := approvalTrail{Source: trailUser, Outcome: trailRejected, Note: out.note}, "failed"
	if approved {
		trail.Outcome, status = trailExecuted, "done"
	}
	noteTrail(ctx, trail)
	settle(status, out.note)
	return harness.ApprovalVerdict{Approved: approved, Note: out.note}, nil
}
