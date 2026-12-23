package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/node"
)

// Config configures optional L96 multi-machine identity, fleet name resolution, remote directory watch streams, and who
// decides on folders outside a session's own.
type Config struct {
	SelfNodeID  string
	LoomNet     loomNetClient
	WatchClient directoryWatchClient
	Gate        folderGate
}

// Configure sets the runtime node identity and optional multi-machine clients on Handler.
func (h *Handler) Configure(cfg Config) {
	if id := strings.TrimSpace(cfg.SelfNodeID); id != "" {
		h.selfID = node.NormalizeID(id)
	}
	if cfg.LoomNet != nil {
		h.loom = cfg.LoomNet
	}
	if cfg.Gate != nil {
		h.gate = cfg.Gate
	}
	if cfg.WatchClient != nil {
		h.settle.watchClient = cfg.WatchClient
	}
	h.settle.selfID = h.selfNodeID()
}

func (h *Handler) selfNodeID() string {
	if strings.TrimSpace(h.selfID) == "" {
		return node.LocalID
	}
	return h.selfID
}

func targetForNode(targetNode, selfID string) *commonv1.NodeTarget {
	if targetNode == "" || node.IsLocal(targetNode, selfID) {
		return localTarget()
	}
	return &commonv1.NodeTarget{NodeId: node.NormalizeID(targetNode)}
}

func metaForNode(targetNode, selfID string) *commonv1.CommandMeta {
	if targetNode == "" || node.IsLocal(targetNode, selfID) {
		return &commonv1.CommandMeta{TargetNodeId: "local"}
	}
	return &commonv1.CommandMeta{TargetNodeId: node.NormalizeID(targetNode)}
}

func ctxForNode(ctx context.Context, targetNode, selfID string) context.Context {
	if targetNode == "" || node.IsLocal(targetNode, selfID) {
		return ctx
	}
	return node.WithTargetNode(ctx, node.NormalizeID(targetNode))
}

