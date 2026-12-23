package service

import (
	"slices"
	"strings"

	"vantaloom.dev/plugins/conversations/workfolder"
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

// takeAddedFolders puts folders the agent was just given in the middle of its turn into effect, behind the ones it has:
// its working directory stays. The tool's result told it, so the next turn does not repeat it.
func (h *Handler) takeAddedFolders(convID string, added []string) {
	h.sessMu.Lock()
	roots := slices.Clone(h.convRoots[convID])
	for _, dir := range added {
		if !workfolder.Contains(roots, dir) {
			roots = append(roots, dir)
		}
	}
	h.convRoots[convID] = roots
	sess := h.sessions[convID]
	h.sessMu.Unlock()
	if sess == nil {
		return
	}
	sess.setFolders(roots)
	if notice := sess.foldersNotice(); notice != "" {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		if sess.injectedContext == nil {
			sess.injectedContext = map[string]string{}
		}
		sess.injectedContext[foldersContextKey] = noticeFingerprint(notice)
	}
}
