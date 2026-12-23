package service

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	convv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/security"
)

// Approval ids carry the issuing time (base36 ms) so they stay unique across harness restarts: a restarted
// plugin's counter starts over, and a reused id would collide with the previous round's approval event.
var validHarnessApprovalIDRe = regexp.MustCompile(`^appr-[0-9a-z]+-[0-9]+$`)

type pendingApproval struct {
	id             string
	eventID        string
	conversationID string
	scopeKind      string
	scopeTarget    string
	ch             chan approvalDecision
	// What the conversation event shows (listed by pending_approvals.go); shown = the event was appended.
	shown           bool
	title           string
	detail          string
	payloadJSON     string
	createdAtUnixMs int64
}

// approvalDecision is what DecideApproval hands to the waiting gate: the user's choice plus their note.
type approvalDecision struct {
	kind harnessv1.ApprovalDecisionKind
	note string
}

func isUnrestrictedPermissionMode(modeID string) bool {
	switch strings.ToLower(strings.TrimSpace(modeID)) {
	case "unrestricted", "turbo", "yolo", "danger", "bypass", "full-auto", "bypasspermissions", "bypass-permissions":
		return true
	default:
		return false
	}
}

// isApprovalPermissionMode: auto and danger mode have to be named; everything else — no mode, an unknown one — is
// approval mode, so a caller that does not say which mode the user picked never runs commands unasked.
func isApprovalPermissionMode(modeID string) bool {
	return !isAutoPermissionMode(modeID) && !isUnrestrictedPermissionMode(modeID)
}

// isNamedPermissionMode: the caller named one of the three modes.
func isNamedPermissionMode(modeID string) bool {
	switch strings.ToLower(strings.TrimSpace(modeID)) {
	case "acceptedits", "accept-edits", "accept_edits", "approval":
		return true
	default:
		return !isApprovalPermissionMode(modeID)
	}
}

func (h *Handler) scopeKindForReq(r security.RiskLevel, req harness.InvokeRequest) string {
	return scopeKindForInvoke(r, req.TargetNodeID, h.selfNodeID())
}

func scopeKindForInvoke(r security.RiskLevel, targetNodeID, selfNodeID string) string {
	base := scopeKindForRisk(r)
	cleanTarget := strings.TrimSpace(targetNodeID)
	if cleanTarget != "" && !node.IsLocal(cleanTarget, selfNodeID) {
		return base + "@" + node.NormalizeID(cleanTarget)
	}
	return base
}

func canonicalPolicyToolNames(toolName string) []string {
	switch strings.TrimSpace(toolName) {
	case "vantaloom_remote_write":
		return []string{"vantaloom_remote_write", "vantaloom_write_file"}
	case "vantaloom_remote_edit":
		return []string{"vantaloom_remote_edit", "vantaloom_edit_file"}
	case "vantaloom_remote_read":
		return []string{"vantaloom_remote_read", "vantaloom_read_file"}
	case "vantaloom_remote_search":
		return []string{"vantaloom_remote_search", "vantaloom_glob", "vantaloom_grep"}
	case "vantaloom_remote_exec":
		return []string{"vantaloom_remote_exec", "vantaloom_exec"}
	case "vantaloom_remote_process_output":
		return []string{"vantaloom_remote_process_output", "vantaloom_process_output"}
	case "vantaloom_remote_process_input":
		return []string{"vantaloom_remote_process_input", "vantaloom_process_input"}
	case "vantaloom_remote_process_kill":
		return []string{"vantaloom_remote_process_kill", "vantaloom_process_kill"}
	case "vantaloom_transfer_file":
		return []string{"vantaloom_transfer_file", "vantaloom_write_file"}
	case "vantaloom_deliver_artifact":
		return []string{"vantaloom_deliver_artifact", "vantaloom_read_file"}
	default:
		return []string{toolName}
	}
}

func matchesToolPatternWithAliases(pattern, toolName string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	for _, candidate := range canonicalPolicyToolNames(toolName) {
		if matchWildcard(pattern, candidate) {
			return true
		}
	}
	return false
}

func (h *Handler) evaluateToolPolicy(_ context.Context, def harness.ToolDefinition, req harness.InvokeRequest) (security.Decision, string) {
	v := h.toolPolicy(def, req)
	return v.decision, v.reason
}

// policyVerdict: source and note say what settled it (approval_trail.go); no source = nothing worth telling, or the
// question goes on to the gate.
type policyVerdict struct {
	decision security.Decision
	reason   string
	source   string
	note     string
	byRule   bool // one of the user's policy rules decided
}

