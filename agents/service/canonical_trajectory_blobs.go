package service

import (
	"context"
	"encoding/json"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/harness"
)

func (h *Handler) readBlobString(ctx context.Context, convID, blobID string) (string, error) {
	if blobID == "" || h.convClient == nil {
		return "", nil
	}
	zero := uint64(0)
	res, err := h.convClient.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
		BlobId:         blobID,
		AfterOffset:    &zero,
		MaxBytes:       maxBlobReadBytes,
	}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeUnimplemented {
			return "", nil
		}
		return "", err
	}
	if res.Msg.GetText() != "" {
		return res.Msg.GetText(), nil
	}
	return string(res.Msg.GetData()), nil
}

func (h *Handler) resolveEventDetailText(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem) (string, error) {
	if ev.GetDetailBlob() != nil && ev.GetDetailBlob().GetBlobId() != "" {
		full, err := h.readBlobString(ctx, convID, ev.GetDetailBlob().GetBlobId())
		if err != nil {
			return "", err
		}
		if full != "" {
			return full, nil
		}
	}
	return ev.GetDetail(), nil
}

func (h *Handler) resolveEventFullText(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem, preferTitle bool) (string, error) {
	det, err := h.resolveEventDetailText(ctx, convID, ev)
	if err != nil {
		return "", err
	}
	if preferTitle {
		if strings.TrimSpace(ev.GetTitle()) != "" {
			if len(det) > len(ev.GetTitle()) {
				return det, nil
			}
			return ev.GetTitle(), nil
		}
	}
	if det != "" {
		return det, nil
	}
	return ev.GetTitle(), nil
}

func (h *Handler) resolveEventRawInputJSON(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem) (string, error) {
	if ev.GetRawInputBlob() != nil && ev.GetRawInputBlob().GetBlobId() != "" {
		raw, err := h.readBlobString(ctx, convID, ev.GetRawInputBlob().GetBlobId())
		if err != nil {
			return "", err
		}
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return trimmed, nil
		}
	}
	if pj := strings.TrimSpace(ev.GetPayloadJson()); pj != "" {
		var parsed struct {
			ToolDiagnostics struct {
				RawInput string `json:"rawInput"`
			} `json:"toolDiagnostics"`
			ToolMeta struct {
				CanonicalArgs string `json:"canonicalArgs"`
			} `json:"toolMeta"`
		}
		if json.Unmarshal([]byte(pj), &parsed) == nil {
			if strings.TrimSpace(parsed.ToolDiagnostics.RawInput) != "" {
				return strings.TrimSpace(parsed.ToolDiagnostics.RawInput), nil
			}
			if strings.TrimSpace(parsed.ToolMeta.CanonicalArgs) != "" {
				return strings.TrimSpace(parsed.ToolMeta.CanonicalArgs), nil
			}
		}
	}
	return "{}", nil
}

func (h *Handler) resolveEventRawOutputText(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem) (string, error) {
	if ev.GetRawOutputBlob() != nil && ev.GetRawOutputBlob().GetBlobId() != "" {
		raw, err := h.readBlobString(ctx, convID, ev.GetRawOutputBlob().GetBlobId())
		if err != nil {
			return "", err
		}
		if raw != "" {
			return raw, nil
		}
	}
	return h.resolveEventDetailText(ctx, convID, ev)
}

func isAssimilatedToolFlowEvent(ev *conversationsv1.ConversationEventItem) bool {
	switch ev.GetKind() {
	case "read", "search", "change", "tool", "plan",
		"browser", "agent", "subagent", "memory", "skill",
		"process", "mcp-install":
		return true
	case "question", "plan-question":
		// Elicitation cards are persisted beside the actual tool. Their
		// localized titles and event IDs are not model tool calls.
		_, name, _, _ := parseStoredToolMeta(ev)
		return name != ""
	case "user", "nudge", "system-note", "compression", "thought", "assistant", "done", "error", "permission":
		return false
	default:
		if strings.TrimSpace(ev.GetPayloadJson()) == "" {
			return false
		}
		var parsed struct {
			ToolMeta struct {
				CallID   string `json:"callId"`
				ToolName string `json:"toolName"`
			} `json:"toolMeta"`
		}
		if json.Unmarshal([]byte(ev.GetPayloadJson()), &parsed) != nil {
			return false
		}
		return strings.TrimSpace(parsed.ToolMeta.ToolName) != "" || strings.TrimSpace(parsed.ToolMeta.CallID) != ""
	}
}

