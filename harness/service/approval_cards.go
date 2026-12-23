package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

func (h *Handler) awaitToolApproval(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest, summary string) (harness.ApprovalVerdict, error) {
	if summary == gateDelegateMarker {
		return h.delegateGate(ctx, def, req)
	}
	out, settle, err := h.showApprovalCard(ctx, def, req, summary, nil)
	if err != nil {
		noteTrail(ctx, approvalTrail{Source: trailUser, Outcome: trailStopped})
		settle("failed", "")
		return harness.ApprovalVerdict{}, err
	}
	if out.timedOut {
		if out.autoAction == "approve" {
			noteTrail(ctx, approvalTrail{Source: trailTimeout, Outcome: trailExecuted})
			settle("done", "")
			return harness.ApprovalVerdict{Approved: true}, nil
		}
		noteTrail(ctx, approvalTrail{Source: trailTimeout, Outcome: trailRejected})
		reason := fmt.Sprintf("No answer within %d seconds; the approval settings reject unanswered requests.", out.autoSeconds)
		settle("failed", "")
		return harness.ApprovalVerdict{Approved: false, Note: reason}, nil
	}
	trail := approvalTrail{Source: trailUser, Outcome: trailRejected, Note: out.note}
	if out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS ||
		out.kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE {
		trail.Outcome = trailExecuted
	}
	noteTrail(ctx, trail)
	switch out.kind {
	case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS:
		h.grants.RecordGrant(req.ConversationID, h.scopeKindForReq(def.RiskLevel, req), def.Name, true, 24*time.Hour)
		settle("done", out.note)
		return harness.ApprovalVerdict{Approved: true, Note: out.note}, nil
	case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE:
		settle("done", out.note)
		return harness.ApprovalVerdict{Approved: true, Note: out.note}, nil
	default:
		settle("failed", out.note)
		return harness.ApprovalVerdict{Approved: false, Note: out.note}, nil
	}
}

// gateCard is a card shown for builtin.auto-approval (L75): its reason, and either its own countdown (wait > 0, the
// decision at zero is auto-approval's) or none (wait = 0: the user's countdown setting below applies). noCountdown is
// for what only the user may decide (user_decision.go): it waits until they answer, whatever the setting says.
type gateCard struct {
	noCountdown   bool
	reason        string
	waitSeconds   uint32
	timeoutAction string
	// record: what the gate found so far (the final safety and risk factors go on the card).
	record *aav1.GateRecord
}

// cardOutcome is how a card ended (other than the run being stopped, which is an error).
type cardOutcome struct {
	kind harnessv1.ApprovalDecisionKind
	note string
	// timedOut: the countdown reached zero; autoAction / autoSeconds are the user's countdown setting when the card
	// used it ("" for a gate card's own countdown).
	timedOut    bool
	autoAction  string
	autoSeconds uint32
	waited      time.Duration
}

