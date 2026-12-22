package service

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// An agent that took an interjection but could not give it to its model returns the take: the "read" rows go, the
// items are unread in the inbox again, and nothing more is handed to that turn (they go with the next one).
func TestReturnedTakeGoesBackUnread(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q1", Kind: inboxKindInterjection, Content: "reply GRAPE"},
	}}
	h := inboxHandler(t, store)
	sess := fakeLiveSession(h, "c1", true)
	sess.activeTurn.roundID = "r1"
	ctx := context.Background()

	raw, _ := json.Marshal(acp.InboxTakeParams{SessionID: "s1", Moment: "step"})
	out, err := sess.handleInboxTake(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	took := out.(acp.InboxTakeResult)
	if took.Count != 1 || took.TakeID == "" {
		t.Fatalf("take = %+v", took)
	}
	if len(store.queuedSnapshot()) != 0 {
		t.Fatal("the take must have emptied the inbox")
	}

	raw, _ = json.Marshal(acp.InboxReturnParams{SessionID: "s1", TakeID: took.TakeID, Reason: "turn/steer: no active turn"})
	if _, err := sess.handleInboxReturn(ctx, raw); err != nil {
		t.Fatal(err)
	}
	back := store.queuedSnapshot()
	if len(back) != 1 || back[0].GetKind() != inboxKindInterjection || back[0].GetContent() != "reply GRAPE" {
		t.Fatalf("inbox after the return = %v", back)
	}
	store.mu.Lock()
	removed := slices.Clone(store.removed)
	store.mu.Unlock()
	if !slices.Equal(removed, []string{"ev-q1"}) {
		t.Fatalf("the row that showed it read must go, removed = %v", removed)
	}

	// The rest of this turn gets nothing: the returned item waits for the next turn.
	raw, _ = json.Marshal(acp.InboxTakeParams{SessionID: "s1", Moment: "step"})
	out, err = sess.handleInboxTake(ctx, raw)
	if err != nil || out.(acp.InboxTakeResult).Count != 0 {
		t.Fatalf("take after a return = %+v, %v", out, err)
	}
	if len(store.queuedSnapshot()) != 1 {
		t.Fatal("the returned item must stay in the inbox until the next turn")
	}

	raw, _ = json.Marshal(acp.InboxReturnParams{SessionID: "s1", TakeID: took.TakeID})
	if _, err := sess.handleInboxReturn(ctx, raw); err == nil {
		t.Fatal("a take can be returned once")
	}
}
