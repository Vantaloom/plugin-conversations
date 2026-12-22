package service

import (
	"encoding/json"
	"strings"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Rebuilding an agent's context after it compacted. A respawned agent (rollback, switching agent or settings, backend
// restart) gets its context back from the conversation; it must get what the agent had, not the full history it
// had already folded away. So the replay cuts at the latest completed compaction that left a summary: everything
// before it becomes that summary, everything after it is replayed as is. An automatic compaction happens in the
// middle of a turn, so that turn's user message (the task being worked on) stays in front of the summary, as the
// agent itself keeps it. Rolling back to before a compaction removes its event, and the full history comes back.
// Compactions without a recorded summary (older events, agents that do not report one) do not cut.

const compactedSummaryOpen = "<compacted_context_summary>"

// compactionCut reports the summary and trigger of a compaction event that should cut the replay.
func compactionCut(ev *conversationsv1.ConversationEventItem) (summary, trigger string, ok bool) {
	if ev.GetKind() != "compression" || ev.GetStatus() != "done" {
		return "", "", false
	}
	var payload struct {
		Compaction struct {
			Summary string `json:"summary"`
			Trigger string `json:"trigger"`
		} `json:"compaction"`
	}
	if json.Unmarshal([]byte(ev.GetPayloadJson()), &payload) != nil {
		return "", "", false
	}
	summary = strings.TrimSpace(payload.Compaction.Summary)
	if summary == "" {
		return "", "", false
	}
	return summary, payload.Compaction.Trigger, true
}

// compactedRoundItems is what the round holding a compaction starts over with.
func compactedRoundItems(summary, trigger string, leadUser *acphostv1.CanonicalTurnItem) []*acphostv1.CanonicalTurnItem {
	if !strings.HasPrefix(summary, compactedSummaryOpen) {
		summary = compactedSummaryOpen + "\n" + summary + "\n</compacted_context_summary>"
	}
	items := []*acphostv1.CanonicalTurnItem{{Kind: "user", Text: summary}}
	if trigger == "auto" && leadUser != nil {
		items = append(items, leadUser)
	}
	return items
}
