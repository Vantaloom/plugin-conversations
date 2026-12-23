package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vantaloom.dev/plugins/conversations/workfolder"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func (h *Handler) authorizeSubagentMachineAndFolders(
	ctx context.Context,
	parent *conversationsv1.ConversationItem,
	spec subagentSpec,
) (targetNode string, childRoots []string, childAccessible []string, err error) {
	selfID := h.env.EffectiveNodeID()
	rawM := strings.TrimSpace(spec.machine)

	_, parentRemoteMounts, mountNodes := node.PartitionWorkspaces(parent.GetWorkspaceRoots(), parent.GetRemoteWorkspaces(), selfID)
	explicitAccessible := make(map[string]bool, len(parent.GetAccessibleMachineIds()))
	hasWritableMount := make(map[string]bool, len(parentRemoteMounts))
	var allowedRemotes []string
	for _, m := range parent.GetAccessibleMachineIds() {
		clean := node.NormalizeID(m)
		if clean != "" && !node.IsLocal(clean, selfID) {
			explicitAccessible[clean] = true
			if !slices.Contains(allowedRemotes, clean) {
				allowedRemotes = append(allowedRemotes, clean)
			}
		}
	}
	for _, rm := range parentRemoteMounts {
		if rm != nil && !rm.GetReadOnly() && strings.TrimSpace(rm.GetPath()) != "" {
			hasWritableMount[node.NormalizeID(rm.GetNodeId())] = true
		}
	}
	for _, m := range mountNodes {
		if !slices.Contains(allowedRemotes, m) {
			allowedRemotes = append(allowedRemotes, m)
		}
	}

	canHostOnRemote := func(nodeID string) bool {
		return explicitAccessible[nodeID] || hasWritableMount[nodeID]
	}

	targetNode = selfID
	if rawM != "" && !node.IsLocal(rawM, selfID) {
		resolved, rErr := node.ResolveFleetMachine(ctx, h.loomNetClient, selfID, rawM)
		if rErr != nil {
			return "", nil, nil, &subagentModelRefusal{err: rErr}
		}
		if !node.IsLocal(resolved, selfID) {
			if !slices.Contains(allowedRemotes, resolved) {
				return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("access denied: machine %q is not in this conversation's accessible_machine_ids", rawM)}
			}
			if !canHostOnRemote(resolved) {
				return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("access denied: machine %q is only mounted read-only for this conversation; spawning a sub-agent on it is denied", rawM)}
			}
		}
		targetNode = resolved
	}

	isRemote := !node.IsLocal(targetNode, selfID)
	var targetWritable, targetReadOnly []string
	if isRemote {
		for _, rm := range parentRemoteMounts {
			if rm == nil || node.NormalizeID(rm.GetNodeId()) != targetNode {
				continue
			}
			if p := strings.TrimSpace(rm.GetPath()); p != "" {
				if rm.GetReadOnly() {
					targetReadOnly = append(targetReadOnly, p)
				} else {
					targetWritable = append(targetWritable, p)
				}
			}
		}
	}
	if len(spec.folders) > 0 {
		seen := map[string]bool{}
		for _, rawDir := range spec.folders {
			dir := strings.TrimSpace(rawDir)
			if dir == "" {
				continue
			}
			uNode, uPath, isURI := node.ParseWorkspaceURI(dir, selfID)
			if isURI || strings.HasPrefix(strings.ToLower(dir), "machine://") {
				resolvedUNode, uErr := node.ResolveFleetMachine(ctx, h.loomNetClient, selfID, uNode)
				if uErr != nil {
					return "", nil, nil, &subagentModelRefusal{err: uErr}
				}
				if (!isRemote && !node.IsLocal(resolvedUNode, selfID)) || (isRemote && resolvedUNode != targetNode) {
					return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("folder %q does not belong to target machine %q", dir, targetNode)}
				}
				dir = uPath
			}
			if isRemote {
				if !node.IsAbsAnyOS(dir) {
					return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("remote folder %q is not an absolute path", dir)}
				}
				if node.IsBlockedByReadOnlyMountAnyOS(dir, targetWritable, targetReadOnly) {
					return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("access denied: remote folder %q falls within a read-only mount on machine %q", dir, targetNode)}
				}
				if !explicitAccessible[targetNode] && !slices.ContainsFunc(targetWritable, func(w string) bool {
					return node.PathEqualOrDescendantAnyOS(w, dir)
				}) {
					return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("access denied: remote folder %q is outside writable mounted workspaces on machine %q; add it with %s first", dir, targetNode, addFolderToolName)}
				}
			} else {
				resolved, rErr := workfolder.Resolve(dir)
				if rErr != nil {
					return "", nil, nil, &subagentModelRefusal{err: rErr}
				}
				// The parent's folders are its limit too: handing work off must not reach further than doing it.
				if !workfolder.Within(spec.roots, resolved) {
					return "", nil, nil, &subagentModelRefusal{err: fmt.Errorf("folder %q is not among the folders you can use; add it with %s first", resolved, addFolderToolName)}
				}
				dir = resolved
			}
			if !seen[dir] {
				seen[dir] = true
				childRoots = append(childRoots, dir)
			}
		}
	} else if !isRemote {
		childRoots = slices.Clone(spec.roots)
	} else {
		for _, rm := range parentRemoteMounts {
			if rm.GetNodeId() == targetNode && !rm.GetReadOnly() && strings.TrimSpace(rm.GetPath()) != "" {
				childRoots = append(childRoots, strings.TrimSpace(rm.GetPath()))
			}
		}
	}

	if isRemote && len(targetReadOnly) > 0 {
		for _, root := range childRoots {
			for _, ro := range targetReadOnly {
				if node.PathEqualOrDescendantAnyOS(root, ro) {
					return "", nil, nil, &subagentModelRefusal{
						err: fmt.Errorf("access denied: cannot spawn sub-agent rooted at %q on machine %q because it encloses read-only sub-mount %q; specify a writable sub-folder outside %q", root, targetNode, ro, ro),
					}
				}
			}
		}
	}

	// Only propagate explicit whole-machine grants (`explicitAccessible[m]`), never folder-scoped mounts!
	for _, m := range allowedRemotes {
		if !explicitAccessible[m] {
			continue
		}
		if !isRemote || m != targetNode {
			childAccessible = append(childAccessible, m)
		}
	}
	return targetNode, childRoots, childAccessible, nil
}

func buildSubagentRemoteWorkspaces(
	parent *conversationsv1.ConversationItem,
	targetNode, selfID string,
) []*commonv1.MachinePath {
	if parent == nil {
		return nil
	}
	_, parentRemoteMounts, _ := node.PartitionWorkspaces(parent.GetWorkspaceRoots(), parent.GetRemoteWorkspaces(), selfID)
	isRemote := !node.IsLocal(targetNode, selfID)
	var out []*commonv1.MachinePath
	for _, rm := range parentRemoteMounts {
		if rm == nil || strings.TrimSpace(rm.GetPath()) == "" {
			continue
		}
		rmNode := node.NormalizeID(rm.GetNodeId())
		if isRemote && (rmNode == targetNode || node.IsLocal(rmNode, targetNode)) {
			continue
		}
		out = append(out, &commonv1.MachinePath{
			NodeId:   rmNode,
			Path:     rm.GetPath(),
			Label:    rm.GetLabel(),
			ReadOnly: rm.GetReadOnly(),
		})
	}
	return out
}