// callerAuthorizedRemoteMachines returns the deduplicated list of remote canonical node IDs authorized for callerConv.
func (h *Handler) callerAuthorizedRemoteMachines(callerConv *conversationsv1.ConversationItem) []string {
	selfID := h.selfNodeID()
	_, _, mountNodes := node.PartitionWorkspaces(callerConv.GetWorkspaceRoots(), callerConv.GetRemoteWorkspaces(), selfID)
	var out []string
	add := func(raw string) {
		clean := node.NormalizeID(raw)
		if clean == "" || node.IsLocal(clean, selfID) {
			return
		}
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	for _, m := range callerConv.GetAccessibleMachineIds() {
		add(m)
	}
	for _, m := range mountNodes {
		add(m)
	}
	return out
}

// callerCanHostSessionOnRemote reports whether `callerConv` has full execution/write access on `targetNode`
// (either explicitly listed in `accessible_machine_ids` or having at least one writable mount on `targetNode`).
// A remote machine attached solely via `ReadOnly: true` mounts cannot host new sessions, forks, or RW escalations.
func (h *Handler) callerCanHostSessionOnRemote(callerConv *conversationsv1.ConversationItem, targetNode string) bool {
	selfID := h.selfNodeID()
	clean := node.NormalizeID(targetNode)
	if clean == "" || node.IsLocal(clean, selfID) {
		return true
	}
	if callerConv == nil {
		return false
	}
	for _, m := range callerConv.GetAccessibleMachineIds() {
		if node.NormalizeID(m) == clean {
			return true
		}
	}
	_, mounts, _ := node.PartitionWorkspaces(callerConv.GetWorkspaceRoots(), callerConv.GetRemoteWorkspaces(), selfID)
	for _, rm := range mounts {
		if rm != nil && node.NormalizeID(rm.GetNodeId()) == clean && !rm.GetReadOnly() && strings.TrimSpace(rm.GetPath()) != "" {
			return true
		}
	}
	return false
}

func (h *Handler) callerHasExplicitMachineGrant(callerConv *conversationsv1.ConversationItem, targetNode string) bool {
	selfID := h.selfNodeID()
	clean := node.NormalizeID(targetNode)
	if clean == "" || node.IsLocal(clean, selfID) {
		return true
	}
	if callerConv == nil {
		return false
	}
	return slices.ContainsFunc(callerConv.GetAccessibleMachineIds(), func(m string) bool {
		return node.NormalizeID(m) == clean
	})
}

// authorizeRemoteMountPath checks whether `callerConv` may attach `uriPath` on remote `resNode` to a new session,
// enforcing longest-prefix specificity (so a deeper `ReadOnly: true` sub-mount inside a writable parent stays read-only)
// and failing closed when `uriPath` escapes the caller's scoped mounts without a full `accessible_machine_ids` grant.
func (h *Handler) authorizeRemoteMountPath(
	callerConv *conversationsv1.ConversationItem,
	resNode, uriPath string,
) (readOnly bool, err error) {
	selfID := h.selfNodeID()
	cleanNode := node.NormalizeID(resNode)
	if cleanNode == "" || node.IsLocal(cleanNode, selfID) {
		return false, nil
	}
	if callerConv == nil {
		return true, fmt.Errorf("access denied: caller session context unavailable for machine %q", cleanNode)
	}
	hasFullMachineGrant := h.callerHasExplicitMachineGrant(callerConv, cleanNode)
	_, mounts, _ := node.PartitionWorkspaces(callerConv.GetWorkspaceRoots(), callerConv.GetRemoteWorkspaces(), selfID)
	var writableRoots, readOnlyRoots []string
	for _, rm := range mounts {
		if rm == nil || node.NormalizeID(rm.GetNodeId()) != cleanNode || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		if rm.GetReadOnly() {
			readOnlyRoots = append(readOnlyRoots, rm.GetPath())
		} else {
			writableRoots = append(writableRoots, rm.GetPath())
		}
	}
	if node.IsBlockedByReadOnlyMountAnyOS(uriPath, writableRoots, readOnlyRoots) {
		return true, nil
	}
	if slices.ContainsFunc(writableRoots, func(w string) bool { return node.PathEqualOrDescendantAnyOS(w, uriPath) }) {
		return false, nil
	}
	if hasFullMachineGrant {
		return false, nil
	}
	return true, fmt.Errorf("access denied: folder %q is outside this session's mounted workspaces on machine %q", uriPath, cleanNode)
}

func (h *Handler) computeCrossMachineForkScope(
	callerConv, src *conversationsv1.ConversationItem,
	srcNode, dstNode string,
) (dstLocalRoots []string, dstRemoteMounts []*commonv1.MachinePath, dstAccessible []string) {
	selfID := h.selfNodeID()
	isSelfFork := callerConv != nil && src != nil && callerConv.GetId() == src.GetId() && sameMachineNode(srcNode, selfID, selfID)
	var callerLocalRoots []string
	if callerConv != nil {
		callerLocalRoots, _, _ = node.PartitionWorkspaces(callerConv.GetWorkspaceRoots(), callerConv.GetRemoteWorkspaces(), selfID)
	}
	callerAllowed := h.callerAuthorizedRemoteMachines(callerConv)
	isCallerAllowed := func(nodeID string) bool {
		clean := node.NormalizeID(nodeID)
		if clean == "" || sameMachineNode(clean, dstNode, selfID) || sameMachineNode(clean, srcNode, selfID) {
			return false
		}
		if isSelfFork {
			return true
		}
		return slices.ContainsFunc(callerAllowed, func(m string) bool {
			return sameMachineNode(m, clean, selfID)
		})
	}

	// Only propagate explicit whole-machine grants from `src.GetAccessibleMachineIds()` when `callerConv` itself holds
	// an explicit whole-machine grant (never synthesize whole-machine access from folder-scoped `MachinePath` mounts!).
	for _, m := range src.GetAccessibleMachineIds() {
		clean := node.NormalizeID(m)
		if !isCallerAllowed(clean) {
			continue
		}
		if !isSelfFork && !h.callerHasExplicitMachineGrant(callerConv, clean) {
			continue
		}
		if !slices.Contains(dstAccessible, clean) {
			dstAccessible = append(dstAccessible, clean)
		}
	}

	srcLocalRoots, srcRemoteMounts, _ := node.PartitionWorkspaces(src.GetWorkspaceRoots(), src.GetRemoteWorkspaces(), srcNode)
	if sameMachineNode(srcNode, dstNode, selfID) {
		dstLocalRoots = append(dstLocalRoots, srcLocalRoots...)
	}
	for _, rm := range srcRemoteMounts {
		if rm == nil || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		rmNode := node.NormalizeID(rm.GetNodeId())
		effRO := rm.GetReadOnly()
		if !isSelfFork {
			if sameMachineNode(rmNode, selfID, selfID) {
				// Never let a remote session's `RemoteWorkspaces` entry pointing back at `selfID` escape `callerConv`'s local roots!
				if !slices.ContainsFunc(callerLocalRoots, func(w string) bool {
					return node.PathEqualOrDescendantAnyOS(w, rm.GetPath())
				}) {
					continue
				}
			} else {
				callerRO, mErr := h.authorizeRemoteMountPath(callerConv, rmNode, rm.GetPath())
				if mErr != nil {
					continue
				}
				effRO = effRO || callerRO
			}
		}
		if sameMachineNode(rmNode, dstNode, selfID) {
			if !effRO {
				dstLocalRoots = append(dstLocalRoots, rm.GetPath())
			}
		} else if isCallerAllowed(rmNode) {
			dstRemoteMounts = append(dstRemoteMounts, &commonv1.MachinePath{
				NodeId: rmNode, Path: rm.GetPath(), Label: rm.GetLabel(), ReadOnly: effRO,
			})
		}
	}

	dstRemoteMounts = preserveReadOnlyRemoteSubmounts(src, srcNode, dstNode, selfID, dstAccessible, dstRemoteMounts)
	if !isSelfFork {
		dstRemoteMounts = preserveReadOnlyRemoteSubmounts(callerConv, selfID, dstNode, selfID, dstAccessible, dstRemoteMounts)
	}
	return dstLocalRoots, dstRemoteMounts, dstAccessible
}

func checkTargetRootsDoNotEncloseReadOnlySubmounts(
	refConv *conversationsv1.ConversationItem,
	refHomeNode, targetNode, selfID string,
	targetRoots []string,
) error {
	if refConv == nil || len(targetRoots) == 0 || sameMachineNode(targetNode, refHomeNode, selfID) {
		return nil
	}
	_, mounts, _ := node.PartitionWorkspaces(refConv.GetWorkspaceRoots(), refConv.GetRemoteWorkspaces(), refHomeNode)
	cleanTarget := node.NormalizeID(targetNode)
	for _, rm := range mounts {
		if rm == nil || !rm.GetReadOnly() || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		if !sameMachineNode(node.NormalizeID(rm.GetNodeId()), cleanTarget, selfID) {
			continue
		}
		for _, root := range targetRoots {
			if node.PathEqualOrDescendantAnyOS(root, rm.GetPath()) {
				return fmt.Errorf("access denied: target folder %q on machine %q encloses read-only sub-mount %q; specify a writable sub-folder outside %q", root, cleanTarget, rm.GetPath(), rm.GetPath())
			}
		}
	}
	return nil
}

func preserveReadOnlyRemoteSubmounts(
	refConv *conversationsv1.ConversationItem,
	refHomeNode, dstNode, selfID string,
	dstAccessible []string,
	dstRemoteMounts []*commonv1.MachinePath,
) []*commonv1.MachinePath {
	if refConv == nil {
		return dstRemoteMounts
	}
	wholeMachineNodes := make(map[string]bool, len(dstAccessible))
	for _, m := range dstAccessible {
		wholeMachineNodes[node.NormalizeID(m)] = true
	}
	if len(wholeMachineNodes) == 0 && len(dstRemoteMounts) == 0 {
		return dstRemoteMounts
	}
	_, refMounts, _ := node.PartitionWorkspaces(refConv.GetWorkspaceRoots(), refConv.GetRemoteWorkspaces(), refHomeNode)
	for _, rm := range refMounts {
		if rm == nil || !rm.GetReadOnly() || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		rmNode := node.NormalizeID(rm.GetNodeId())
		if sameMachineNode(rmNode, dstNode, selfID) {
			continue
		}
		enclosedByWritableMount := slices.ContainsFunc(dstRemoteMounts, func(e *commonv1.MachinePath) bool {
			return e != nil && !e.GetReadOnly() && node.NormalizeID(e.GetNodeId()) == rmNode && node.PathEqualOrDescendantAnyOS(e.GetPath(), rm.GetPath())
		})
		if !wholeMachineNodes[rmNode] && !enclosedByWritableMount {
			continue
		}
		cleanPath := node.CleanPathAnyOS(rm.GetPath())
		idx := slices.IndexFunc(dstRemoteMounts, func(e *commonv1.MachinePath) bool {
			return e != nil && node.NormalizeID(e.GetNodeId()) == rmNode && node.CleanPathAnyOS(e.GetPath()) == cleanPath
		})
		if idx >= 0 {
			dstRemoteMounts[idx].ReadOnly = true
			continue
		}
		dstRemoteMounts = append(dstRemoteMounts, &commonv1.MachinePath{
			NodeId:   rmNode,
			Path:     rm.GetPath(),
			Label:    rm.GetLabel(),
			ReadOnly: true,
		})
	}
	return dstRemoteMounts
}

type loomFleetClientAdapter struct {
	loomnetv1connect.LoomNetServiceClient
	inner loomNetClient
}

func (a loomFleetClientAdapter) GetFleetSnapshot(ctx context.Context, req *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error) {
	return a.inner.GetFleetSnapshot(ctx, req)
}

func (h *Handler) resolveMachineID(ctx context.Context, raw string) (string, error) {
	var cli loomnetv1connect.LoomNetServiceClient
	if h.loom != nil {
		cli = loomFleetClientAdapter{inner: h.loom}
	}
	return node.ResolveFleetMachine(ctx, cli, h.selfNodeID(), raw)
}

// authorizeMachineTarget enforces fail-closed multi-machine delegation scope (`caller.accessible_machine_ids`).
func (h *Handler) authorizeMachineTarget(
	ctx context.Context,
	callerConvID string,
	machineArg string,
) (targetNode string, callerConv *conversationsv1.ConversationItem, err error) {
	selfID := h.selfNodeID()
	me, _, err := lookupSession(ctx, h.store, callerConvID)
	if err != nil {
		return "", nil, fmt.Errorf("read this session: %w", err)
	}
	trimmed := strings.TrimSpace(machineArg)
	if trimmed == "" || node.IsLocal(trimmed, selfID) {
		return selfID, me, nil
	}
	resolved, err := h.resolveMachineID(ctx, trimmed)
	if err != nil {
		return "", nil, err
	}
	if node.IsLocal(resolved, selfID) {
		return selfID, me, nil
	}
	allowed := h.callerAuthorizedRemoteMachines(me)
	if !slices.Contains(allowed, resolved) {
		return "", nil, fmt.Errorf("access denied: machine %q is not in this session's accessible_machine_ids", trimmed)
	}
	return resolved, me, nil
}

func (h *Handler) lookupSessionOnNode(ctx context.Context, targetNode, id string) (*conversationsv1.ConversationItem, []*conversationsv1.QueuedPromptItem, error) {
	selfID := h.selfNodeID()
	if targetNode == "" || node.IsLocal(targetNode, selfID) {
		return lookupSession(ctx, h.store, id)
	}
	gCtx, cancel := context.WithTimeout(ctxForNode(ctx, targetNode, selfID), 5*time.Second)
	defer cancel()
	res, err := h.store.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         targetForNode(targetNode, selfID),
		ConversationId: id,
	}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, nil, errSessionNotFound
		}
		return nil, nil, err
	}
	if res.Msg.GetConversation() == nil {
		return nil, nil, errSessionNotFound
	}
	return res.Msg.GetConversation(), res.Msg.GetQueued(), nil
}

