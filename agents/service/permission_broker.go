package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

type pendingApproval struct {
	approvalID     string
	conversationID string
	eventID        string
	roundID        string
	toolKind       string
	grantKind      string
	grantTarget    string
	// call is what the user is asked about: a one-time approval covers it and nothing else (rememberApproval).
	call       acp.PermissionToolCall
	options    []acp.PermissionOption
	decisionCh chan acp.ApprovalDecisionOutcome
	// payload is the approval event's payload (command / purpose for the composer card); the user's note is
	// written back into it when they decide.
	payload map[string]any
	// title / createdAtUnixMs: the event's, for the list of what waits on the user (pending_inputs.go). The title
	// is the flow row's caption of the call (approval_caption.go); agentTitle is the agent's own, which the note
	// sent back to the agent names.
	title           string
	agentTitle      string
	createdAtUnixMs int64
	// gateToken: the card is the host's auto mode asking (permission_auto.go): auto-approval's token for ResolveHumanCard.
	// decisionNote: the note the user decided with (set before the decision is sent on decisionCh).
	gateToken    string
	decisionNote string
}

func (h *Handler) registerApprovalRoute(approvalID string, s *managedACPSession) {
	h.approvalMu.Lock()
	h.approvalIndex[approvalID] = s
	h.approvalMu.Unlock()
}

func (h *Handler) unregisterApprovalRoute(approvalID string) {
	h.approvalMu.Lock()
	delete(h.approvalIndex, approvalID)
	h.approvalMu.Unlock()
}

// noteCardTrail records how the host's own card ended.
func (s *managedACPSession) noteCardTrail(pa *pendingApproval, dec acp.ApprovalDecisionOutcome, timedOut bool) {
	t := &approvalTrail{Source: trailUser, Outcome: trailRejected}
	if timedOut {
		t.Source = trailTimeout
	}
	switch {
	case dec.Cancelled:
		t.Outcome = trailStopped
	case dec.Approved:
		t.Outcome = trailExecuted
	}
	s.mu.Lock()
	t.Note = pa.decisionNote
	s.mu.Unlock()
	s.noteBrokerTrail(pa.call.ToolCallID, t)
}

// rememberApproval keeps what the user's approval covers beyond the permission request itself, so that the same call is
// not asked about a second time when it comes back through Vantaloom (its mounted tools, fs/write_text_file,
// terminal/create). Confirming a plan (switch_mode) has no call behind it: nothing is kept, not even for 「始终允许」.
func (s *managedACPSession) rememberApproval(pa *pendingApproval, allowAlways bool) {
	if pa.toolKind == "switch_mode" {
		return
	}
	if allowAlways {
		s.host.grants.RecordGrant(s.conversationID, pa.grantKind, pa.grantTarget, true, 0)
		s.host.recordHarnessPreGrant(s.conversationID, pa.grantKind, pa.grantTarget)
		return
	}
	if call, ok := s.mountedCallOf(pa.call); ok {
		s.host.approvedCalls.add(call)
		return
	}
	switch pa.grantKind {
	case "write":
		for _, loc := range pa.call.Locations {
			s.host.grants.RecordGrant(s.conversationID, "write", loc.Path, false, approvedCallTTL)
		}
	case "exec":
		if info, _ := pa.payload["approval"].(map[string]any); info != nil {
			if command, _ := info["command"].(string); command != "" {
				s.host.grants.RecordGrant(s.conversationID, "exec", command, false, approvedCallTTL)
			}
		}
	}
}

// recordHarnessPreGrant passes a 「始终允许」 on to harness, for the calls that go through its own gate.
func (h *Handler) recordHarnessPreGrant(conversationID, grantKind, grantTarget string) {
	if h.harnessClient == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = h.harnessClient.DecideApproval(ctx, connect.NewRequest(&harnessv1.DecideApprovalRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: conversationID,
		ApprovalId:     "grant:" + grantKind + ":" + grantTarget,
		Decision:       harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS,
	}))
}

