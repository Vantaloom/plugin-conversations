package service

import (
	"context"
	"slices"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Scheduled sends survive a restart of acp-host: when it starts, a send that fell due meanwhile goes right away and
// one still waiting gets its timer back.
func TestScheduledSendsAreReArmedAfterARestart(t *testing.T) {
	now := time.Now()
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-due", Kind: inboxKindScheduled, Content: "run the tests",
			Trigger: &conversationsv1.SendTrigger{Kind: "delay", Anchor: "set", DelayMs: 60_000, ArmedAtUnixMs: now.Add(-2 * time.Minute).UnixMilli()}},
		{Id: "q-later", Kind: inboxKindScheduled, Content: "check the deploy",
			Trigger: &conversationsv1.SendTrigger{Kind: "delay", Anchor: "set", DelayMs: 3_600_000, ArmedAtUnixMs: now.UnixMilli()}},
		{Id: "q-none", Kind: inboxKindScheduled, Content: "no condition, never sent"},
	}}
	h := inboxHandler(t, store)

	if err := h.RearmInboxAfterRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(store.takeLog()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	takes := store.takeLog()
	if len(takes) == 0 || !slices.Equal(takes[0], []string{"q-due"}) {
		t.Fatalf("the send that fell due while acp-host was down must go now; takes = %v", takes)
	}
	h.inbox.mu.Lock()
	_, armed := h.inbox.timers["c1"]["q-later"]
	_, never := h.inbox.timers["c1"]["q-none"]
	h.inbox.mu.Unlock()
	if !armed || never {
		t.Fatalf("timers after the restart: later armed=%v, no-condition armed=%v", armed, never)
	}
}
