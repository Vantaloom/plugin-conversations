package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/security"
	"vantaloom.dev/sdk/go/transport"
)

func isTrustedGrantCallerPlugin(pluginID string) bool {
	switch strings.TrimSpace(pluginID) {
	case "core.harness", "builtin.acp", "builtin.artifacts":
		return true
	default:
		return false
	}
}

// isTrustedPreAuthRequest verifies that `PreAuthorized: true` on `CallCapabilityToolRequest` came from an authenticated
// Stage 2 cross-machine `core.harness` hop (`X-Vantaloom-Harness-Stage2: 1`, stripped by Kernel from all external callers)
// or a trusted local host plugin (`core.harness` / `builtin.acp`).
func isTrustedPreAuthRequest(ctx context.Context, hdr http.Header) bool {
	originNode := strings.TrimSpace(hdr.Get(node.HeaderOriginNode))
	if originNode == "" {
		originNode = strings.TrimSpace(node.OriginNodeFrom(ctx))
	}
	originPlugin := strings.TrimSpace(hdr.Get(node.HeaderOriginPlugin))
	if originPlugin == "" {
		originPlugin = strings.TrimSpace(node.OriginPluginFrom(ctx))
	}
	stage2 := strings.TrimSpace(hdr.Get(node.HeaderHarnessStage2)) == "1"
	if originNode != "" {
		return stage2 && originPlugin == "core.harness"
	}
	if caller := strings.TrimSpace(hdr.Get(transport.CallerPluginHeader)); caller != "" {
		return caller == "core.harness" || caller == "builtin.acp"
	}
	return stage2
}

// isTrustedStage2GrantRequest verifies whether `CheckActionGrant` is a target-node Stage-2 policy check issued by
// `core.harness`, `builtin.acp`, or `builtin.artifacts` after Stage-1 approval already succeeded on the home node.
func isTrustedStage2GrantRequest(ctx context.Context, hdr http.Header) bool {
	if hdr == nil || strings.TrimSpace(hdr.Get(node.HeaderHarnessStage2)) != "1" {
		return false
	}
	originNode := strings.TrimSpace(hdr.Get(node.HeaderOriginNode))
	if originNode == "" {
		originNode = strings.TrimSpace(node.OriginNodeFrom(ctx))
	}
	originPlugin := strings.TrimSpace(hdr.Get(node.HeaderOriginPlugin))
	if originPlugin == "" {
		originPlugin = strings.TrimSpace(node.OriginPluginFrom(ctx))
	}
	if originNode != "" {
		return isTrustedGrantCallerPlugin(originPlugin)
	}
	if caller := strings.TrimSpace(hdr.Get(transport.CallerPluginHeader)); caller != "" {
		return isTrustedGrantCallerPlugin(caller)
	}
	return true
}

func actionGrantArgsJSON(detail string) json.RawMessage {
	if trimmed := strings.TrimSpace(detail); len(trimmed) > 0 && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, err := json.Marshal(map[string]string{"detail": detail})
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func (h *Handler) evaluateStage2GrantPolicy(
	ctx context.Context,
	def harness.ToolDefinition,
	invReq harness.InvokeRequest,
) (security.Decision, string) {
	dec, reason := h.evaluateCallPolicy(ctx, def, invReq)
	if dec == security.DecisionDeny {
		return dec, reason
	}
	// Ensure target-node DENY rules on `vantaloom_write_file` also block `vantaloom_transfer_file`,
	// and target-node DENY rules on `vantaloom_read_file` also block `vantaloom_deliver_artifact`.
	switch def.Name {
	case transferToolName:
		writeDef := def
		writeDef.Name = "vantaloom_write_file"
		writeReq := invReq
		writeReq.ToolName = "vantaloom_write_file"
		if wDec, wReason := h.evaluateToolPolicy(ctx, writeDef, writeReq); wDec == security.DecisionDeny {
			return wDec, wReason
		}
	case "vantaloom_deliver_artifact":
		readDef := def
		readDef.Name = "vantaloom_read_file"
		readReq := invReq
		readReq.ToolName = "vantaloom_read_file"
		if rDec, rReason := h.evaluateToolPolicy(ctx, readDef, readReq); rDec == security.DecisionDeny {
			return rDec, rReason
		}
	}
	return dec, reason
}

// CheckActionGrant answers with the approval trail in a response header, like CallCapabilityTool.
func (h *Handler) CheckActionGrant(
	ctx context.Context,
	req *connect.Request[harnessv1.CheckActionGrantRequest],
) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	ctx, trail := withTrailSlot(ctx)
	res, err := h.checkActionGrant(ctx, req)
	if req.Msg.GetUserDecides() || req.Msg.GetScopeKey() == folderAccessKey {
		h.running.settle(req.Msg.GetConversationId(), strings.TrimSpace(req.Msg.GetMeta().GetCommandId()), trail)
	}
	if err != nil {
		var cErr *connect.Error
		if errors.As(err, &cErr) {
			trail.writeTo(cErr.Meta())
		}
		return nil, err
	}
	trail.writeTo(res.Header())
	return res, nil
}