func (h *Handler) DecideAcpApproval(
	ctx context.Context,
	req *connect.Request[acphostv1.DecideAcpApprovalRequest],
) (*connect.Response[acphostv1.DecideAcpApprovalResponse], error) {
	apID := strings.TrimSpace(req.Msg.GetApprovalId())
	h.approvalMu.RLock()
	sess := h.approvalIndex[apID]
	h.approvalMu.RUnlock()
	if sess == nil && req.Msg.GetConversationId() != "" {
		h.sessMu.Lock()
		sess = h.sessions[req.Msg.GetConversationId()]
		h.sessMu.Unlock()
	}
	if sess == nil {
		return connect.NewResponse(&acphostv1.DecideAcpApprovalResponse{Resolved: false}), nil
	}
	note := strings.TrimSpace(req.Msg.GetNote())
	sess.mu.Lock()
	tool := ""
	gate := false
	if pa := sess.approvals[apID]; pa != nil {
		tool = pa.agentTitle
		gate = pa.gateToken != ""
	}
	sess.mu.Unlock()
	ok := sess.decideApproval(apID, req.Msg.GetDecision(), note)
	delivered := false
	approved := req.Msg.GetDecision() == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE ||
		req.Msg.GetDecision() == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS
	if ok && note != "" && gate && !approved {
		// The auto mode's card: a rejection's note is part of the reason the agent gets with the answer (permission_auto.go).
		delivered = true
	} else if ok && note != "" {
		if err := sess.host.queueApprovalNote(ctx, sess.conversationID, tool, approved, note); err != nil {
			log.Printf("[acp-host] approval note for %s: %v", sess.conversationID, err)
		} else {
			delivered = true
		}
	}
	return connect.NewResponse(&acphostv1.DecideAcpApprovalResponse{Resolved: ok, NoteDelivered: delivered}), nil
}

func isBypassPermissionMode(modeID string) bool {
	switch strings.ToLower(strings.TrimSpace(modeID)) {
	case "unrestricted", "turbo", "bypasspermissions", "bypass-permissions", "danger", "bypass", "yolo", "full-auto":
		return true
	default:
		return false
	}
}

func isAutoEditPermissionMode(modeID string) bool {
	switch strings.ToLower(strings.TrimSpace(modeID)) {
	case "acceptedits", "accept-edits", "accept_edits", "approval", "auto":
		return true
	default:
		return false
	}
}

// turnPermissionMode is the mode a turn runs in: auto and danger mode have to be named, everything else is approval
// mode. An empty mode means nobody picked one — a conversation no turn ever ran in (one that vantaloom_session_create or
// a fork made, woken by a message) or one recorded before the mode was kept — and an unknown one says nothing about
// what the user allowed.
func turnPermissionMode(modeID string) string {
	modeID = strings.TrimSpace(modeID)
	if isBypassPermissionMode(modeID) || isAutoEditPermissionMode(modeID) {
		return modeID
	}
	return "acceptEdits"
}

func normalizeModeKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	return s
}

func isHostPermissionPolicyMode(modeID string) bool {
	if isBypassPermissionMode(modeID) || isAutoEditPermissionMode(modeID) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(modeID)) {
	case "default", "ask":
		return true
	default:
		return false
	}
}

func (s *managedACPSession) resolveWireModeID(requested string) (string, bool) {
	reqTrim := strings.TrimSpace(requested)
	if reqTrim == "" {
		return "", true
	}
	if len(s.advertisedModes) == 0 {
		return reqTrim, false
	}
	// L75: the host's auto mode puts an agent that lists its own modes in the one that asks for every command (its
	// approval mode: Antigravity's accept-edits), never in the agent's own "auto" — that one only when the adapter
	// declared it for this launch (nativeAutoMode).
	if strings.EqualFold(reqTrim, "auto") && !s.nativeAutoMode {
		reqTrim = "approval"
	}
	normReq := normalizeModeKey(reqTrim)
	for _, adv := range s.advertisedModes {
		if strings.EqualFold(adv, reqTrim) || normalizeModeKey(adv) == normReq {
			return adv, false
		}
	}
	// Map Vantaloom "approval" -> advertised "accept-edits" / "acceptEdits"
	if strings.EqualFold(reqTrim, "approval") {
		for _, adv := range s.advertisedModes {
			if normalizeModeKey(adv) == "acceptedits" {
				return adv, false
			}
		}
	}
	// Map Vantaloom "unrestricted" (危险模式 / Turbo / YOLO / bypassPermissions):
	// prefer advertised turbo/bypass/yolo mode; otherwise put agent in "accept-edits" while acp-host auto-approves all command permissions.
	if isBypassPermissionMode(reqTrim) {
		for _, adv := range s.advertisedModes {
			nk := normalizeModeKey(adv)
			if nk == "turbo" || nk == "bypasspermissions" || nk == "unrestricted" || nk == "yolo" || nk == "fullauto" {
				return adv, false
			}
		}
		for _, adv := range s.advertisedModes {
			if normalizeModeKey(adv) == "acceptedits" {
				return adv, false
			}
		}
	}
	if isHostPermissionPolicyMode(reqTrim) {
		return "", true
	}
	return reqTrim, false
}

