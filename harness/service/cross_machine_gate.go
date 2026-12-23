package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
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

var (
	handleAffinityKeys = []string{"shell_id", "terminal_id", "page_id"}
	remoteURIPathKeys  = []string{"path", "file_path", "target_path", "dest_path", "cwd", "workdir"}
)

func allCIStrings(obj map[string]any, wantKey string) []string {
	var out []string
	for k, rawVal := range obj {
		if strings.EqualFold(k, wantKey) {
			if s, ok := rawVal.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func deleteCIKey(obj map[string]any, wantKey string) bool {
	removed := false
	for k := range obj {
		if strings.EqualFold(k, wantKey) {
			delete(obj, k)
			removed = true
		}
	}
	return removed
}

// homeExecutedCrossMachineTool returns true for capability tools that deliberately run on the caller's home node
// even when `machine` is passed in their JSON arguments (they validate `accessible_machine_ids` and perform their
// own remote RPCs / home conversation ledger mutations).
func homeExecutedCrossMachineTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "vantaloom_whoami",
		"vantaloom_session_list",
		"vantaloom_session_events",
		"vantaloom_session_create",
		"vantaloom_session_fork",
		"vantaloom_session_rename",
		"vantaloom_session_archive",
		"vantaloom_session_send",
		"vantaloom_wait",
		folderAccessKey,
		"vantaloom_deliver_artifact",
		"vantaloom_transfer_file",
		"vantaloom_remote_subagent":
		return true
	default:
		return false
	}
}

type parsedTargetArgs struct {
	targets  []string
	rewrote  bool
	argsJSON json.RawMessage
}

func extractTargetAndSanitizeArgs(raw string, selfNodeID string, homeTool bool) (parsedTargetArgs, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return parsedTargetArgs{argsJSON: json.RawMessage(trimmed)}, nil
	}

	var targets []string
	addTarget := func(t string) {
		t = strings.TrimSpace(t)
		if t != "" {
			targets = append(targets, t)
		}
	}

	if !homeTool {
		for _, m := range allCIStrings(obj, "machine") {
			addTarget(m)
		}
	}

	rewrote := false
	for _, secretKey := range []string{"_vtl_session_token", "_vtl_session_url", "_vtl_bin_dir"} {
		if deleteCIKey(obj, secretKey) {
			rewrote = true
		}
	}
	for _, key := range handleAffinityKeys {
		var matchedKeys []string
		for k := range obj {
			if strings.EqualFold(k, key) {
				matchedKeys = append(matchedKeys, k)
			}
		}
		for _, k := range matchedKeys {
			val, ok := obj[k].(string)
			if !ok {
				continue
			}
			if idx := strings.Index(val, "::"); idx > 0 {
				prefixNode := strings.TrimSpace(val[:idx])
				localID := val[idx+2:]
				if prefixNode == "" || strings.TrimSpace(localID) == "" {
					return parsedTargetArgs{}, fmt.Errorf("harness: malformed machine-qualified %s %q", key, val)
				}
				addTarget(prefixNode)
				delete(obj, k)
				obj[key] = localID
				rewrote = true
			}
		}
	}

	if !homeTool {
		for _, key := range remoteURIPathKeys {
			var matchedKeys []string
			for k := range obj {
				if strings.EqualFold(k, key) {
					matchedKeys = append(matchedKeys, k)
				}
			}
			for _, k := range matchedKeys {
				val, ok := obj[k].(string)
				if !ok {
					continue
				}
				nID, nativePath, isRemote := node.ParseWorkspaceURI(val, selfNodeID)
				if isRemote {
					addTarget(nID)
					delete(obj, k)
					obj[key] = nativePath
					rewrote = true
				} else if strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "machine://") {
					delete(obj, k)
					obj[key] = nativePath
					rewrote = true
				}
			}
		}
	}

	outBytes := json.RawMessage(trimmed)
	if rewrote {
		if b, err := json.Marshal(obj); err == nil {
			outBytes = b
		}
	}
	return parsedTargetArgs{
		targets:  targets,
		rewrote:  rewrote,
		argsJSON: outBytes,
	}, nil
}

func (h *Handler) resolveMachineToken(ctx context.Context, raw string) (string, error) {
	return node.ResolveFleetMachine(ctx, h.loomClient, h.selfNodeID(), raw)
}

