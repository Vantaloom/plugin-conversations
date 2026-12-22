package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// Every conversation has a scratchpad folder (builtin.session-files) the agent can always use: it is added to the
// conversation's roots for every turn (after the user's folders, so a chosen folder stays the working directory),
// and it is the working directory when no folder is chosen. Its artifacts/ and downloads/ (the user's attachments)
// are explained to gateway / Vantaloom agents in the system prompt; official-subscription agents keep their own prompt.

// scratchpadFor resolves (and creates) the conversation's scratchpad. Probe sessions have none.
func (h *Handler) scratchpadFor(ctx context.Context, convID string) (string, error) {
	if !inboxEligible(convID) {
		return "", nil
	}
	h.sessMu.Lock()
	cached := h.scratchpads[convID]
	h.sessMu.Unlock()
	if cached != "" {
		return cached, nil
	}
	if h.sessionFiles == nil {
		return "", fmt.Errorf("session files service unavailable")
	}
	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.sessionFiles.ResolveSession(rCtx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil {
		return "", fmt.Errorf("resolve conversation folder: %w", err)
	}
	path := filepath.Clean(res.Msg.GetPaths().GetScratchpad())
	h.sessMu.Lock()
	h.scratchpads[convID] = path
	h.sessMu.Unlock()
	return path, nil
}

// withScratchpadRoot appends the scratchpad after the user's roots (deduplicated).
func withScratchpadRoot(roots []string, scratchpad string) []string {
	if scratchpad == "" || slices.ContainsFunc(roots, func(r string) bool { return strings.EqualFold(filepath.Clean(r), scratchpad) }) {
		return roots
	}
	return append(slices.Clone(roots), scratchpad)
}

// scratchpadOf returns the conversation's scratchpad when it was resolved.
func (h *Handler) scratchpadOf(convID string) string {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	return h.scratchpads[convID]
}

// decorateContractForWorkspace tells non-official agents about their scratchpad (and that no workspace folder is
// selected, when that is the case). Official-subscription agents keep their vendor prompt untouched.
func decorateContractForWorkspace(staticContract string, roots []string, scratchpad string, isOfficial bool) string {
	if isOfficial || strings.Contains(staticContract, "[Scratchpad]") {
		return staticContract
	}
	var b strings.Builder
	b.WriteString(staticContract)
	if scratchpad != "" {
		sep := string(filepath.Separator)
		b.WriteString("\n\n[Scratchpad] Your scratchpad folder is " + scratchpad + " — always available to you and private to this conversation. " +
			"Put temporary files, experiments, test scripts and notes there, never in the user's folders. " +
			"Deliverables you make for the user (reports, generated files, exports) go in " + scratchpad + sep + "artifacts. " +
			"Files the user attaches to messages are in " + scratchpad + sep + "downloads (read-only: copy one into the scratchpad before changing it).")
	}
	userRoots := 0
	for _, r := range roots {
		if !strings.EqualFold(filepath.Clean(r), scratchpad) {
			userRoots++
		}
	}
	if userRoots == 0 {
		b.WriteString("\n\n[Workspace Status] No workspace folder is selected for this conversation; your working directory is the scratchpad. " +
			"If asked what folder you are in, say that no workspace folder is selected.")
	}
	return strings.TrimSpace(b.String())
}