func (s *managedACPSession) handlePermissionRequest(ctx context.Context, p acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	// The time part keeps ids unique across acp-host restarts (the counter starts over; a reused id would collide
	// with an earlier round's approval event in the conversation store).
	approvalID := fmt.Sprintf("ap-%s-%s-%d", sanitizePathToken(s.conversationID), strconv.FormatInt(time.Now().UnixMilli(), 36), s.host.approvalSeq.Add(1))
	releaseLease := s.host.env.AcquireLease("acp.approval:" + approvalID)
	defer releaseLease()
	evID := "ev-" + approvalID

	grantKind := "any"
	grantTarget := "*"
	classification := "risky"
	var factors []string
	switch p.ToolCall.Kind {
	case "edit", "delete", "move":
		grantKind = "write"
		if len(p.ToolCall.Locations) > 0 {
			grantTarget = p.ToolCall.Locations[0].Path
		}
		classification = "normal"
	case "execute":
		grantKind = "exec"
		grantTarget = p.ToolCall.Title
		classification = "risky"
		factors = append(factors, "process_management")
	}

	s.mu.Lock()
	activeMode := ""
	if s.activeTurn != nil {
		activeMode = s.activeTurn.modeID
	}
	s.mu.Unlock()

	// Leaving a mode (Claude Code's ExitPlanMode: "here is my plan, may I start?") is always the user's call: in
	// every permission mode, whatever was granted before, and without the approval countdown.
	userOnly := p.ToolCall.Kind == "switch_mode"

	// L75: the host's auto mode answers through builtin.auto-approval (permission_auto.go); writes are approved there at
	// once, like below.
	if !userOnly && s.usesHostAutoMode(activeMode) {
		return s.answerInHostAutoMode(ctx, p, approvalID, evID)
	}

	if !userOnly && (isBypassPermissionMode(activeMode) || (isAutoEditPermissionMode(activeMode) && grantKind == "write")) {
		optID := pickOptionID(p.Options, true, true)
		if optID == "" {
			optID = pickOptionID(p.Options, true, false)
		}
		if optID != "" {
			return acp.RequestPermissionResult{
				Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID},
			}, nil
		}
	}

	// The user's approval settings (whitelist + countdown) live in the harness policy and apply to every agent.
	settings := s.host.approvalSettings(ctx)
	payload := approvalPayload("", p.ToolCall)
	if cmd, _ := payload["approval"].(map[string]any)["command"].(string); grantKind == "exec" && cmd != "" &&
		isAutoEditPermissionMode(activeMode) && harness.MatchCommandAllowlist(cmd, settings.GetCommandAllowlist()) {
		if optID := pickOptionID(p.Options, true, false); optID != "" {
			s.noteBrokerTrail(p.ToolCall.ToolCallID, &approvalTrail{Source: trailAllowlist, Outcome: trailExecuted})
			return acp.RequestPermissionResult{
				Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID},
			}, nil
		}
	}

	if !userOnly && s.host.grants.ConsumeIfGranted(s.conversationID, grantKind, grantTarget) {
		if optID := pickOptionID(p.Options, true, false); optID != "" {
			s.noteBrokerTrail(p.ToolCall.ToolCallID, &approvalTrail{Source: trailGranted, Outcome: trailExecuted})
			return acp.RequestPermissionResult{
				Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID},
			}, nil
		}
	}

	caption := s.approvalCaption(p.ToolCall)
	s.mu.Lock()
	roundID := ""
	runID := ""
	if s.activeTurn != nil {
		roundID = s.activeTurn.roundID
		runID = s.activeTurn.runID
	}
	pa := &pendingApproval{
		approvalID:     approvalID,
		conversationID: s.conversationID,
		eventID:        evID,
		roundID:        roundID,
		toolKind:       p.ToolCall.Kind,
		grantKind:      grantKind,
		grantTarget:    grantTarget,
		call:           p.ToolCall,
		options:        p.Options,
		decisionCh:     make(chan acp.ApprovalDecisionOutcome, 1),
		payload:        approvalPayload(approvalID, p.ToolCall),
	}
	pa.title = adapterkit.FirstNonEmpty(caption, p.ToolCall.ToolCallID, "请求执行受控操作")
	pa.agentTitle = adapterkit.FirstNonEmpty(p.ToolCall.Title, p.ToolCall.ToolCallID)
	pa.createdAtUnixMs = time.Now().UnixMilli()
	autoAction, autoSeconds := approvalCountdown(settings)
	var deadline <-chan time.Time
	if autoAction != "" && !userOnly {
		timer := time.NewTimer(time.Duration(autoSeconds) * time.Second)
		defer timer.Stop()
		deadline = timer.C
		if info, ok := pa.payload["approval"].(map[string]any); ok {
			info["deadlineUnixMs"] = time.Now().Add(time.Duration(autoSeconds) * time.Second).UnixMilli()
			info["timeoutAction"] = autoAction
		}
	}
	payloadBytes, _ := json.Marshal(pa.payload)
	s.approvals[approvalID] = pa
	s.mu.Unlock()

	s.host.registerApprovalRoute(approvalID, s)
	s.host.markPendingChanged()

	metaBytes, _ := json.Marshal(map[string]any{
		"approvalId":     approvalID,
		"classification": classification,
		"toolName":       adapterkit.FirstNonEmpty(p.ToolCall.Kind, "acp_tool"),
		"riskFactors":    factors,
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

	select {
	case <-deadline:
		decision := harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT
		if autoAction == "approve" {
			decision = harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE
		}
		timedOut := s.decideApproval(approvalID, decision, "")
		dec := <-pa.decisionCh
		s.noteCardTrail(pa, dec, timedOut)
		optID := pickOptionID(p.Options, dec.Approved, false)
		if optID == "" {
			return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}, nil
		}
		return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID}}, nil

	case dec := <-pa.decisionCh:
		s.noteCardTrail(pa, dec, false)
		if dec.Cancelled {
			return acp.RequestPermissionResult{
				Outcome: acp.PermissionOutcome{Outcome: "cancelled"},
			}, nil
		}
		optID := pickOptionID(p.Options, dec.Approved, dec.AllowAlways)
		if optID == "" {
			return acp.RequestPermissionResult{
				Outcome: acp.PermissionOutcome{Outcome: "cancelled"},
			}, nil
		}
		return acp.RequestPermissionResult{
			Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optID},
		}, nil

	case <-ctx.Done():
		s.noteCardTrail(pa, acp.ApprovalDecisionOutcome{Cancelled: true}, false)
		failedStatus := "failed"
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: s.conversationID,
			EventId:        evID,
			Status:         &failedStatus,
			FinalFlush:     true,
		})
		return acp.RequestPermissionResult{
			Outcome: acp.PermissionOutcome{Outcome: "cancelled"},
		}, nil

	case <-s.peer.Done():
		return acp.RequestPermissionResult{
			Outcome: acp.PermissionOutcome{Outcome: "cancelled"},
		}, nil
	}
}

