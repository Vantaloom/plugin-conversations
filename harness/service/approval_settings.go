package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
)

// PersistedApprovalSettings is the user's approval configuration (the 「需要你的输入」 plugin settings page).
type PersistedApprovalSettings struct {
	// TimeoutSeconds > 0 with a non-"wait" action starts a countdown on every approval.
	TimeoutSeconds uint32 `json:"timeoutSeconds"`
	// TimeoutAction: "wait" | "approve" | "reject".
	TimeoutAction string `json:"timeoutAction"`
	// CommandAllowlist: commands that pass without asking in approval mode (see harness.MatchCommandAllowlist).
	CommandAllowlist []string `json:"commandAllowlist"`
}

const maxApprovalTimeoutSeconds = 3600

func defaultApprovalSettings() PersistedApprovalSettings {
	return PersistedApprovalSettings{
		TimeoutAction:    "wait",
		CommandAllowlist: slices.Clone(harness.DefaultCommandAllowlist),
	}
}

// approvalSettings returns the stored settings, or the seeded defaults until the user saves their own.
func (p PersistedPolicy) approvalSettings() PersistedApprovalSettings {
	if p.Approval == nil {
		return defaultApprovalSettings()
	}
	return *p.Approval
}

// countdown returns the configured auto-decision ("approve" | "reject") and its delay, or "" when approvals wait.
func (s PersistedApprovalSettings) countdown() (action string, seconds uint32) {
	if s.TimeoutSeconds == 0 || (s.TimeoutAction != "approve" && s.TimeoutAction != "reject") {
		return "", 0
	}
	return s.TimeoutAction, s.TimeoutSeconds
}

func approvalSettingsToProto(s PersistedApprovalSettings) *harnessv1.ApprovalSettings {
	action := harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_WAIT
	switch s.TimeoutAction {
	case "approve":
		action = harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_APPROVE
	case "reject":
		action = harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_REJECT
	}
	return &harnessv1.ApprovalSettings{
		TimeoutSeconds:   s.TimeoutSeconds,
		TimeoutAction:    action,
		CommandAllowlist: slices.Clone(s.CommandAllowlist),
	}
}

func approvalSettingsFromProto(in *harnessv1.ApprovalSettings) (PersistedApprovalSettings, error) {
	if in.GetTimeoutSeconds() > maxApprovalTimeoutSeconds {
		return PersistedApprovalSettings{}, fmt.Errorf("approval timeout must be at most %d seconds", maxApprovalTimeoutSeconds)
	}
	out := PersistedApprovalSettings{TimeoutSeconds: in.GetTimeoutSeconds(), CommandAllowlist: []string{}}
	switch in.GetTimeoutAction() {
	case harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_UNSPECIFIED, harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_WAIT:
		out.TimeoutAction = "wait"
	case harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_APPROVE:
		out.TimeoutAction = "approve"
	case harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_REJECT:
		out.TimeoutAction = "reject"
	default:
		return PersistedApprovalSettings{}, fmt.Errorf("invalid approval timeout action %v", in.GetTimeoutAction())
	}
	seen := map[string]bool{}
	for _, raw := range in.GetCommandAllowlist() {
		entry := strings.Join(strings.Fields(raw), " ")
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		out.CommandAllowlist = append(out.CommandAllowlist, entry)
	}
	return out, nil
}

// allowlistedCommand reports whether a command tool call is covered by the approval whitelist.
func (p PersistedPolicy) allowlistedCommand(args json.RawMessage) bool {
	cmd, _ := commandAndPurposeFromArgs(args)
	return cmd != "" && harness.MatchCommandAllowlist(cmd, p.approvalSettings().CommandAllowlist)
}