func parseStoredToolMeta(ev *conversationsv1.ConversationEventItem) (callID, toolName, acpKind, trackMode string) {
	if pj := strings.TrimSpace(ev.GetPayloadJson()); pj != "" {
		var parsed struct {
			ToolMeta struct {
				CallID    string `json:"callId"`
				ToolName  string `json:"toolName"`
				ACPKind   string `json:"acpKind"`
				TrackMode string `json:"trackMode"`
			} `json:"toolMeta"`
		}
		if json.Unmarshal([]byte(pj), &parsed) == nil {
			callID = strings.TrimSpace(parsed.ToolMeta.CallID)
			toolName = strings.TrimSpace(parsed.ToolMeta.ToolName)
			acpKind = strings.TrimSpace(parsed.ToolMeta.ACPKind)
			trackMode = strings.TrimSpace(parsed.ToolMeta.TrackMode)
		}
	}
	if callID == "" && ev.GetKind() != "plan" {
		callID = ev.GetId()
	}
	if acpKind == "" {
		switch ev.GetKind() {
		case "read", "skill":
			acpKind = "read"
		case "search":
			acpKind = "search"
		case "change", "memory":
			acpKind = "edit"
		case "plan", "plan-question", "question":
			acpKind = "think"
		case "browser":
			acpKind = "fetch"
		case "agent", "subagent":
			acpKind = "other"
		default:
			acpKind = "execute"
		}
	}
	if toolName == "" && ev.GetKind() != "plan" && ev.GetKind() != "question" && ev.GetKind() != "plan-question" {
		toolName = inferToolNameFromKindAndTitle(acpKind, ev.GetTitle())
	}
	return callID, toolName, acpKind, trackMode
}

func inferToolNameFromKindAndTitle(acpKind, title string) string {
	switch acpKind {
	case "read":
		return "vantaloom_read_file"
	case "search":
		if strings.HasPrefix(strings.ToLower(title), "glob ") {
			return "vantaloom_glob"
		}
		return "vantaloom_grep"
	case "edit", "delete", "move":
		if strings.HasPrefix(strings.ToLower(title), "write ") {
			return "vantaloom_write_file"
		}
		return "vantaloom_edit_file"
	case "execute":
		return "vantaloom_exec"
	default:
		if strings.TrimSpace(title) != "" && !strings.Contains(strings.TrimSpace(title), " ") {
			return strings.TrimSpace(title)
		}
		return "tool"
	}
}

// buildSafeHandoffFromCanonicalRounds words the history for an agent that is told it in a message. The digest keeps the
// newest turns and clips every text in them; a compaction summary is all that is left of what it stands for, so it goes
// in front, whole.
func buildSafeHandoffFromCanonicalRounds(rounds []*acphostv1.CanonicalRound) string {
	if len(rounds) == 0 {
		return ""
	}
	summary := ""
	if items := rounds[0].GetItems(); len(items) > 0 && isCompactedSummary(items[0]) {
		summary = items[0].GetText()
		first := rounds[0].CloneVT()
		first.Items = first.Items[1:]
		rounds = append([]*acphostv1.CanonicalRound{first}, rounds[1:]...)
	}
	hRounds := make([]harness.HandoffRound, 0, len(rounds))
	for _, r := range rounds {
		if r == nil || len(r.GetItems()) == 0 {
			continue
		}
		hr := harness.HandoffRound{
			SourceRuntime: r.GetSourceRuntimeId(),
			SourceTrack:   trackModeLabel(r.GetSourceTrackMode()),
			Items:         make([]harness.HandoffItem, 0, len(r.GetItems())),
		}
		for _, it := range r.GetItems() {
			if it == nil {
				continue
			}
			hr.Items = append(hr.Items, harness.HandoffItem{
				Kind:       it.GetKind(),
				Text:       it.GetText(),
				ToolName:   it.GetToolName(),
				ArgsJSON:   it.GetArgumentsJson(),
				OutputText: it.GetOutputText(),
				IsError:    it.GetIsError(),
			})
		}
		hRounds = append(hRounds, hr)
	}
	return strings.TrimSpace(summary + "\n\n" + harness.RenderSafeHandoffPreamble(hRounds, 24*1024))
}