func (h *Handler) prepareAndInvokeCall(ctx context.Context, msg *harnessv1.CallCapabilityToolRequest, preAuthorized bool) (harness.InvokeResponse, error) {
	selfID := h.selfNodeID()
	if strings.TrimSpace(msg.GetToolName()) == transferToolName {
		return h.prepareAndInvokeTransferTool(ctx, msg, preAuthorized)
	}
	homeTool := homeExecutedCrossMachineTool(msg.GetToolName())

	parsed, err := extractTargetAndSanitizeArgs(msg.GetArgumentsJson(), selfID, homeTool)
	if err != nil {
		return harness.InvokeResponse{ContentText: err.Error(), IsError: true}, nil
	}

	var candidates []string
	if t := strings.TrimSpace(msg.GetTargetNodeId()); t != "" {
		candidates = append(candidates, t)
	} else if msg.GetMeta() != nil && strings.TrimSpace(msg.GetMeta().GetTargetNodeId()) != "" {
		candidates = append(candidates, strings.TrimSpace(msg.GetMeta().GetTargetNodeId()))
	}
	candidates = append(candidates, parsed.targets...)

	resolvedTarget := selfID
	hasExplicit := false
	for _, cand := range candidates {
		resolved, rErr := h.resolveMachineToken(ctx, cand)
		if rErr != nil {
			return harness.InvokeResponse{ContentText: rErr.Error(), IsError: true}, nil
		}
		if !hasExplicit {
			resolvedTarget = resolved
			hasExplicit = true
			continue
		}
		if node.IsLocal(resolvedTarget, selfID) && !node.IsLocal(resolved, selfID) {
			resolvedTarget = resolved
			continue
		}
		if !node.IsLocal(resolvedTarget, selfID) && !node.IsLocal(resolved, selfID) && resolvedTarget != resolved {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("harness: conflicting target machines %q vs %q in tool call", resolvedTarget, resolved),
				IsError:     true,
			}, nil
		}
	}

	if node.IsLocal(resolvedTarget, selfID) {
		var localEnv map[string]string
		if len(msg.GetLocalProcessEnv()) > 0 {
			localEnv = maps.Clone(msg.GetLocalProcessEnv())
		}
		return h.registry.Invoke(ctx, harness.InvokeRequest{
			ConversationID:  msg.GetConversationId(),
			ACPSessionID:    msg.GetSessionId(),
			ToolCallID:      msg.GetToolCallId(),
			NodeID:          selfID,
			TargetNodeID:    selfID,
			CallerNodeID:    strings.TrimSpace(msg.GetCallerNodeId()),
			ReadOnlyMount:   msg.GetReadOnlyMount(),
			WorkspaceRoot:   msg.GetWorkspaceRoot(),
			WorkspaceRoots:  msg.GetWorkspaceRoots(),
			ToolName:        msg.GetToolName(),
			Arguments:       parsed.argsJSON,
			PreAuthorized:   preAuthorized,
			ModeID:          strings.TrimSpace(msg.GetModeId()),
			RoundID:         strings.TrimSpace(msg.GetRoundId()),
			AgentKind:       strings.TrimSpace(msg.GetAgentKind()),
			ReadableDirs:    msg.GetReadableDirs(),
			AgentNativeAuto: msg.GetAgentNativeAuto(),
			LocalProcessEnv: localEnv,
		})
	}

	// Prevent multi-hop cross-machine forwarding loops.
	if callerNode := strings.TrimSpace(msg.GetCallerNodeId()); callerNode != "" && !node.IsLocal(callerNode, selfID) {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("harness: multi-hop remote forwarding denied (%s -> %s -> %s)", callerNode, selfID, resolvedTarget),
			IsError:     true,
		}, nil
	}

	def, found := h.registry.Lookup(msg.GetToolName())
	if !found {
		return harness.InvokeResponse{
			ContentText: fmt.Sprintf("%v: %s", harness.ErrToolNotFound, msg.GetToolName()),
			IsError:     true,
		}, nil
	}

	scope, authErr := h.authorizeRemoteConversationScope(ctx, msg.GetConversationId(), resolvedTarget)
	if authErr != nil {
		return harness.InvokeResponse{ContentText: authErr.Error(), IsError: true}, nil
	}
	isMutating := !def.ReadOnly || def.RiskLevel != security.RiskReadOnly
	if isMutating {
		if scope.allReadOnly || (!scope.hasFullGrant && len(scope.writableRoots) == 0) {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("harness: machine %q is mounted read-only for this conversation; mutating tool %q is denied", resolvedTarget, def.Name),
				IsError:     true,
			}, nil
		}
		if blockedPath, blocked := findReadOnlyBlockedArgPath(parsed.argsJSON, firstNonEmptyString(scope.writableRoots), scope.writableRoots, scope.readOnlyRoots); blocked {
			return harness.InvokeResponse{
				ContentText: fmt.Sprintf("harness: path %q falls within a read-only workspace mount on machine %q; mutating tool %q is denied", blockedPath, resolvedTarget, def.Name),
				IsError:     true,
			}, nil
		}
	}

	effectiveRoots := scope.allRoots
	if isMutating {
		effectiveRoots = scope.writableRoots
	}
	firstRoot := firstNonEmptyString(effectiveRoots)
	stage1Args := stampTargetMachineArg(parsed.argsJSON, resolvedTarget)

	return h.registry.Invoke(ctx, harness.InvokeRequest{
		ConversationID:  msg.GetConversationId(),
		ACPSessionID:    msg.GetSessionId(),
		ToolCallID:      msg.GetToolCallId(),
		NodeID:          resolvedTarget,
		TargetNodeID:    resolvedTarget,
		CallerNodeID:    selfID,
		ReadOnlyMount:   scope.allReadOnly,
		WorkspaceRoot:   firstRoot,
		WorkspaceRoots:  effectiveRoots,
		ToolName:        msg.GetToolName(),
		Arguments:       stage1Args,
		PreAuthorized:   preAuthorized,
		ModeID:          strings.TrimSpace(msg.GetModeId()),
		RoundID:         strings.TrimSpace(msg.GetRoundId()),
		AgentKind:       strings.TrimSpace(msg.GetAgentKind()),
		AgentNativeAuto: msg.GetAgentNativeAuto(),
	})
}