func (h *Handler) toolPolicy(def harness.ToolDefinition, req harness.InvokeRequest) policyVerdict {
	pol, _ := h.policyStore.Get()
	argStr := string(req.Arguments)
	selfID := h.selfNodeID()
	targetTool := def.Name
	if strings.TrimSpace(targetTool) == "" {
		targetTool = req.ToolName
	}
	// byAction applies a policy action; an 「始终允许」 given earlier answers "ask".
	byAction := func(action, reason, source, note string) policyVerdict {
		switch strings.ToLower(strings.TrimSpace(action)) {
		case "allow":
			return policyVerdict{decision: security.DecisionAllow, reason: reason, source: source, note: note}
		case "ask":
			if h.grants != nil && grantedAlready(h.grants, req, def, selfID) {
				return policyVerdict{decision: security.DecisionAllow, reason: reason, source: trailGranted}
			}
			return policyVerdict{decision: security.DecisionAskOnce, reason: reason}
		default:
			// "deny", and FAIL-CLOSED on unknown or empty policy action strings!
			return policyVerdict{decision: security.DecisionDeny, reason: reason, source: source, note: note}
		}
	}

	for _, rule := range pol.Rules {
		if !matchesToolPatternWithAliases(rule.ToolPattern, targetTool) {
			continue
		}
		if rule.ArgumentRegex != "" {
			re, err := regexp.Compile(rule.ArgumentRegex)
			if err != nil {
				// FAIL-CLOSED: Invalid regex in a matching rule denies execution rather than skipping!
				reason := fmt.Sprintf("invalid regex in policy rule %q: %v", rule.ID, err)
				return policyVerdict{decision: security.DecisionDeny, reason: reason, source: trailRule, note: reason, byRule: true}
			}
			if !re.MatchString(argStr) {
				continue
			}
		}
		v := byAction(rule.Action, "matched rule "+rule.ID, trailRule, rule.ID)
		v.byRule = true
		return v
	}

	if def.ReadOnly || def.RiskLevel == security.RiskReadOnly {
		return policyVerdict{decision: security.DecisionAllow}
	}
	unknownRisk := policyVerdict{decision: security.DecisionDeny, reason: "unknown tool risk level", source: trailPolicy, note: "unknown tool risk level"}
	defaultAction, known := pol.defaultAction(def.RiskLevel)
	// Nobody named the mode: a policy default that asks or forbids stands; one that allows does not let a command
	// through unasked — that call is in approval mode (below).
	if known && defaultAction != "allow" && !isNamedPermissionMode(req.ModeID) {
		return byAction(defaultAction, "", trailPolicy, "")
	}
	// L75: approval and auto mode go to builtin.auto-approval (gate_delegate.go).
	if h.delegatesGate(req) {
		if def.RiskLevel == security.RiskWorkspaceWrite {
			// A file edit is "normal" on the ladder: it runs in both modes without asking (no round trip).
			return policyVerdict{decision: security.DecisionAllow}
		}
		if pol.allowlistedCommand(req.Arguments) && node.IsLocal(req.TargetNodeID, selfID) {
			return policyVerdict{decision: security.DecisionAllow, reason: "approval whitelist", source: trailAllowlist}
		}
		if h.grants != nil && grantedAlready(h.grants, req, def, selfID) {
			return policyVerdict{decision: security.DecisionAllow, reason: "granted", source: trailGranted}
		}
		return policyVerdict{decision: security.DecisionAskOnce, reason: gateDelegateMarker}
	}

	// Honor explicit per-turn permission mode from Vantaloom Workbench / ACP Host:
	//  - "unrestricted" (危险模式 / YOLO / bypassPermissions / Turbo): allow workspace writes & command execution
	//  - "acceptEdits"  (审批模式): allow workspace file edits (`RiskWorkspaceWrite`), ask approval for `RiskSystemExec` / `RiskDestructive` / `RiskExternalNetwork`
	if isUnrestrictedPermissionMode(req.ModeID) {
		switch def.RiskLevel {
		case security.RiskWorkspaceWrite, security.RiskSystemExec, security.RiskExternalNetwork, security.RiskDestructive:
			return policyVerdict{decision: security.DecisionAllow, source: trailUnrestricted}
		default:
			return unknownRisk
		}
	}
	if isApprovalPermissionMode(req.ModeID) {
		switch def.RiskLevel {
		case security.RiskWorkspaceWrite:
			return policyVerdict{decision: security.DecisionAllow}
		case security.RiskSystemExec:
			// Commands on the user's local approval whitelist run without asking locally; remote machines require explicit or remote-scoped grant.
			if pol.allowlistedCommand(req.Arguments) && node.IsLocal(req.TargetNodeID, selfID) {
				return policyVerdict{decision: security.DecisionAllow, reason: "approval whitelist", source: trailAllowlist}
			}
			return byAction("ask", "", "", "")
		case security.RiskDestructive, security.RiskExternalNetwork:
			return byAction("ask", "", "", "")
		default:
			return unknownRisk
		}
	}

	if !known {
		return unknownRisk // FAIL-CLOSED on unknown risk level
	}
	source := trailPolicy
	if isAutoPermissionMode(req.ModeID) && req.AgentNativeAuto {
		source = trailAgentAuto
	}
	return byAction(defaultAction, "", source, "")
}

