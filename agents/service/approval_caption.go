package service

import (
	"strings"

	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// approvalCaption is what the approval card, the inbox and the list of what waits on the user call a permission
// request: the words of that tool call's row in the flow (the same assimilation, sdk/go/harness), not the agent's
// own title — Antigravity titles an MCP call "Run mcp_vantaloom_vantaloom_whoami" (agy-fixes-should.md §2).
// A plan confirmation (switch_mode) keeps the agent's title (the workbench words that card itself); a call the
// assimilation cannot name keeps it too.
func (s *managedACPSession) approvalCaption(tc acp.PermissionToolCall) string {
	raw := strings.TrimSpace(tc.Title)
	if tc.Kind == "switch_mode" {
		return raw
	}
	// The row of this call, when the agent announced it before asking: what it was recognised as there.
	var prevTool, prevKind, prevInput string
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil {
		if open := ts.openTools[tc.ToolCallID]; open != nil {
			prevTool, prevKind, prevInput = open.toolName, open.acpKind, open.rawInput
		}
	}
	root, roots := s.workspaceRoot, s.workspaceRoots
	s.mu.Unlock()

	ev := harness.AssimilateToolUpdateWithProfile(s.effectiveToolProfile(), acp.NormalizedUpdate{
		ToolCallID: tc.ToolCallID,
		Title:      tc.Title,
		HasTitle:   raw != "",
		ToolKind:   tc.Kind,
		Status:     "pending",
		RawInput:   tc.RawInput,
		Locations:  tc.Locations,
		Meta:       tc.Meta,
	}, prevTool, prevKind, prevInput, 0, 0, root, roots)
	title := strings.TrimSpace(ev.Title)
	if title == "" || title == raw {
		return raw
	}
	return strings.TrimSpace(ev.ActionLabel + " " + title)
}
