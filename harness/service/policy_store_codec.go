package service

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/security"
)

const (
	DefaultStaticSystemContract = "You are operating inside the Vantaloom Governed Harness. " +
		"Prefer the canonical `vantaloom_*` capability tools (`vantaloom_read_file`, `vantaloom_edit_file`, `vantaloom_write_file`, `vantaloom_glob`, `vantaloom_grep`, `vantaloom_exec`, `vantaloom_process_output`) and any contributed Vantaloom plugin tools. " +
		"Always read an existing file before editing it, and never use shell `cat`/`grep`/`sed` when dedicated file/search/edit tools apply."
)

type PersistedPolicyRule struct {
	ID            string `json:"id"`
	ToolPattern   string `json:"toolPattern"`
	ArgumentRegex string `json:"argumentRegex"`
	Action        string `json:"action"` // "allow" | "ask" | "deny"
}

type PersistedPolicy struct {
	StaticSystemContract     string                `json:"staticSystemContract"`
	DefaultWriteAction       string                `json:"defaultWriteAction"`
	DefaultExecAction        string                `json:"defaultExecAction"`
	DefaultNetworkAction     string                `json:"defaultNetworkAction"`
	DefaultDestructiveAction string                `json:"defaultDestructiveAction"`
	MaxOutputBytes           uint32                `json:"maxOutputBytes"`
	LoopBreakThreshold       uint32                `json:"loopBreakThreshold"`
	ExtraIgnoreGlobs         []string              `json:"extraIgnoreGlobs"`
	Rules                    []PersistedPolicyRule `json:"rules"`
	// Approval is nil until the user saves approval settings; until then the seeded defaults apply.
	Approval *PersistedApprovalSettings `json:"approval,omitempty"`
}

func defaultPersistedPolicy() PersistedPolicy {
	return PersistedPolicy{
		StaticSystemContract:     DefaultStaticSystemContract,
		DefaultWriteAction:       "allow",
		DefaultExecAction:        "allow",
		DefaultNetworkAction:     "allow",
		DefaultDestructiveAction: "ask",
		MaxOutputBytes:           32 * 1024,
		LoopBreakThreshold:       2,
		ExtraIgnoreGlobs:         []string{},
		Rules:                    []PersistedPolicyRule{},
	}
}

func isValidPolicyActionString(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow", "ask", "deny":
		return true
	default:
		return false
	}
}

func validateProtoDefaultAction(field string, a harnessv1.PolicyAction) error {
	switch a {
	case harnessv1.PolicyAction_POLICY_ACTION_UNSPECIFIED,
		harnessv1.PolicyAction_POLICY_ACTION_ALLOW,
		harnessv1.PolicyAction_POLICY_ACTION_ASK,
		harnessv1.PolicyAction_POLICY_ACTION_DENY:
		return nil
	default:
		return fmt.Errorf("invalid %s enum value: %v", field, a)
	}
}

func validateProtoHarnessPolicy(p *harnessv1.HarnessPolicy) error {
	if err := validateProtoDefaultAction("default_write_action", p.GetDefaultWriteAction()); err != nil {
		return err
	}
	if err := validateProtoDefaultAction("default_exec_action", p.GetDefaultExecAction()); err != nil {
		return err
	}
	if err := validateProtoDefaultAction("default_network_action", p.GetDefaultNetworkAction()); err != nil {
		return err
	}
	if err := validateProtoDefaultAction("default_destructive_action", p.GetDefaultDestructiveAction()); err != nil {
		return err
	}
	for i, r := range p.GetRules() {
		if r == nil {
			return fmt.Errorf("policy rule[%d] is nil", i)
		}
		switch r.GetAction() {
		case harnessv1.PolicyAction_POLICY_ACTION_ALLOW,
			harnessv1.PolicyAction_POLICY_ACTION_ASK,
			harnessv1.PolicyAction_POLICY_ACTION_DENY:
		default:
			return fmt.Errorf("policy rule %q (index %d) has invalid or unspecified action %v", r.GetId(), i, r.GetAction())
		}
		if r.GetArgumentRegex() != "" {
			if _, err := regexp.Compile(r.GetArgumentRegex()); err != nil {
				return fmt.Errorf("policy rule %q (index %d) has invalid argument_regex %q: %w", r.GetId(), i, r.GetArgumentRegex(), err)
			}
		}
	}
	return nil
}

func resolveDefaultActionUpdate(incoming harnessv1.PolicyAction, cur string, fallback string) (string, error) {
	if incoming == harnessv1.PolicyAction_POLICY_ACTION_UNSPECIFIED {
		if isValidPolicyActionString(cur) {
			return strings.ToLower(strings.TrimSpace(cur)), nil
		}
		return fallback, nil
	}
	str, err := strictProtoActionToStr(incoming)
	if err != nil {
		return "", err
	}
	return str, nil
}

func strictProtoActionToStr(a harnessv1.PolicyAction) (string, error) {
	switch a {
	case harnessv1.PolicyAction_POLICY_ACTION_ALLOW:
		return "allow", nil
	case harnessv1.PolicyAction_POLICY_ACTION_ASK:
		return "ask", nil
	case harnessv1.PolicyAction_POLICY_ACTION_DENY:
		return "deny", nil
	default:
		return "", fmt.Errorf("invalid policy action: %v", a)
	}
}

