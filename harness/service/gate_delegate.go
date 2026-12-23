package service

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/harness"
)

// L75: approval and auto mode are decided by builtin.auto-approval — the same gate this file has always been, with
// the legacy ladder behind it (mechanical classifier, JEV, the approval model, danger reflection, the guardrail
// window). Harness keeps what it already owned: the user's policy rules, read-only tools, unrestricted mode, the
// approval whitelist, grants, and the approval cards themselves (auto-approval asks for a card; harness shows it and
// hands the answer back).
//
// Official-subscription agents that have their own auto mode keep it (「有的全用他们的」): acp-host marks their
// calls AgentNativeAuto and harness treats them as it always did.

// AutoApproval is the part of builtin.auto-approval harness calls.
type AutoApproval interface {
	DecideToolCall(context.Context, *connect.Request[aav1.DecideToolCallRequest]) (*connect.Response[aav1.DecideToolCallResponse], error)
	ResolveHumanCard(context.Context, *connect.Request[aav1.ResolveHumanCardRequest]) (*connect.Response[aav1.ResolveHumanCardResponse], error)
}

// gateDelegateMarker is the PolicyEvaluator's reason that routes ApprovalGate to delegateGate.
const gateDelegateMarker = "core.harness:auto-approval"

// autoModeUnavailableText: auto mode was chosen but no gate can run it on this machine.
const autoModeUnavailableText = "[REFUSED] 自动模式需要启用「自动审批」插件，这台机器上它没有在运行；这次工具调用没有执行。"

func isAutoPermissionMode(modeID string) bool {
	return strings.EqualFold(strings.TrimSpace(modeID), "auto")
}

// delegatesGate: approval mode when auto-approval is wired; auto mode always (unless the agent's own auto mode
// guards the call) — without the plugin auto mode refuses rather than running unguarded.
func (h *Handler) delegatesGate(req harness.InvokeRequest) bool {
	switch {
	case isAutoPermissionMode(req.ModeID):
		return !req.AgentNativeAuto
	case isApprovalEditPermissionMode(req.ModeID):
		return h.autoApproval != nil
	default:
		return false
	}
}

func (h *Handler) delegateGate(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest) (harness.ApprovalVerdict, error) {
	return h.delegateGateWithSummary(ctx, def, req, "", "")
}

// delegateGateWithSummary: command is set for an action whose name does not tell the gate that it runs one (ACP
// terminal/create); the gate recognises Vantaloom's own command tools by name.
func (h *Handler) delegateGateWithSummary(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest, fallbackSummary, command string) (harness.ApprovalVerdict, error) {
	if h.autoApproval == nil {
		noteTrail(ctx, approvalTrail{Source: trailGate, Outcome: trailRefused, GateError: "自动审批插件没有在运行"})
		return harness.ApprovalVerdict{ResultText: autoModeUnavailableText}, nil
	}
	res, err := h.autoApproval.DecideToolCall(ctx, connect.NewRequest(&aav1.DecideToolCallRequest{
		ConversationId: req.ConversationID,
		SessionId:      req.ACPSessionID,
		ToolCallId:     req.ToolCallID,
		ToolName:       def.Name,
		ArgumentsJson:  string(req.Arguments),
		RiskLevel:      string(def.RiskLevel),
		ModeId:         req.ModeID,
		AgentKind:      req.AgentKind,
		WorkspaceRoot:  req.WorkspaceRoot,
		WorkspaceRoots: req.WorkspaceRoots,
		RoundId:        req.RoundID,
		Command:        command,
	}))
	if err != nil {
		if ctx.Err() != nil {
			noteTrail(ctx, approvalTrail{Source: trailGate, Outcome: trailStopped})
			return harness.ApprovalVerdict{}, ctx.Err()
		}
		if isAutoPermissionMode(req.ModeID) {
			noteTrail(ctx, approvalTrail{Source: trailGate, Outcome: trailRefused, GateError: err.Error()})
			return harness.ApprovalVerdict{ResultText: autoModeUnavailableText + "（" + err.Error() + "）"}, nil
		}
		// Approval mode without a working gate plugin: the plain card — every risky call still needs a person.
		noteGateError(ctx, err)
		return h.awaitToolApproval(ctx, def, req, fallbackSummary)
	}
	if res.Msg.GetOutcome() != aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN {
		noteGateRecord(ctx, res.Msg.GetRecord(), res.Msg.GetOutcome(), nil)
	}
	switch res.Msg.GetOutcome() {
	case aav1.GateOutcome_GATE_OUTCOME_EXECUTE:
		return harness.ApprovalVerdict{Approved: true}, nil
	case aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN:
		return h.gateCard(ctx, def, req, res.Msg, fallbackSummary)
	default:
		return harness.ApprovalVerdict{ResultText: res.Msg.GetResultText()}, nil
	}
}

