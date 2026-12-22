package service

import (
	"context"
	"log"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
)

// approvalSettings reads the user's approval settings from the harness policy (the same settings page governs
// harness-gated tools and external agents' permission requests). When the harness cannot be reached the
// request simply waits for the user: no whitelist, no countdown.
func (h *Handler) approvalSettings(ctx context.Context) *harnessv1.ApprovalSettings {
	if h.harnessClient == nil {
		return &harnessv1.ApprovalSettings{}
	}
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := h.harnessClient.GetHarnessPolicy(pCtx, connect.NewRequest(&harnessv1.GetHarnessPolicyRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"},
	}))
	if err != nil {
		log.Printf("[acp-host] approval settings unavailable, asking the user without whitelist/countdown: %v", err)
		return &harnessv1.ApprovalSettings{}
	}
	if s := res.Msg.GetPolicy().GetApproval(); s != nil {
		return s
	}
	return &harnessv1.ApprovalSettings{}
}

// approvalCountdown returns "approve" / "reject" and the delay when an unanswered request decides itself.
func approvalCountdown(s *harnessv1.ApprovalSettings) (string, uint32) {
	if s.GetTimeoutSeconds() == 0 {
		return "", 0
	}
	switch s.GetTimeoutAction() {
	case harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_APPROVE:
		return "approve", s.GetTimeoutSeconds()
	case harnessv1.ApprovalTimeoutAction_APPROVAL_TIMEOUT_ACTION_REJECT:
		return "reject", s.GetTimeoutSeconds()
	}
	return "", 0
}
