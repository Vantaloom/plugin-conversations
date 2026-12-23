package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
)

// L75 phase 2: the host's auto mode for the agents that have none of their own (Claude Code and Codex off the official
// subscription, Antigravity, pi — whatever the adapter did not declare AcpLaunchPlan.agent_native_auto_mode for).
//
// The agent is put in the mode where it asks for every command (Claude Code `default`, Codex `untrusted`, Antigravity
// accept-edits, pi always asks), and each of its permission requests is answered here through builtin.auto-approval —
// the same ladder harness runs for Vantaloom's own tools: the mechanical classifier, JEV, the approval model as JEV's
// stand-in, danger reflection (phase 3: each adapter's own way behind `_vantaloom/danger_reflection/ask`, see
// danger_reflection.go; no conclusion ⇒ the guardrail window) and the window card. The command is recognised with the
// same assimilation as the call's row in the flow.
//
// A rejection goes back as the reject option plus the reason (acp.RejectWithReason): an agent that declared
// acp.AgentMetaPermissionRejectReason hands it to its model as the call's result (Claude Code's deny message, pi's
// block reason); for the others the reason goes into the conversation inbox — Codex takes it right after the declined
// item and steers it into the running turn; Antigravity's relay takes it when the declined call ends and steers it in
// with a second session/prompt (L83).

// AutoApproval is the part of builtin.auto-approval acp-host calls.
type AutoApproval interface {
	DecideToolCall(context.Context, *connect.Request[aav1.DecideToolCallRequest]) (*connect.Response[aav1.DecideToolCallResponse], error)
	ResolveHumanCard(context.Context, *connect.Request[aav1.ResolveHumanCardRequest]) (*connect.Response[aav1.ResolveHumanCardResponse], error)
	WarmGate(context.Context, *connect.Request[aav1.WarmGateRequest]) (*connect.Response[aav1.WarmGateResponse], error)
}

// hostAutoUnavailableText: auto mode was chosen but no gate can run it (harness says the same for Vantaloom's tools).
const hostAutoUnavailableText = "[REFUSED] 自动模式需要启用「自动审批」插件，这台机器上它没有在运行；这次工具调用没有执行。"

var errInboxUnavailable = errors.New("conversation inbox unavailable")

// gateRejectionSource is the inbox source of a rejection reason delivered through the inbox.
const gateRejectionSource = "auto-approval"

func isAutoPermissionMode(modeID string) bool {
	return strings.EqualFold(strings.TrimSpace(modeID), "auto")
}

// usesNativeAutoMode: auto mode on a launch whose adapter declared the agent's own auto mode (「有的全用他们的」).
func (s *managedACPSession) usesNativeAutoMode(modeID string) bool {
	return isAutoPermissionMode(modeID) && s.nativeAutoMode
}

// usesHostAutoMode: auto mode run by the host (JEV + auto approval + danger reflection).
func (s *managedACPSession) usesHostAutoMode(modeID string) bool {
	return isAutoPermissionMode(modeID) && !s.nativeAutoMode
}

// gateCall is what the gate sees of one permission request.
type gateCall struct {
	// toolName: the agent's own name of the tool (shown in the record: Bash, exec_command, run_command, bash…).
	toolName string
	// command: the command line it would run ("" for a call without one).
	command string
	// arguments: the call's input (JSON).
	arguments string
	// risk: the harness risk level of a call without a command (system_exec / external_network); "" = unknown.
	risk string
	// write: a file edit — approved at once (auto mode lets edits through, as harness does).
	write bool
	// hostTool: one of Vantaloom's own tools through the agent's mount — harness runs the gate when it executes it.
	hostTool bool
}