// gateCard shows the card auto-approval asked for and hands the answer back for the final decision.
func (h *Handler) gateCard(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest, decision *aav1.DecideToolCallResponse, fallbackSummary string) (harness.ApprovalVerdict, error) {
	card := decision.GetHumanCard()
	out, settle, cardErr := h.showApprovalCard(ctx, def, req, fallbackSummary, &gateCard{
		reason: card.GetReason(), waitSeconds: card.GetWaitSeconds(), timeoutAction: card.GetTimeoutAction(),
		record: decision.GetRecord(),
	})
	resolve := &aav1.ResolveHumanCardRequest{Token: card.GetToken(), Note: out.note, WaitedMs: uint32(out.waited.Milliseconds())}
	switch {
	case cardErr != nil:
		resolve.Cancelled = true
	case out.timedOut && card.GetWaitSeconds() > 0:
		resolve.TimedOut = true
	case out.timedOut:
		resolve.HarnessTimeoutAction = out.autoAction
	default:
		resolve.Approved = out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE ||
			out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS
		if out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS {
			h.grants.RecordGrant(req.ConversationID, h.scopeKindForReq(def.RiskLevel, req), def.Name, true, 24*time.Hour)
		}
	}
	// The binary second pass after a timeout is a model call: it may outlive the card, never the run.
	rctx := ctx
	if cardErr != nil {
		rctx = context.WithoutCancel(ctx)
	}
	res, err := h.autoApproval.ResolveHumanCard(rctx, connect.NewRequest(resolve))
	if err != nil {
		noteGateRecord(ctx, decision.GetRecord(), aav1.GateOutcome_GATE_OUTCOME_REJECT, err)
	} else {
		noteGateRecord(ctx, res.Msg.GetRecord(), res.Msg.GetOutcome(), nil)
	}
	if cardErr != nil {
		settle("failed", "")
		return harness.ApprovalVerdict{}, cardErr
	}
	if err != nil {
		settle("failed", "")
		if ctx.Err() != nil {
			return harness.ApprovalVerdict{}, ctx.Err()
		}
		return harness.ApprovalVerdict{ResultText: "[REJECTED] 自动审批没能完成这张卡的裁决：" + err.Error()}, nil
	}
	approved := res.Msg.GetOutcome() == aav1.GateOutcome_GATE_OUTCOME_EXECUTE
	if approved {
		settle("done", out.note)
		return harness.ApprovalVerdict{Approved: true, Note: userNoteOnApproval(resolve, out.note)}, nil
	}
	settle("failed", out.note)
	return harness.ApprovalVerdict{ResultText: res.Msg.GetResultText()}, nil
}

// userNoteOnApproval: the user's own words ride along with the result (as on any card); a timeout has none.
func userNoteOnApproval(r *aav1.ResolveHumanCardRequest, note string) string {
	if r.GetTimedOut() || r.GetHarnessTimeoutAction() != "" {
		return ""
	}
	return note
}
