package store

import (
	"path/filepath"
	"slices"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

// Hub registration IDs are 32 lowercase hex digits. Normal node IDs do not
// need a fleet RPC. A candidate's shape alone never identifies the host.
func mightReferenceHub(roots []string, mounts []*commonv1.MachinePath, grants []string) bool {
	for _, root := range roots {
		id, _, remote := node.ParseWorkspaceURI(root, "")
		if remote && node.LooksLikeHubMachineID(id) {
			return true
		}
	}
	for _, mount := range mounts {
		if node.LooksLikeHubMachineID(mount.GetNodeId()) {
			return true
		}
	}
	return slices.ContainsFunc(grants, node.LooksLikeHubMachineID)
}

// ResolveConversationWorkspaces projects existing records onto the current
// node identity for consumers without editing the stored record on read.
// Call with owned snapshots, outside of store locks.
func (e *Engine) ResolveConversationWorkspaces(items ...*conversationsv1.ConversationItem) {
	if e.hubRoutes == nil {
		return
	}
	if !slices.ContainsFunc(items, func(c *conversationsv1.ConversationItem) bool {
		return mightReferenceHub(nil, c.GetRemoteWorkspaces(), c.GetAccessibleMachineIds())
	}) {
		return
	}
	routes := e.hubRoutes()
	for _, c := range items {
		e.applyHubRoutes(c, routes)
	}
}

func (e *Engine) applyHubRoutes(c *conversationsv1.ConversationItem, routes map[string]string) {
	if len(routes) == 0 || c == nil {
		return
	}
	// The native roots field grants read-write access. Read-only (including a
	// read-only entry duplicated under a different spelling) cannot move there.
	readOnly := make(map[string]bool)
	for _, m := range c.GetRemoteWorkspaces() {
		if routes[m.GetNodeId()] == e.nodeID && m.GetReadOnly() {
			readOnly[filepath.Clean(m.GetPath())] = true
		}
	}
	changed := false
	for _, m := range c.GetRemoteWorkspaces() {
		target := routes[m.GetNodeId()]
		if target == "" || (target == e.nodeID && (!filepath.IsAbs(m.GetPath()) || readOnly[filepath.Clean(m.GetPath())])) {
			continue
		}
		m.NodeId = target
		changed = true
	}
	for i, id := range c.GetAccessibleMachineIds() {
		if target := routes[id]; target != "" {
			c.AccessibleMachineIds[i] = target
			changed = true
		}
	}
	if changed {
		c.WorkspaceRoots, c.RemoteWorkspaces, c.AccessibleMachineIds = canonicalizeConversationWorkspaces(
			c.WorkspaceRoots, c.RemoteWorkspaces, c.AccessibleMachineIds, e.nodeID,
		)
	}
}
