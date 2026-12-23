package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/conversations/workfolder"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

// The folders a conversation may use can change while its agent runs: the user edits them, or the agent asks for one.
// An agent that works only through Vantaloom's tools needs no restart for that — every call is checked against the
// folders as they are then — so it is told and goes on. An agent with tools of its own got its folders at its start.

const foldersContextKey = "folders"

// folders is the working directory and every local folder the conversation may use right now.
func (s *managedACPSession) folders() (string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceRoot, slices.Clone(s.workspaceRoots)
}

func (s *managedACPSession) setFolders(roots []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaceRoots = slices.Clone(roots)
	if len(roots) > 0 {
		s.workspaceRoot = roots[0]
	}
}

// foldersInPlace is the folders this process goes on with when the conversation's are roots, and false when it has to
// be started anew for them. The same folders in another order keep the working directory where it is: a folder the
// agent added is listed last here and before the scratchpad in the conversation.
func (s *managedACPSession) foldersInPlace(roots []string) ([]string, bool) {
	_, now := s.folders()
	if !s.foldersFollowable() {
		return roots, slices.Equal(s.launchRoots, roots)
	}
	if len(now) == len(roots) && !slices.ContainsFunc(roots, func(r string) bool { return !workfolder.Contains(now, r) }) {
		return now, true
	}
	return roots, s.builtinAgent || (len(now) > 0 && len(roots) > 0 && workfolder.Same(now[0], roots[0]))
}

// foldersFollowable: every tool of this agent is Vantaloom's.
func (s *managedACPSession) foldersFollowable() bool {
	return s.builtinAgent || s.launchSettings.stripNativeTools
}

// foldersNotice tells the agent the folders it has now when they are not the ones it was started with ("" otherwise).
func (s *managedACPSession) foldersNotice() string {
	_, roots := s.folders()
	s.mu.Lock()
	told := s.injectedContext[foldersContextKey]
	s.mu.Unlock()
	if slices.Equal(roots, s.launchRoots) && told == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("<vantaloom_folders>\nThe folders you can use in this conversation are now:\n")
	for i, r := range roots {
		b.WriteString("- " + r)
		if i == 0 {
			b.WriteString(" (working directory)")
		}
		b.WriteString("\n")
	}
	b.WriteString("</vantaloom_folders>")
	return b.String()
}

// addFolderToolName is core.orchestration's tool that adds a folder to the conversation (written into its record).
const addFolderToolName = "vantaloom_add_folder"

// takeAddedFolder puts what vantaloom_add_folder just wrote into effect within the running turn: the calls after this
// one, the sub-agents started from here on, and what a rollback of the turn covers. It returns what the agent has to
// know beyond the tool's own answer.
func (h *Handler) takeAddedFolder(ctx context.Context, convID string) (string, error) {
	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(rCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"}, ConversationId: convID,
	}))
	if err != nil {
		return "", fmt.Errorf("the folder is in the conversation, but not in this turn yet: %w", err)
	}
	conv, selfID := res.Msg.GetConversation(), h.env.EffectiveNodeID()
	local, mounts, remoteNodes := node.PartitionWorkspaces(conv.GetWorkspaceRoots(), conv.GetRemoteWorkspaces(), selfID)
	explicit := normalizeExplicitMachineIDs(conv.GetAccessibleMachineIds(), selfID)
	machines := mergeRemoteMachineIDs(explicit, remoteNodes, selfID)

	sess := h.liveSession(convID)
	if sess == nil {
		h.joinFolders(convID, local)
		h.setConvRemoteScopeWithExplicit(convID, explicit, machines, mounts)
		return "", nil
	}
	_, mountsBefore := sess.remoteScope()
	added := h.joinFolders(convID, local)
	sess.setFolders(h.foldersOf(convID))
	sess.updateRemoteScopeWithExplicit(explicit, machines, mounts)
	sess.toldFolders()
	sess.snapshotAddedFolders(added, mountsBeyond(mounts, mountsBefore))
	if len(added) > 0 && !sess.foldersFollowable() {
		return "Vantaloom's tools can use it now; tools of your own were started without it and get it with your next turn.", nil
	}
	return "", nil
}

// joinFolders appends folders behind the ones the conversation's turn has (the working directory stays) and returns
// the new ones. Folders the user took away meanwhile go with the next turn.
func (h *Handler) joinFolders(convID string, folders []string) (added []string) {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	roots := slices.Clone(h.convRoots[convID])
	for _, dir := range folders {
		if !workfolder.Contains(roots, dir) {
			roots, added = append(roots, dir), append(added, dir)
		}
	}
	h.convRoots[convID] = roots
	return added
}

func (h *Handler) foldersOf(convID string) []string {
	_, roots := h.resolveConversationRoots(convID, "")
	return roots
}

func mountsBeyond(now, before []*commonv1.MachinePath) []*commonv1.MachinePath {
	return slices.DeleteFunc(slices.Clone(now), func(m *commonv1.MachinePath) bool {
		return slices.ContainsFunc(before, func(b *commonv1.MachinePath) bool {
			return b.GetNodeId() == m.GetNodeId() && b.GetPath() == m.GetPath()
		})
	})
}

// toldFolders: the agent knows its folders from a tool's answer, the next turn does not repeat them.
func (s *managedACPSession) toldFolders() {
	notice := s.foldersNotice()
	if notice == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.injectedContext == nil {
		s.injectedContext = map[string]string{}
	}
	s.injectedContext[foldersContextKey] = noticeFingerprint(notice)
}
