package service

import (
	"strings"
	"testing"
	"time"
)

// B1: an agent that reports errors as replies declares the marker in its launch plan (Antigravity: "⚠ "); a turn
// whose reply is only "<marker><message>" ends with that error, and an agent without a marker is left alone.
func TestDeclaredErrorReplyMarkerEndsTheTurnWithTheError(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	run := func(convID, marker, reply string) string {
		t.Helper()
		sess := fakeLiveSession(h, convID, false)
		sess.errorReplyMarker = marker
		sess.mu.Lock()
		sess.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}
		sess.activeTurn.replyBuf.WriteString(reply)
		sess.activeTurn.replyDirty = true
		sess.mu.Unlock()
		sess.finalizeTurn(1, nil)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			rec.mu.Lock()
			var text []string
			for _, ev := range rec.eventsByConv[convID] {
				text = append(text, ev.GetKind()+":"+ev.GetTitle()+" "+ev.GetDetail())
			}
			rec.mu.Unlock()
			if joined := strings.Join(text, " | "); joined != "" {
				return joined
			}
			time.Sleep(20 * time.Millisecond)
		}
		return ""
	}
	if got := run("c-agy", "⚠ ", "⚠ quota exhausted for today"); !strings.Contains(got, "quota exhausted for today") || strings.Contains(got, "assistant:") {
		t.Fatalf("declared marker: %s", got)
	}
	if got := run("c-plain", "", "⚠ just a reply"); strings.Contains(got, "error:") {
		t.Fatalf("no marker declared: the reply stays a reply, got %s", got)
	}
}