func mergeAndValidateProtoPolicy(cur PersistedPolicy, in *harnessv1.HarnessPolicy) (PersistedPolicy, error) {
	if err := validateProtoHarnessPolicy(in); err != nil {
		return cur, err
	}
	writeAct, err := resolveDefaultActionUpdate(in.GetDefaultWriteAction(), cur.DefaultWriteAction, "allow")
	if err != nil {
		return cur, err
	}
	execAct, err := resolveDefaultActionUpdate(in.GetDefaultExecAction(), cur.DefaultExecAction, "allow")
	if err != nil {
		return cur, err
	}
	netAct, err := resolveDefaultActionUpdate(in.GetDefaultNetworkAction(), cur.DefaultNetworkAction, "allow")
	if err != nil {
		return cur, err
	}
	destAct, err := resolveDefaultActionUpdate(in.GetDefaultDestructiveAction(), cur.DefaultDestructiveAction, "ask")
	if err != nil {
		return cur, err
	}

	rules := make([]PersistedPolicyRule, 0, len(in.GetRules()))
	for i, r := range in.GetRules() {
		actStr, aErr := strictProtoActionToStr(r.GetAction())
		if aErr != nil {
			return cur, fmt.Errorf("rule[%d]: %w", i, aErr)
		}
		rules = append(rules, PersistedPolicyRule{
			ID:            strings.TrimSpace(r.GetId()),
			ToolPattern:   strings.TrimSpace(r.GetToolPattern()),
			ArgumentRegex: r.GetArgumentRegex(),
			Action:        actStr,
		})
	}

	contract := in.GetStaticSystemContract()
	if strings.TrimSpace(contract) == "" {
		contract = cur.StaticSystemContract
	}
	maxOut := in.GetMaxOutputBytes()
	if maxOut == 0 {
		maxOut = cur.MaxOutputBytes
	}
	loopBreak := in.GetLoopBreakThreshold()
	if loopBreak == 0 {
		loopBreak = cur.LoopBreakThreshold
	}
	approval := cur.Approval
	if in.GetApproval() != nil {
		next, aErr := approvalSettingsFromProto(in.GetApproval())
		if aErr != nil {
			return cur, aErr
		}
		approval = &next
	}

	return PersistedPolicy{
		StaticSystemContract:     contract,
		DefaultWriteAction:       writeAct,
		DefaultExecAction:        execAct,
		DefaultNetworkAction:     netAct,
		DefaultDestructiveAction: destAct,
		MaxOutputBytes:           maxOut,
		LoopBreakThreshold:       loopBreak,
		ExtraIgnoreGlobs:         slices.Clone(in.GetExtraIgnoreGlobs()),
		Rules:                    rules,
		Approval:                 approval,
	}, nil
}

func protoToSecurityRisk(r harnessv1.CapabilityRiskLevel, readOnly bool) security.RiskLevel {
	switch r {
	case harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY:
		return security.RiskReadOnly
	case harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE:
		return security.RiskWorkspaceWrite
	case harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_EXTERNAL_NETWORK:
		return security.RiskExternalNetwork
	case harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC:
		return security.RiskSystemExec
	case harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_DESTRUCTIVE:
		return security.RiskDestructive
	default:
		if readOnly {
			return security.RiskReadOnly
		}
		return security.RiskWorkspaceWrite
	}
}

func securityToProtoRisk(r security.RiskLevel) harnessv1.CapabilityRiskLevel {
	switch r {
	case security.RiskReadOnly:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	case security.RiskWorkspaceWrite:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	case security.RiskExternalNetwork:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_EXTERNAL_NETWORK
	case security.RiskSystemExec:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	case security.RiskDestructive:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_DESTRUCTIVE
	default:
		return harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE
	}
}

func strToProtoAction(s string) harnessv1.PolicyAction {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow":
		return harnessv1.PolicyAction_POLICY_ACTION_ALLOW
	case "ask":
		return harnessv1.PolicyAction_POLICY_ACTION_ASK
	default:
		// FAIL-CLOSED: Unknown stored string maps to DENY, never ALLOW!
		return harnessv1.PolicyAction_POLICY_ACTION_DENY
	}
}

func persistedToProtoPolicy(p PersistedPolicy) *harnessv1.HarnessPolicy {
	rules := make([]*harnessv1.HarnessPolicyRule, 0, len(p.Rules))
	for _, r := range p.Rules {
		rules = append(rules, &harnessv1.HarnessPolicyRule{
			Id:            r.ID,
			ToolPattern:   r.ToolPattern,
			ArgumentRegex: r.ArgumentRegex,
			Action:        strToProtoAction(r.Action),
		})
	}
	return &harnessv1.HarnessPolicy{
		StaticSystemContract:     p.StaticSystemContract,
		DefaultWriteAction:       strToProtoAction(p.DefaultWriteAction),
		DefaultExecAction:        strToProtoAction(p.DefaultExecAction),
		DefaultNetworkAction:     strToProtoAction(p.DefaultNetworkAction),
		DefaultDestructiveAction: strToProtoAction(p.DefaultDestructiveAction),
		MaxOutputBytes:           p.MaxOutputBytes,
		LoopBreakThreshold:       p.LoopBreakThreshold,
		ExtraIgnoreGlobs:         slices.Clone(p.ExtraIgnoreGlobs),
		Rules:                    rules,
		Approval:                 approvalSettingsToProto(p.approvalSettings()),
	}
}