// gateCallOf recognises the call the way its row in the flow does (the row's tool, when the agent announced it first).
func (s *managedACPSession) gateCallOf(tc acp.PermissionToolCall) gateCall {
	var prevTool, prevKind, prevInput string
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil {
		if open := ts.openTools[tc.ToolCallID]; open != nil {
			prevTool, prevKind, prevInput = open.toolName, open.acpKind, open.rawInput
		}
	}
	root, roots := s.workspaceRoot, s.workspaceRoots
	s.mu.Unlock()
	profile := s.effectiveToolProfile()

	ev := harness.AssimilateToolUpdateWithProfile(profile, acp.NormalizedUpdate{
		ToolCallID: tc.ToolCallID,
		Title:      tc.Title,
		HasTitle:   strings.TrimSpace(tc.Title) != "",
		ToolKind:   tc.Kind,
		Status:     "pending",
		RawInput:   tc.RawInput,
		Locations:  tc.Locations,
		Meta:       tc.Meta,
	}, prevTool, prevKind, prevInput, 0, 0, root, roots)

	named := permissionToolName(tc)
	raw := adapterkit.FirstNonEmpty(named, prevTool, harness.ToolNameFromTitle(tc.Title), tc.Title)
	call := gateCall{toolName: adapterkit.FirstNonEmpty(named, prevTool, ev.OriginTool, tc.Title, tc.Kind, "acp_tool")}
	if in := strings.TrimSpace(string(tc.RawInput)); in != "" && in != "null" {
		call.arguments = in
	} else {
		call.arguments = adapterkit.FirstNonEmpty(prevInput, ev.CanonicalArgsJSON, "{}")
	}
	switch {
	case profile.IsHostMountedTool(raw):
		call.hostTool = true
	case tc.Kind == "edit" || tc.Kind == "delete" || tc.Kind == "move" || ev.FlowKind == "change":
		call.write = true
	}
	if sm := ev.ShellMeta; sm != nil {
		switch sm.ProcessAction {
		case "":
			call.command = strings.TrimSpace(sm.Command)
		case "input":
			call.command = strings.TrimSpace(sm.Input)
		}
	}
	if call.command == "" {
		switch adapterkit.FirstNonEmpty(tc.Kind, ev.ACPKind) {
		case "execute":
			call.risk = "system_exec"
		case "fetch":
			call.risk = "external_network"
		}
	}
	return call
}

// permissionToolName is the tool the agent named in its permission request (_meta.toolName, as on its tool_call updates).
func permissionToolName(tc acp.PermissionToolCall) string {
	if tc.Meta == nil {
		return ""
	}
	name, _ := tc.Meta["toolName"].(string)
	return strings.TrimSpace(name)
}

// answerInHostAutoMode answers one permission request in the host's auto mode.
func (s *managedACPSession) answerInHostAutoMode(ctx context.Context, p acp.RequestPermissionParams, approvalID, evID string) (acp.RequestPermissionResult, error) {
	call := s.gateCallOf(p.ToolCall)
	if call.write || call.hostTool {
		return allowOnce(p.Options), nil
	}
	aa := s.host.autoApproval
	note := func(t *approvalTrail) { s.noteBrokerTrail(p.ToolCall.ToolCallID, t) }
	if aa == nil {
		note(&approvalTrail{Source: trailGate, Outcome: trailRefused, GateError: "自动审批插件没有在运行"})
		return s.rejectWithReason(ctx, p, hostAutoUnavailableText), nil
	}
	gctx, cancel := s.turnBoundContext(ctx)
	defer cancel()

	s.mu.Lock()
	roundID := ""
	if s.activeTurn != nil {
		roundID = s.activeTurn.roundID
	}
	sid := s.acpSessionID
	s.mu.Unlock()
	primary, roots := s.host.resolveConversationRoots(s.conversationID, "")
	res, err := aa.DecideToolCall(gctx, connect.NewRequest(&aav1.DecideToolCallRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: s.conversationID,
		SessionId:      sid,
		ToolCallId:     p.ToolCall.ToolCallID,
		ToolName:       call.toolName,
		ArgumentsJson:  call.arguments,
		RiskLevel:      call.risk,
		ModeId:         "auto",
		AgentKind:      s.baseRuntimeID,
		WorkspaceRoot:  primary,
		WorkspaceRoots: roots,
		RoundId:        roundID,
		Command:        call.command,
	}))
	if gctx.Err() != nil {
		note(&approvalTrail{Source: trailGate, Outcome: trailStopped})
		return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}, nil
	}
	if err != nil {
		note(&approvalTrail{Source: trailGate, Outcome: trailRefused, GateError: err.Error()})
		return s.rejectWithReason(ctx, p, hostAutoUnavailableText+"（"+err.Error()+"）"), nil
	}
	if res.Msg.GetOutcome() != aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN {
		note(gateTrail(res.Msg.GetRecord(), res.Msg.GetOutcome()))
	}
	switch res.Msg.GetOutcome() {
	case aav1.GateOutcome_GATE_OUTCOME_EXECUTE:
		return allowOnce(p.Options), nil
	case aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN:
		return s.answerGateCard(ctx, gctx, p, approvalID, evID, res.Msg), nil
	default:
		return s.rejectWithReason(ctx, p, res.Msg.GetResultText()), nil
	}
}

