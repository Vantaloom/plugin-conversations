package service

import (
	"strings"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

// B1: an agent that reports errors as replies declares the marker in its launch plan (Antigravity: "⚠ "): a turn whose
// reply ends with such a report ends with that error, whatever it did before. What the model itself writes stays a
// reply, and so does everything of an agent without a marker.
func TestDeclaredErrorReplyMarkerEndsTheTurnWithTheError(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	says := func(id, text string) acp.NormalizedUpdate {
		return acp.NormalizedUpdate{UpdateKind: "agent_message_chunk", MessageID: id, Content: &acp.ContentBlock{Type: "text", Text: text}}
	}
	tool := acp.NormalizedUpdate{UpdateKind: "tool_call", ToolCallID: "call_1", Title: "run_command", Status: "completed"}
	const failure = "\n⚠ quota exhausted for today\n"
	for name, tc := range map[string]struct {
		marker  string
		updates []acp.NormalizedUpdate
		failed  bool
		reply   string // part of the reply that stays, "" = none
	}{
		"nothing but the error":      {marker: "⚠ ", updates: []acp.NormalizedUpdate{says("step-2", failure)}, failed: true},
		"after a tool":               {marker: "⚠ ", updates: []acp.NormalizedUpdate{tool, says("step-4", failure)}, failed: true},
		"after half an answer":       {marker: "⚠ ", updates: []acp.NormalizedUpdate{tool, says("step-4", "half an answer"), says("step-5", failure)}, failed: true, reply: "half an answer"},
		"with words of the adapter":  {marker: "⚠ ", updates: []acp.NormalizedUpdate{tool, says("step-4", failure), says("", "\n\nsend a message to go on")}, failed: true},
		"the agent went on":          {marker: "⚠ ", updates: []acp.NormalizedUpdate{says("step-2", failure), says("step-4", "all done")}, reply: "all done"},
		"a warning the model writes": {marker: "⚠ ", updates: []acp.NormalizedUpdate{tool, says("step-4", "done.\n"), says("step-4", "Note:\n⚠ restart it")}, reply: "⚠ restart it"},
		"no marker declared":         {updates: []acp.NormalizedUpdate{says("", "⚠ just a reply")}, reply: "just a reply"},
	} {
		t.Run(name, func(t *testing.T) {
			convID := "c-" + strings.ReplaceAll(name, " ", "-")
			sess := fakeLiveSession(h, convID, false)
			sess.errorReplyMarker = tc.marker
			sess.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}
			for _, u := range tc.updates {
				sess.handleSessionUpdate(u)
			}
			sess.finalizeTurn(1, nil)
			var got string
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				rec.mu.Lock()
				got = ""
				for _, ev := range rec.eventsByConv[convID] {
					got += ev.GetKind() + ":" + ev.GetTitle() + " " + ev.GetDetail() + " | "
				}
				rec.mu.Unlock()
				if strings.Contains(got, "error:") || !tc.failed && strings.Contains(got, "assistant:") {
					break
				}
			}
			failed := strings.Contains(got, "error:") && strings.Contains(got, "quota exhausted for today")
			if failed != tc.failed || strings.Contains(got, "assistant:") != (tc.reply != "") || !strings.Contains(got, tc.reply) {
				t.Fatalf("got %s", got)
			}
		})
	}
}