// showApprovalCard appends the approval event, waits for the user or the countdown, and returns a settle func that
// patches the event's final status (the caller settles once it knows the outcome).
func (h *Handler) showApprovalCard(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest, summary string, gc *gateCard) (cardOutcome, func(status, note string), error) {
	releaseLease := h.env.AcquireLease("approval:" + def.Name)
	defer releaseLease()

	id := fmt.Sprintf("appr-%s-%d", strconv.FormatInt(time.Now().UnixMilli(), 36), h.approvalSeq.Add(1))
	evID := "ev-" + id
	scopeKind := h.scopeKindForReq(def.RiskLevel, req)
	pa := &pendingApproval{
		id:             id,
		eventID:        evID,
		conversationID: req.ConversationID,
		scopeKind:      scopeKind,
		scopeTarget:    def.Name,
		ch:             make(chan approvalDecision, 1),
	}
	h.approvalMu.Lock()
	h.approvals[id] = pa
	h.approvalMu.Unlock()

	defer func() {
		h.approvalMu.Lock()
		delete(h.approvals, id)
		hasMore := h.hasPendingApprovalsForConversationLocked(req.ConversationID)
		h.approvalMu.Unlock()
		h.markPendingChanged()
		h.setConversationPendingApproval(req.ConversationID, hasMore)
	}()

	isRemote := strings.TrimSpace(req.TargetNodeID) != "" && !node.IsLocal(req.TargetNodeID, h.selfNodeID())
	remotePrefix := ""
	if isRemote {
		remotePrefix = "[Machine: " + node.NormalizeID(req.TargetNodeID) + "] "
	}

	classification, factors := classificationForRisk(def.RiskLevel)
	if gc != nil && gc.record.GetSafety() != "" {
		classification, factors = gc.record.GetSafety(), append([]string{}, gc.record.GetRiskFactors()...)
	}
	cardSummary := summary
	if gc != nil && strings.TrimSpace(gc.reason) != "" {
		cardSummary = gc.reason
	}
	if remotePrefix != "" && strings.TrimSpace(cardSummary) != "" && !strings.HasPrefix(cardSummary, "[Machine:") {
		cardSummary = remotePrefix + cardSummary
	}
	approvalInfo := map[string]any{
		"id":             id,
		"toolName":       def.Name,
		"risk":           string(def.RiskLevel),
		"classification": classification,
		"summary":        cardSummary,
	}
	if isRemote {
		approvalInfo["machine"] = node.NormalizeID(req.TargetNodeID)
	}
	if gc != nil && strings.TrimSpace(gc.reason) != "" {
		approvalInfo["gateReason"] = cardSummary
	}
	if gc != nil && gc.record.GetSafety() != "" {
		approvalInfo["riskFactors"] = factors
	}
	// Command tools: the composer's approval card shows the command line itself (and the agent's stated purpose).
	if cmd, purpose := commandAndPurposeFromArgs(req.Arguments); cmd != "" {
		approvalInfo["command"] = cmd
		if purpose != "" {
			approvalInfo["purpose"] = purpose
		}
	}
	autoAction, autoSeconds := "", uint32(0)
	countdown := uint32(0)
	if gc != nil && gc.noCountdown {
		// Nothing to show and nothing to wait for but the answer.
	} else if gc != nil && gc.waitSeconds > 0 {
		countdown = gc.waitSeconds
		approvalInfo["timeoutAction"] = gc.timeoutAction
	} else {
		pol, _ := h.policyStore.Get()
		autoAction, autoSeconds = pol.approvalSettings().countdown()
		if autoAction != "" {
			countdown = autoSeconds
			approvalInfo["timeoutAction"] = autoAction
		}
	}
	var deadline <-chan time.Time
	if countdown > 0 {
		timer := time.NewTimer(time.Duration(countdown) * time.Second)
		defer timer.Stop()
		deadline = timer.C
		approvalInfo["deadlineUnixMs"] = time.Now().Add(time.Duration(countdown) * time.Second).UnixMilli()
	}
	payload := map[string]any{"approvalId": id, "approval": approvalInfo}

	if h.convClient != nil && req.ConversationID != "" {
		roundID := h.resolveActiveRoundID(ctx, req.ConversationID)
		metaMap := map[string]any{
			"approvalId":     id,
			"classification": classification,
			"toolName":       def.Name,
			"riskFactors":    factors,
			"createdAt":      time.Now().UTC().Format(time.RFC3339),
		}
		if isRemote {
			metaMap["machine"] = node.NormalizeID(req.TargetNodeID)
		}
		metaBytes, _ := json.Marshal(metaMap)
		payloadBytes, _ := json.Marshal(payload)
		title := remotePrefix + approvalTitle(def, req.Arguments)
		detail := remotePrefix + string(req.Arguments)
		createdAt := time.Now().UnixMilli()
		_, _ = h.convClient.AppendConversationEvent(ctx, connect.NewRequest(&convv1.AppendConversationEventRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: h.selfNodeID()},
			ConversationId: req.ConversationID,
			Event: &convv1.ConversationEventItem{
				Id:              evID,
				RoundId:         roundID,
				Kind:            "approval",
				Title:           title,
				Detail:          detail,
				Status:          "pending",
				Meta:            string(metaBytes),
				PayloadJson:     string(payloadBytes),
				CreatedAtUnixMs: createdAt,
			},
			FullDetail: detail,
		}))
		h.approvalMu.Lock()
		pa.shown = true
		pa.title = title
		pa.detail = detail
		pa.payloadJSON = string(payloadBytes)
		pa.createdAtUnixMs = createdAt
		h.approvalMu.Unlock()
		h.markPendingChanged()
		h.setConversationPendingApproval(req.ConversationID, true)
	}

	settled := false
	settle := func(status, note string) {
		if settled || h.convClient == nil || req.ConversationID == "" {
			return
		}
		settled = true
		patch := &convv1.PatchConversationEventRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: h.selfNodeID()},
			ConversationId: req.ConversationID,
			EventId:        evID,
			Status:         &status,
			FinalFlush:     true,
		}
		if n := strings.TrimSpace(note); n != "" {
			approvalInfo["decisionNote"] = n
		}
		if b, err := json.Marshal(payload); err == nil {
			pj := string(b)
			patch.PayloadJson = &pj
		}
		pCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = h.convClient.PatchConversationEvent(pCtx, connect.NewRequest(patch))
	}

	started := time.Now()
	select {
	case <-ctx.Done():
		return cardOutcome{waited: time.Since(started)}, settle, ctx.Err()
	case <-deadline:
		approvalInfo["timedOut"] = true
		return cardOutcome{timedOut: true, autoAction: autoAction, autoSeconds: autoSeconds, waited: time.Since(started)}, settle, nil
	case dec := <-pa.ch:
		return cardOutcome{kind: dec.kind, note: dec.note, waited: time.Since(started)}, settle, nil
	}
}