// turnBoundContext is ctx, also cancelled when the turn is stopped or the agent goes away.
func (s *managedACPSession) turnBoundContext(ctx context.Context) (context.Context, context.CancelFunc) {
	gctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	var turnCtx context.Context
	if ts := s.activeTurn; ts != nil {
		turnCtx = ts.promptCtx
	}
	s.mu.Unlock()
	stop := func() bool { return false }
	if turnCtx != nil {
		stop = context.AfterFunc(turnCtx, cancel)
	}
	if s.peer != nil {
		go func() {
			select {
			case <-s.peer.Done():
				cancel()
			case <-gctx.Done():
			}
		}()
	}
	return gctx, func() {
		stop()
		cancel()
	}
}

func allowOnce(options []acp.PermissionOption) acp.RequestPermissionResult {
	if optID := pickOptionID(options, true, false); optID != "" {
		return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID}}
	}
	return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}
}

// rejectWithReason rejects with the gate's wording as the reason. An agent that does not take the reason with the
// answer gets it through the inbox first, so it is there when the agent next looks (Codex: right after the declined
// item; Antigravity: when the declined call ends).
func (s *managedACPSession) rejectWithReason(ctx context.Context, p acp.RequestPermissionParams, reason string) acp.RequestPermissionResult {
	optID := pickOptionID(p.Options, false, false)
	if optID == "" {
		return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}
	}
	s.mu.Lock()
	caps := s.agentCaps
	s.mu.Unlock()
	if !acp.AgentTakesRejectReason(caps) && strings.TrimSpace(reason) != "" {
		tool := adapterkit.FirstNonEmpty(p.ToolCall.Title, p.ToolCall.ToolCallID)
		if err := s.host.queueGateRejection(context.WithoutCancel(ctx), s.conversationID, tool, reason); err != nil {
			log.Printf("[acp-host] auto mode rejection reason for %s: %v", s.conversationID, err)
		}
	}
	return acp.RejectWithReason(optID, reason)
}

// queueGateRejection puts a rejection's reason in the conversation inbox (the agent reads it at its next step, or —
// for one that cannot take anything mid-turn — when the turn is over).
func (h *Handler) queueGateRejection(ctx context.Context, convID, tool, reason string) error {
	if h.convClient == nil || !inboxEligible(convID) {
		return errInboxUnavailable
	}
	aCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.AppendQueuedPrompt(aCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Item: &conversationsv1.QueuedPromptItem{
			Kind:        inboxKindNotice,
			Content:     gateRejectionText(tool, reason),
			Source:      gateRejectionSource,
			SourceLabel: "自动审批",
		},
	}))
	if err != nil {
		return err
	}
	_, err = h.dispatchIdleInbox(convID, []string{res.Msg.GetItem().GetId()}, false)
	return err
}

// gateRejectionText is what the agent reads (English lead, like its other notices; the gate's wording verbatim).
func gateRejectionText(tool, reason string) string {
	what := "your tool call"
	if t := strings.TrimSpace(tool); t != "" {
		what += " (" + t + ")"
	}
	return "Vantaloom's auto mode did not run " + what + ". Take this as that call's result:\n" + strings.TrimSpace(reason)
}