func (s *managedACPSession) decideApproval(approvalID string, kind harnessv1.ApprovalDecisionKind, note string) bool {
	var patchedPayloadJSON *string
	s.mu.Lock()
	pa, ok := s.approvals[approvalID]
	if ok {
		delete(s.approvals, approvalID)
		pa.decisionNote = note
		if note != "" {
			if info, infoOK := pa.payload["approval"].(map[string]any); infoOK {
				info["decisionNote"] = note
			}
			if b, err := json.Marshal(pa.payload); err == nil {
				pj := string(b)
				patchedPayloadJSON = &pj
			}
		}
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	s.host.markPendingChanged()

	approved := kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE ||
		kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS
	allowAlways := kind == harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS

	auditDec := security.DecisionDeny
	evStatus := "failed"
	if approved {
		evStatus = "done"
		if allowAlways {
			auditDec = security.DecisionAskAlways
		} else {
			auditDec = security.DecisionAllow
		}
		s.rememberApproval(pa, allowAlways)
	}

	if s.host.audit != nil {
		_, _ = s.host.audit.Append(security.AuditRecord{
			PluginID:  "builtin.acp",
			SessionID: s.conversationID,
			NodeID:    s.nodeID,
			Action:    pa.grantKind + ":" + pa.grantTarget,
			Risk:      security.RiskSystemExec,
			Decision:  auditDec,
		})
	}

	patch := &conversationsv1.PatchConversationEventRequest{
		ConversationId: s.conversationID,
		EventId:        pa.eventID,
		Status:         &evStatus,
		PayloadJson:    patchedPayloadJSON,
		FinalFlush:     true,
	}
	s.host.patchConvEvent(patch)

	select {
	case pa.decisionCh <- acp.ApprovalDecisionOutcome{Approved: approved, AllowAlways: allowAlways}:
	default:
	}
	return true
}

// pickOptionID matches explicit ACP `allow_*` or `reject_*` permission options ONLY
// (no blind `options[0]` fallback!).
func pickOptionID(options []acp.PermissionOption, approve bool, allowAlways bool) string {
	if approve {
		if allowAlways {
			for _, o := range options {
				if o.Kind == "allow_always" {
					return o.OptionID
				}
			}
		}
		for _, o := range options {
			if o.Kind == "allow_once" || o.Kind == "allow_always" {
				return o.OptionID
			}
		}
		return ""
	}
	for _, o := range options {
		if o.Kind == "reject_once" || o.Kind == "reject_always" {
			return o.OptionID
		}
	}
	return ""
}