// commandAndPurposeFromArgs pulls the command line (and the agent's stated purpose) out of a command tool's
// arguments; non-command tools return empty strings.
func commandAndPurposeFromArgs(args json.RawMessage) (command, purpose string) {
	var p struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
		Purpose string `json:"purpose"`
	}
	if json.Unmarshal(args, &p) != nil {
		return "", ""
	}
	command = strings.TrimSpace(p.Command)
	if command == "" {
		command = strings.TrimSpace(p.Cmd)
	}
	if command == "" {
		return "", ""
	}
	return command, harness.ClampCommandPurpose(p.Purpose)
}

func (h *Handler) DecideApproval(
	_ context.Context,
	req *connect.Request[harnessv1.DecideApprovalRequest],
) (*connect.Response[harnessv1.DecideApprovalResponse], error) {
	msg := req.Msg
	apID := strings.TrimSpace(msg.GetApprovalId())
	if apID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("approval_id is required"))
	}
	dec := msg.GetDecision()
	switch dec {
	case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
		harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS,
		harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT:
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid approval decision %v", dec))
	}

	if strings.HasPrefix(apID, "grant:") {
		// Direct pre-grant recording from ACP `session/request_permission` user approval so double-gating never occurs!
		convID := strings.TrimSpace(msg.GetConversationId())
		if convID == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required for pre-grant approval_id"))
		}
		rest := strings.TrimPrefix(apID, "grant:")
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("malformed pre-grant approval_id %q", apID))
		}
		kind := strings.TrimSpace(parts[0])
		baseKind, _, _ := strings.Cut(kind, "@")
		target := strings.TrimSpace(parts[1])
		if (baseKind != "write" && baseKind != "exec" && baseKind != "any") || target == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("malformed pre-grant scope in approval_id %q", apID))
		}
		switch dec {
		case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS:
			h.grants.RecordGrant(convID, kind, target, true, 24*time.Hour)
		case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE:
			h.grants.RecordGrant(convID, kind, target, false, 60*time.Second)
		case harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT:
			// Explicit reject on pre-grant records zero grant.
		}
		return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: true}), nil
	}

	if !validHarnessApprovalIDRe.MatchString(apID) {
		if strings.HasPrefix(apID, "ap-") {
			// Belongs to `acp-host` (`DecideAcpApproval`), not `core.harness` — return `Resolved: false` so UI cascades cleanly!
			return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: false}), nil
		}
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("malformed approval_id %q", apID))
	}

	h.approvalMu.Lock()
	pa, ok := h.approvals[apID]
	if ok && strings.TrimSpace(msg.GetConversationId()) != "" && pa.conversationID != "" && strings.TrimSpace(msg.GetConversationId()) != pa.conversationID {
		h.approvalMu.Unlock()
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("conversation_id %q does not match approval %q", msg.GetConversationId(), apID))
	}
	if ok {
		delete(h.approvals, apID)
	}
	h.approvalMu.Unlock()
	if !ok {
		return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: false}), nil
	}

	select {
	case pa.ch <- approvalDecision{kind: dec, note: strings.TrimSpace(msg.GetNote())}:
	default:
	}
	return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: true}), nil
}

// approvalTitle names a tool approval the way that call's row in the flow names it (the assimilation every host uses:
// 「运行 安装依赖」), not by the tool's title written for models ("Execute Supervised Command"); a tool the assimilation
// cannot name keeps its title.
func approvalTitle(def harness.ToolDefinition, args json.RawMessage) string {
	ev := harness.AssimilateToolUpdate(acp.NormalizedUpdate{Title: def.Name, HasTitle: true, RawInput: args, Status: "pending"},
		def.Name, "", string(args), 0, 0, "", nil)
	if t := strings.TrimSpace(ev.Title); t != "" && t != def.Name {
		return strings.TrimSpace(ev.ActionLabel + " " + t)
	}
	if t := strings.TrimSpace(def.Title); t != "" {
		return t
	}
	return def.Name
}