// resolveSessionTarget parses optional deep-link `session_id`, checks `machineArg` authorization, and optionally
// auto-probes `caller.accessible_machine_ids` when `machineArg` is omitted and the session is not on the home machine.
func (h *Handler) resolveSessionTarget(
	ctx context.Context,
	callerConvID string,
	rawSessionID string,
	machineArg string,
	allowAutoProbe bool,
) (targetNode string, convID string, callerConv *conversationsv1.ConversationItem, targetConv *conversationsv1.ConversationItem, err error) {
	selfID := h.selfNodeID()
	convID = strings.TrimSpace(rawSessionID)
	linkNode := ""
	if nID, cID, _, ok := parseSessionDeepLink(convID, selfID); ok {
		convID = cID
		linkNode = nID
	}
	if convID == "" {
		convID = callerConvID
	}

	effectiveMachine := strings.TrimSpace(machineArg)
	if linkNode != "" && !node.IsLocal(linkNode, selfID) {
		if effectiveMachine != "" {
			resM, mErr := h.resolveMachineID(ctx, effectiveMachine)
			if mErr != nil {
				return "", "", nil, nil, mErr
			}
			if !node.IsLocal(resM, selfID) && resM != linkNode {
				return "", "", nil, nil, fmt.Errorf("conflicting machine %q vs deep-link machine %q", effectiveMachine, linkNode)
			}
		}
		effectiveMachine = linkNode
	}

	targetNode, callerConv, err = h.authorizeMachineTarget(ctx, callerConvID, effectiveMachine)
	if err != nil {
		return "", "", nil, nil, err
	}

	c, _, lErr := h.lookupSessionOnNode(ctx, targetNode, convID)
	if lErr == nil {
		// If this record on the local directory actually points to another machine, enforce accessible_machine_ids!
		if node.IsLocal(targetNode, selfID) && !isLocalNode(c.GetNodeId(), selfID) {
			recNode := node.NormalizeID(c.GetNodeId())
			allowed := h.callerAuthorizedRemoteMachines(callerConv)
			if !slices.Contains(allowed, recNode) {
				return "", "", nil, nil, fmt.Errorf("%s %q runs on another machine (%s) that is not in this session's accessible_machine_ids", convID, titleOf(c), recNode)
			}
			targetNode = recNode
			if rc, _, rErr := h.lookupSessionOnNode(ctx, targetNode, convID); rErr == nil {
				c = rc
			}
		}
		return targetNode, convID, callerConv, c, nil
	}

	if errors.Is(lErr, errSessionNotFound) && effectiveMachine == "" && allowAutoProbe && convID != callerConvID {
		for _, candNode := range h.callerAuthorizedRemoteMachines(callerConv) {
			rc, _, rErr := h.lookupSessionOnNode(ctx, candNode, convID)
			if rErr == nil {
				return candNode, convID, callerConv, rc, nil
			}
		}
	}

	if errors.Is(lErr, errSessionNotFound) {
		return "", "", nil, nil, fmt.Errorf("no session with id %q (it may have been deleted). Find sessions with vantaloom_session_list", convID)
	}
	return "", "", nil, nil, fmt.Errorf("read session %s: %w", convID, lErr)
}

func isLocalNode(nodeID, selfID string) bool {
	return strings.TrimSpace(nodeID) == "" || node.IsLocal(nodeID, selfID)
}