func (h *Handler) checkActionGrant(
	ctx context.Context,
	req *connect.Request[harnessv1.CheckActionGrantRequest],
) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	msg := req.Msg
	risk := protoToSecurityRisk(msg.GetRiskLevel(), false)
	selfID := h.selfNodeID()
	targetNode := strings.TrimSpace(msg.GetTargetNodeId())

	fakeDef := harness.ToolDefinition{
		Name: msg.GetScopeKey(), Title: msg.GetTitle(), RiskLevel: risk, OwnerPluginID: "core.harness",
	}
	invReq := harness.InvokeRequest{
		ConversationID: msg.GetConversationId(),
		ToolName:       msg.GetScopeKey(),
		Arguments:      actionGrantArgsJSON(msg.GetDetail()),
		ModeID:         strings.TrimSpace(msg.GetModeId()),
		TargetNodeID:   targetNode,
	}

	// Stage-2 target-node check: enforce target machine's local DENY rules & audit ledger without opening a second
	// manual approval card on the headless remote machine.
	if isTrustedStage2GrantRequest(ctx, req.Header()) {
		invReq.PreAuthorized = true
		dec, reason := h.evaluateStage2GrantPolicy(ctx, fakeDef, invReq)
		if dec == security.DecisionDeny {
			_, _ = h.audit.Append(security.AuditRecord{
				PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
				Action: "grant.stage2:" + msg.GetScopeKey(), Risk: risk, Decision: security.DecisionDeny, DetailJSON: msg.GetDetail(),
			})
			return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: false, Reason: reason}), nil
		}
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
			Action: "grant.stage2:" + msg.GetScopeKey(), Risk: risk, Decision: security.DecisionAllow, DetailJSON: msg.GetDetail(),
		})
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
	}

	if msg.GetUserDecides() {
		out, err := h.checkUserDecision(ctx, msg, fakeDef, invReq)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(out), nil
	}
	if msg.GetScopeKey() == folderAccessKey {
		out, err := h.checkFolderAccess(ctx, msg, fakeDef, invReq)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(out), nil
	}

	// Stage-1 home-node policy & approval gate: evaluate explicit DENY rules BEFORE session grants so a newly-added
	// DENY rule takes effect immediately, matching `sdk/go/harness/registry.go`.
	kind := scopeKindForInvoke(risk, targetNode, selfID)
	dec, reason := h.evaluateStage2GrantPolicy(ctx, fakeDef, invReq)
	if dec == security.DecisionDeny {
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
			Action: "grant.check:" + msg.GetScopeKey(), Risk: risk, Decision: security.DecisionDeny, DetailJSON: msg.GetDetail(),
		})
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: false, Reason: reason}), nil
	}

	if h.grants.ConsumeIfGranted(msg.GetConversationId(), kind, msg.GetScopeKey()) ||
		h.grants.ConsumeIfGranted(msg.GetConversationId(), kind, "*") {
		noteTrail(ctx, approvalTrail{Source: trailGranted, Outcome: trailExecuted})
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
			Action: "grant.check:" + msg.GetScopeKey(), Risk: risk, Decision: security.DecisionAllow, DetailJSON: msg.GetDetail(),
		})
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
	}

	switch dec {
	case security.DecisionAskOnce, security.DecisionAskAlways:
		command := ""
		if risk == security.RiskSystemExec {
			command, _ = commandAndPurposeFromArgs(invReq.Arguments)
		}
		fallbackBody := gateCardBody(msg.GetTitle(), firstNonEmptyString([]string{command, msg.GetDetail()}))
		var (
			verdict harness.ApprovalVerdict
			err     error
		)
		if reason == gateDelegateMarker {
			verdict, err = h.delegateGateWithSummary(ctx, fakeDef, invReq, fallbackBody, command)
		} else {
			verdict, err = h.awaitToolApproval(ctx, fakeDef, invReq, fallbackBody)
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeAborted, err)
		}
		ok := verdict.Approved
		denyReason := ""
		d := security.DecisionAllow
		if !ok {
			d = security.DecisionDeny
			if strings.TrimSpace(verdict.ResultText) != "" {
				denyReason = verdict.ResultText
			} else {
				denyReason = harness.RejectedByUserText(msg.GetScopeKey(), verdict.Note)
			}
		}
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
			Action: "grant.check:" + msg.GetScopeKey(), Risk: risk, Decision: d, DetailJSON: msg.GetDetail(),
		})
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: ok, Reason: denyReason}), nil
	default:
		_, _ = h.audit.Append(security.AuditRecord{
			PluginID: "core.harness", SessionID: msg.GetConversationId(), NodeID: selfID,
			Action: "grant.check:" + msg.GetScopeKey(), Risk: risk, Decision: security.DecisionAllow, DetailJSON: msg.GetDetail(),
		})
		return connect.NewResponse(&harnessv1.CheckActionGrantResponse{Allowed: true}), nil
	}
}

func gateCardBody(title, detail string) string {
	if d := strings.TrimSpace(detail); d != "" {
		return d
	}
	return strings.TrimSpace(title)
}