// answerGateCard shows the card the gate asked for (the guardrail window: a countdown and what happens at zero) on the
// host's own approval card, then lets auto-approval finish the decision.
func (s *managedACPSession) answerGateCard(ctx, gctx context.Context, p acp.RequestPermissionParams, approvalID, evID string, decision *aav1.DecideToolCallResponse) acp.RequestPermissionResult {
	card, rec := decision.GetHumanCard(), decision.GetRecord()
	caption := s.approvalCaption(p.ToolCall)
	s.mu.Lock()
	roundID, runID := "", ""
	if s.activeTurn != nil {
		roundID, runID = s.activeTurn.roundID, s.activeTurn.runID
	}
	pa := &pendingApproval{
		approvalID:     approvalID,
		conversationID: s.conversationID,
		eventID:        evID,
		roundID:        roundID,
		toolKind:       p.ToolCall.Kind,
		grantKind:      "exec",
		grantTarget:    p.ToolCall.Title,
		call:           p.ToolCall,
		options:        p.Options,
		decisionCh:     make(chan acp.ApprovalDecisionOutcome, 1),
		payload:        approvalPayload(approvalID, p.ToolCall),
		gateToken:      card.GetToken(),
	}
	pa.title = adapterkit.FirstNonEmpty(caption, p.ToolCall.ToolCallID, "请求执行受控操作")
	pa.agentTitle = adapterkit.FirstNonEmpty(p.ToolCall.Title, p.ToolCall.ToolCallID)
	pa.createdAtUnixMs = time.Now().UnixMilli()
	info, _ := pa.payload["approval"].(map[string]any)
	if reason := strings.TrimSpace(card.GetReason()); reason != "" && info != nil {
		info["summary"] = reason
		info["gateReason"] = reason
	}
	factors := append([]string{}, rec.GetRiskFactors()...)
	if rec.GetSafety() != "" && info != nil {
		info["classification"], info["riskFactors"] = rec.GetSafety(), factors
	}
	var deadline <-chan time.Time
	if wait := card.GetWaitSeconds(); wait > 0 {
		timer := time.NewTimer(time.Duration(wait) * time.Second)
		defer timer.Stop()
		deadline = timer.C
		if info != nil {
			info["deadlineUnixMs"] = time.Now().Add(time.Duration(wait) * time.Second).UnixMilli()
			info["timeoutAction"] = card.GetTimeoutAction()
		}
	}
	payloadBytes, _ := json.Marshal(pa.payload)
	s.approvals[approvalID] = pa
	s.mu.Unlock()

	s.host.registerApprovalRoute(approvalID, s)
	s.host.markPendingChanged()
	metaBytes, _ := json.Marshal(map[string]any{
		"approvalId":     approvalID,
		"classification": adapterkit.FirstNonEmpty(rec.GetSafety(), "risky"),
		"riskFactors":    factors,
		"toolName":       adapterkit.FirstNonEmpty(p.ToolCall.Kind, "acp_tool"),
		"createdAt":      time.Now().UTC().Format(time.RFC3339),
	})
	s.host.appendConvEvent(s.conversationID, &conversationsv1.ConversationEventItem{
		Id:              evID,
		RoundId:         roundID,
		RunId:           runID,
		Kind:            "approval",
		Title:           pa.title,
		Status:          "pending",
		Meta:            string(metaBytes),
		PayloadJson:     string(payloadBytes),
		CreatedAtUnixMs: pa.createdAtUnixMs,
	}, "")
	s.host.setConversationRunning(s.conversationID, true, true)
	defer func() {
		s.mu.Lock()
		delete(s.approvals, approvalID)
		stillRunning := s.activeTurn != nil
		s.mu.Unlock()
		s.host.unregisterApprovalRoute(approvalID)
		s.host.markPendingChanged()
		s.host.setConversationRunning(s.conversationID, stillRunning, s.awaitsUser(""))
	}()

	started := time.Now()
	resolve := &aav1.ResolveHumanCardRequest{Target: &commonv1.NodeTarget{NodeId: "local"}, Token: card.GetToken()}
	select {
	case <-deadline:
		decision := harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT
		if card.GetTimeoutAction() == "approve" {
			decision = harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE
		}
		if s.decideApproval(approvalID, decision, "") {
			<-pa.decisionCh
			resolve.TimedOut = true
		} else {
			// Someone settled it at the same moment (the user, or the turn ending).
			settleFromDecision(resolve, <-pa.decisionCh, pa)
		}
	case dec := <-pa.decisionCh:
		settleFromDecision(resolve, dec, pa)
	case <-gctx.Done():
		failed := "failed"
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: s.conversationID, EventId: evID, Status: &failed, FinalFlush: true,
		})
		resolve.Cancelled = true
	}
	resolve.WaitedMs = uint32(time.Since(started).Milliseconds())

	// The record is written even when the run was stopped.
	res, err := s.host.autoApproval.ResolveHumanCard(context.WithoutCancel(ctx), connect.NewRequest(resolve))
	if err != nil {
		trail := gateTrail(rec, aav1.GateOutcome_GATE_OUTCOME_REJECT)
		trail.GateError = err.Error()
		s.noteBrokerTrail(p.ToolCall.ToolCallID, trail)
	} else {
		s.noteBrokerTrail(p.ToolCall.ToolCallID, gateTrail(res.Msg.GetRecord(), res.Msg.GetOutcome()))
	}
	if resolve.Cancelled {
		return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}
	}
	if err != nil {
		return s.rejectWithReason(ctx, p, "[REJECTED] 自动审批没能完成这张卡的裁决："+err.Error())
	}
	if res.Msg.GetOutcome() == aav1.GateOutcome_GATE_OUTCOME_EXECUTE {
		return allowOnce(p.Options)
	}
	return s.rejectWithReason(ctx, p, res.Msg.GetResultText())
}

