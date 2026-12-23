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
// before it becomes that summary, everything after it is replayed as is. An agent that compacts by itself does it in
// the middle of a turn, so that turn's user message (the task being worked on) stays with the summary, as the
// agent itself keeps it. Rolling back to before a compaction removes its event, and the full history comes back.
// Compactions without a recorded summary (older events, agents that do not report one) do not cut.

const compactedSummaryOpen = "<compacted_context_summary>"

// contextCut is a compaction the replay starts over from.
type contextCut struct {
	summary string
	midTurn bool // the agent was working on the round's message
}

// compactionCut reports the cut a compaction event makes in the replay.
func compactionCut(ev *conversationsv1.ConversationEventItem) (contextCut, bool) {
	if ev.GetKind() != "compression" || ev.GetStatus() != "done" {
		return contextCut{}, false
	}
	var payload struct {
		Compaction struct {
			Summary string `json:"summary"`
			Trigger string `json:"trigger"`
			Earlier string `json:"earlierSummaries"`
		} `json:"compaction"`
	}
	if json.Unmarshal([]byte(ev.GetPayloadJson()), &payload) != nil {
		return contextCut{}, false
	}
	summary := strings.TrimSpace(payload.Compaction.Summary)
	if summary == "" {
		return contextCut{}, false
	}
	// Every agent names its own reasons ("auto", "overflow", its own name…), so it is the run the event belongs to
	// that tells: only a compaction made while a turn ran has one; the user's /compact runs outside of any.
	trigger := payload.Compaction.Trigger
	if old := strings.TrimSpace(payload.Compaction.Earlier); trigger != "manual" && old != "" && len(old) <= 4096 && !strings.Contains(summary, old) {
		summary = "Earlier notes for reference only. The latest summary supersedes them.\n" + old + "\n\nLatest summary\n" + summary
	}
	midTurn := trigger == "auto" || (trigger != "manual" && strings.TrimSpace(ev.GetRunId()) != "")
	return contextCut{summary: summary, midTurn: midTurn}, true
}

// compactedRoundItems is what the round holding a compaction starts over with.
func compactedRoundItems(cut contextCut, task *acphostv1.CanonicalTurnItem) []*acphostv1.CanonicalTurnItem {
	items := []*acphostv1.CanonicalTurnItem{compactedSummaryItem(cut.summary)}
	if cut.midTurn && task != nil && !isCompactCommand(task.GetText()) {
		items = append(items, task)
	}
	return items
}

func compactedSummaryItem(summary string) *acphostv1.CanonicalTurnItem {
	if !strings.HasPrefix(summary, compactedSummaryOpen) {
		summary = compactedSummaryOpen + "\n" + summary + "\n</compacted_context_summary>"
	}
	return &acphostv1.CanonicalTurnItem{Kind: "user", Text: summary}
}

func isCompactedSummary(item *acphostv1.CanonicalTurnItem) bool {
	return item.GetKind() == "user" && strings.HasPrefix(item.GetText(), compactedSummaryOpen)
}

// isCompactCommand: the message is the agent's own /compact command, not a task.
func isCompactCommand(text string) bool {
	words := strings.Fields(text)
	return len(words) > 0 && words[0] == "/compact"
}
