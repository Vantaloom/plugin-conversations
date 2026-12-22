package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// approvalPayload builds the approval event payload the composer's approval card reads: the command line and
// the agent's stated purpose when the permission is for a command, otherwise just the tool identity.
func approvalPayload(approvalID string, tc acp.PermissionToolCall) map[string]any {
	info := map[string]any{
		"id":       approvalID,
		"toolName": tc.Title,
		"acpKind":  tc.Kind,
	}
	var input struct {
		Command     string `json:"command"`
		Cmd         string `json:"cmd"`
		Purpose     string `json:"purpose"`
		Description string `json:"description"`
	}
	if len(tc.RawInput) > 0 && json.Unmarshal(tc.RawInput, &input) == nil {
		cmd := strings.TrimSpace(input.Command)
		if cmd == "" {
			cmd = strings.TrimSpace(input.Cmd)
		}
		if cmd != "" {
			info["command"] = cmd
			// Claude Code's Bash carries its own short `description`; treat it like our `purpose`.
			if purpose := harness.ClampCommandPurpose(firstNonBlank(input.Purpose, input.Description)); purpose != "" {
				info["purpose"] = purpose
			}
		}
	}
	return map[string]any{"approvalId": approvalID, "approval": info}
}

// approvalNoteSource is the inbox source of the note a user attaches to a permission decision.
const approvalNoteSource = "approval-note"

// queueApprovalNote hands the note the user attached to a permission decision to the agent through the conversation
// inbox, like any other news: it is read at the agent's next step (Vantaloom between steps, Claude Code at the next
// PostToolUse / Stop hook, Codex after the tool item ends, Antigravity's relay after the next tool call ends), or — when
// the turn is over by then — with the next turn. Every agent gets it the same way; nothing depends on live `session/steer`.
func (h *Handler) queueApprovalNote(ctx context.Context, convID, tool string, approved bool, note string) error {
	if h.convClient == nil || !inboxEligible(convID) {
		return errors.New("conversation inbox unavailable")
	}
	aCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.AppendQueuedPrompt(aCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Item: &conversationsv1.QueuedPromptItem{
			Kind:        inboxKindNotice,
			Content:     approvalNoteText(tool, approved, note),
			Source:      approvalNoteSource,
			SourceLabel: "审批附言",
		},
	}))
	if err != nil {
		return err
	}
	_, err = h.dispatchIdleInbox(convID, []string{res.Msg.GetItem().GetId()}, false)
	return err
}

// approvalNoteText is what the agent reads (English, like its other notices).
func approvalNoteText(tool string, approved bool, note string) string {
	verb := "rejected"
	if approved {
		verb = "approved"
	}
	what := "your permission request"
	if t := strings.TrimSpace(tool); t != "" {
		what += " (" + t + ")"
	}
	return "The user " + verb + " " + what + " and added a note:\n" + strings.TrimSpace(note)
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