// defaultAction is what the policy does with a call of this risk no rule matched; false for a risk level it does not know.
func (p PersistedPolicy) defaultAction(risk security.RiskLevel) (string, bool) {
	switch risk {
	case security.RiskDestructive:
		return p.DefaultDestructiveAction, true
	case security.RiskSystemExec:
		return p.DefaultExecAction, true
	case security.RiskExternalNetwork:
		return p.DefaultNetworkAction, true
	case security.RiskWorkspaceWrite:
		return p.DefaultWriteAction, true
	default:
		return "", false
	}
}

// grantedAlready consumes a grant the user gave earlier (「总是同意」 on a card, or an ACP pre-grant) for this tool,
// any tool, this path or this command — strictly isolated per target machine (`scopeKind@targetNode`).
func grantedAlready(grants *harness.GrantLedger, req harness.InvokeRequest, def harness.ToolDefinition, selfNodeID string) bool {
	kind := scopeKindForInvoke(def.RiskLevel, req.TargetNodeID, selfNodeID)
	if grants.ConsumeIfGranted(req.ConversationID, kind, def.Name) ||
		grants.ConsumeIfGranted(req.ConversationID, kind, "*") {
		return true
	}
	var argPath struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	isRemote := strings.TrimSpace(req.TargetNodeID) != "" && !node.IsLocal(req.TargetNodeID, selfNodeID)
	if len(req.Arguments) > 0 && json.Unmarshal(req.Arguments, &argPath) == nil {
		if argPath.Path != "" {
			cand := strings.TrimSpace(argPath.Path)
			if isRemote {
				// Never run host-OS filepath.Clean / filepath.Join on remote machine paths!
				if grants.ConsumeIfGranted(req.ConversationID, kind, cand) {
					return true
				}
			} else {
				if !filepath.IsAbs(cand) && req.WorkspaceRoot != "" {
					cand = filepath.Join(req.WorkspaceRoot, cand)
				}
				if grants.ConsumeIfGranted(req.ConversationID, kind, filepath.Clean(cand)) {
					return true
				}
			}
		}
		if argPath.Command != "" && grants.ConsumeIfGranted(req.ConversationID, kind, argPath.Command) {
			return true
		}
	}
	return false
}

func scopeKindForRisk(r security.RiskLevel) string {
	switch r {
	case security.RiskSystemExec, security.RiskDestructive:
		return "exec"
	default:
		return "write"
	}
}

func classificationForRisk(r security.RiskLevel) (string, []string) {
	switch r {
	case security.RiskDestructive:
		return "risky", []string{"destructive", "process_management"}
	case security.RiskSystemExec:
		return "risky", []string{"process_management"}
	case security.RiskExternalNetwork:
		return "risky", []string{"external_network"}
	default:
		return "normal", nil
	}
}

func matchWildcard(pattern, value string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(value, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == value
}

func (h *Handler) resolveActiveRoundID(ctx context.Context, conversationID string) string {
	if h.convClient == nil || strings.TrimSpace(conversationID) == "" {
		return ""
	}
	rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	res, err := h.convClient.ListRounds(rCtx, connect.NewRequest(&convv1.ListRoundsRequest{
		Target:         &commonv1.NodeTarget{NodeId: h.selfNodeID()},
		ConversationId: conversationID,
		Page:           &commonv1.PageRequest{Limit: 200},
	}))
	if err != nil || len(res.Msg.GetRounds()) == 0 {
		return ""
	}
	var latest *convv1.RoundSummary
	for _, r := range res.Msg.GetRounds() {
		if r == nil || strings.TrimSpace(r.GetRoundId()) == "" {
			continue
		}
		if latest == nil || r.GetRoundIndex() >= latest.GetRoundIndex() {
			latest = r
		}
	}
	if latest == nil {
		return ""
	}
	return latest.GetRoundId()
}

func (h *Handler) setConversationPendingApproval(conversationID string, pending bool) {
	if h.convClient == nil || strings.TrimSpace(conversationID) == "" {
		return
	}
	uCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pendingSource := "harness"
	_, _ = h.convClient.UpdateConversation(uCtx, connect.NewRequest(&convv1.UpdateConversationRequest{
		Meta:            &commonv1.CommandMeta{TargetNodeId: h.selfNodeID()},
		ConversationId:  conversationID,
		PendingApproval: &pending,
		// R9: only harness's approvals; acp-host keeps its own share of the flag.
		PendingApprovalSource: &pendingSource,
	}))
}

func (h *Handler) hasPendingApprovalsForConversationLocked(conversationID string) bool {
	if conversationID == "" {
		return false
	}
	for _, ap := range h.approvals {
		if ap.conversationID == conversationID {
			return true
		}
	}
	return false
}