// settleFromDecision fills the resolve request from a click (or the turn ending, which cancels the card).
func settleFromDecision(resolve *aav1.ResolveHumanCardRequest, dec acp.ApprovalDecisionOutcome, pa *pendingApproval) {
	if dec.Cancelled {
		resolve.Cancelled = true
		return
	}
	resolve.Approved = dec.Approved
	resolve.Note = pa.decisionNote
}

// warmGate tells builtin.auto-approval a guarded turn is starting (it warms the JEV connection). Fire and forget:
// a failure only costs the first command a cold connection.
func (h *Handler) warmGate(convID, modeID string) {
	if h.autoApproval == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := h.autoApproval.WarmGate(ctx, connect.NewRequest(&aav1.WarmGateRequest{
			Target: &commonv1.NodeTarget{NodeId: "local"}, ConversationId: convID, ModeId: modeID,
		})); err != nil {
			h.logWarmGateFailure(err)
		}
	}()
}

var lastWarmGateLog atomic.Int64

// logWarmGateFailure logs at most once per ten minutes (the plugin may simply be switched off).
func (h *Handler) logWarmGateFailure(err error) {
	now := time.Now().UnixMilli()
	last := lastWarmGateLog.Load()
	if now-last < (10*time.Minute).Milliseconds() || !lastWarmGateLog.CompareAndSwap(last, now) {
		return
	}
	log.Printf("[acp-host] warm the auto-approval gate: %v", err)
}

// turnNeedsGate: a turn in this mode goes through builtin.auto-approval (approval mode for Vantaloom's tools, the
// host's auto mode for everything); unrestricted and an agent's own auto mode do not.
func (s *managedACPSession) turnNeedsGate(modeID string) bool {
	m := strings.TrimSpace(modeID)
	switch {
	case m == "" || isBypassPermissionMode(m):
		return false
	case isAutoPermissionMode(m):
		return !s.nativeAutoMode
	default:
		return isAutoEditPermissionMode(m)
	}
}