type remoteMountScope struct {
	allRoots      []string
	writableRoots []string
	readOnlyRoots []string
	hasFullGrant  bool
	allReadOnly   bool
}

func firstNonEmptyString(list []string) string {
	for _, s := range list {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func findReadOnlyBlockedArgPath(raw json.RawMessage, primaryWritableRoot string, writableRoots, readOnlyRoots []string) (string, bool) {
	if len(readOnlyRoots) == 0 || len(raw) == 0 {
		return "", false
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return "", false
	}
	for _, key := range remoteURIPathKeys {
		for _, val := range allCIStrings(obj, key) {
			if strings.TrimSpace(val) == "" {
				continue
			}
			if node.IsArgPathBlockedByReadOnlyMountAnyOS(val, primaryWritableRoot, writableRoots, readOnlyRoots) {
				return val, true
			}
		}
	}
	return "", false
}

func (h *Handler) authorizeRemoteConversationTarget(ctx context.Context, conversationID, targetNode string) (remoteRoots []string, allReadOnly bool, err error) {
	sc, err := h.authorizeRemoteConversationScope(ctx, conversationID, targetNode)
	if err != nil {
		return nil, false, err
	}
	return sc.allRoots, sc.allReadOnly, nil
}

func (h *Handler) authorizeRemoteConversationScope(ctx context.Context, conversationID, targetNode string) (remoteMountScope, error) {
	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		return remoteMountScope{}, fmt.Errorf("harness: cross-machine tool execution requires a conversation_id")
	}
	if h.convClient == nil {
		return remoteMountScope{}, fmt.Errorf("harness: conversation service unavailable; cannot verify accessible_machine_ids for machine %q", targetNode)
	}
	cCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	res, gErr := h.convClient.GetConversation(cCtx, connect.NewRequest(&convv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: h.selfNodeID()},
		ConversationId: convID,
	}))
	if gErr != nil || res.Msg.GetConversation() == nil {
		return remoteMountScope{}, fmt.Errorf("harness: failed to load conversation %s for cross-machine authorization: %v", convID, gErr)
	}
	conv := res.Msg.GetConversation()
	selfID := h.selfNodeID()

	_, remoteMounts, mountNodes := node.PartitionWorkspaces(conv.GetWorkspaceRoots(), conv.GetRemoteWorkspaces(), selfID)
	hasFullGrant := slices.ContainsFunc(conv.GetAccessibleMachineIds(), func(m string) bool {
		return node.NormalizeID(m) == targetNode
	})
	if !hasFullGrant && !slices.Contains(mountNodes, targetNode) {
		return remoteMountScope{}, fmt.Errorf("harness: access denied — machine %q is not in conversation %s accessible_machine_ids", targetNode, convID)
	}

	var sc remoteMountScope
	sc.hasFullGrant = hasFullGrant
	hasMount := false
	for _, m := range remoteMounts {
		if m.GetNodeId() != targetNode {
			continue
		}
		if p := strings.TrimSpace(m.GetPath()); p != "" {
			hasMount = true
			sc.allRoots = append(sc.allRoots, p)
			if m.GetReadOnly() {
				sc.readOnlyRoots = append(sc.readOnlyRoots, p)
			} else {
				sc.writableRoots = append(sc.writableRoots, p)
			}
		}
	}
	sc.allReadOnly = !sc.hasFullGrant && hasMount && len(sc.writableRoots) == 0
	return sc, nil
}

func stampTargetMachineArg(raw json.RawMessage, targetNode string) json.RawMessage {
	if targetNode == "" {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	deleteCIKey(obj, "machine")
	obj["machine"] = targetNode
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}
