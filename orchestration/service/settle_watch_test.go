package service

import (
	"context"
	"strings"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func upsert(c *conversationsv1.ConversationItem) *conversationsv1.WatchConversationsResponse {
	return &conversationsv1.WatchConversationsResponse{
		Kind: conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT, ConversationId: c.GetId(), Conversation: c,
	}
}

func lastRound(f *fixture, conv string, interrupted, hasError bool, reply string) {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	f.store.rounds[conv] = append(f.store.rounds[conv], &conversationsv1.RoundSummary{
		RoundId: "r-last", Interrupted: interrupted, HasError: hasError, EndedAtUnixMs: time.Now().UnixMilli(),
		FinalReply: &conversationsv1.ConversationEventItem{Kind: "assistant", Title: reply},
	})
}

// N1 / N12: a working target that finishes its turn → one notice, consumed; a later settle sends nothing.
func TestNotifyOnceWhenAWorkingSessionFinishes(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-b", "乙"))
	f.store.put(session("conv-a", "甲"))
	f.store.setState("conv-a", true, false)
	f.waker.delivery["conv-a"] = "next_step"
	if text, isErr := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"做完告诉我","notify_on_response":true}`); isErr || !strings.Contains(text, "Subscribed") {
		t.Fatalf("send: %v %q", isErr, text)
	}
	lastRound(f, "conv-a", false, false, "全部完成，测试通过")
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", false, false)))
	n := f.nextNotice(t, "conv-b")
	if n.GetSourceLabel() != "会话「甲」停下了" {
		t.Fatalf("label = %q", n.GetSourceLabel())
	}
	for _, s := range []string{`<session-notice from="conv-a" title="甲" state="finished">`, "finished its turn", "<last-reply>全部完成，测试通过</last-reply>", `vantaloom_session_events (session_id: "conv-a")`, "not a message from a person"} {
		if !strings.Contains(n.GetText(), s) {
			t.Fatalf("notice lacks %q:\n%s", s, n.GetText())
		}
	}
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", true, false)))
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", false, false)))
	f.noNotice(t, "conv-b", 100*time.Millisecond)
}

// N6 / N7: subscribing to an idle session needs a message that wakes it; the woken turn's end is reported.
func TestNotifyAfterTheTurnAMessageStarted(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-b", "乙"))
	f.store.put(session("conv-a", "甲"))
	if text, _ := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`); !strings.Contains(text, "Not subscribed") {
		t.Fatalf("pure subscription to an idle session: %q", text)
	}
	if text, isErr := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","message":"开工","notify_on_response":true}`); isErr || !strings.HasPrefix(text, "delivery: woke") {
		t.Fatalf("send: %v %q", isErr, text)
	}
	// The stream may miss the running phase entirely: the turn end alone is enough after a "woke" delivery.
	lastRound(f, "conv-a", false, true, "")
	f.h.OnDirectoryDelta(upsert(f.store.get("conv-a")))
	if n := f.nextNotice(t, "conv-b"); !strings.Contains(n.GetText(), "ended with an error") {
		t.Fatalf("failed turn notice:\n%s", n.GetText())
	}
}

// N5: the host starts the next turn right away from the inbox → no notice until that turn really ends.
func TestNoNoticeWhenTheNextTurnStartsAtOnce(t *testing.T) {
	f := newFixture(t, "")
	f.h.settle.confirmDelay = 80 * time.Millisecond
	f.store.put(session("conv-b", "乙"))
	f.store.put(session("conv-a", "甲"))
	f.store.setState("conv-a", true, false)
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", false, false)))
	f.store.setState("conv-a", true, false) // the next turn started before the confirmation
	f.noNotice(t, "conv-b", 200*time.Millisecond)
	lastRound(f, "conv-a", true, false, "")
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", false, false)))
	if n := f.nextNotice(t, "conv-b"); !strings.Contains(n.GetText(), "stopped by its user") {
		t.Fatalf("stopped notice:\n%s", n.GetText())
	}
}

// N4 / N9: getting blocked on its user is a settle; a block already there when subscribing is not.
func TestNotifyWhenBlockedOnItsUser(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-b", "乙"))
	f.store.put(session("conv-a", "甲"))
	f.store.setState("conv-a", true, true) // already waiting for an approval
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	f.h.OnDirectoryDelta(upsert(f.store.get("conv-a")))
	f.noNotice(t, "conv-b", 60*time.Millisecond)
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", true, false))) // approved, works on
	f.h.OnDirectoryDelta(upsert(f.store.setState("conv-a", true, true)))  // asks again
	n := f.nextNotice(t, "conv-b")
	if n.GetSourceLabel() != "会话「甲」在等它的用户" || !strings.Contains(n.GetText(), "do not decide for them") {
		t.Fatalf("blocked notice %q:\n%s", n.GetSourceLabel(), n.GetText())
	}
	if f.h.settle.has("conv-b", "conv-a") {
		t.Fatal("the subscription must be consumed")
	}
}

// N10 / N13 / N11: deletion of the target notifies; deletion of the subscriber drops; 24 h expire.
func TestDeletedTargetSubscriberAndExpiry(t *testing.T) {
	f := newFixture(t, "")
	for _, id := range []string{"conv-a", "conv-b", "conv-c"} {
		f.store.put(session(id, id))
		f.store.setState(id, true, false)
	}
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	f.call(t, "conv-c", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	f.store.remove("conv-c")
	f.h.OnDirectoryDelta(&conversationsv1.WatchConversationsResponse{Kind: conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE, ConversationId: "conv-c"})
	if f.h.settle.has("conv-c", "conv-a") {
		t.Fatal("a deleted subscriber's subscriptions must be dropped")
	}
	f.store.remove("conv-a")
	f.h.OnDirectoryDelta(&conversationsv1.WatchConversationsResponse{Kind: conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE, ConversationId: "conv-a"})
	if n := f.nextNotice(t, "conv-b"); !strings.Contains(n.GetText(), "was deleted") || n.GetSourceLabel() != "会话「conv-a」已删除" {
		t.Fatalf("deleted notice %q:\n%s", n.GetSourceLabel(), n.GetText())
	}

	f.store.put(session("conv-d", "丁"))
	f.store.setState("conv-d", true, false)
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-d","notify_on_response":true}`)
	f.h.settle.now = func() time.Time { return time.Now().Add(subscriptionLifetime + time.Minute) }
	f.h.settle.reconcile(context.Background())
	if n := f.nextNotice(t, "conv-b"); !strings.Contains(n.GetText(), "expired") {
		t.Fatalf("expired notice:\n%s", n.GetText())
	}
}

// D7 / C12: subscriptions survive a restart; one whose target is not working any more becomes an inbox note without
// a wake-up; a working target keeps being watched.
func TestSubscriptionsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, dir)
	for _, id := range []string{"conv-a", "conv-b", "conv-w"} {
		f.store.put(session(id, id))
		f.store.setState(id, true, false)
	}
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-w","notify_on_response":true}`)

	h2, err := NewHandler(f.store, f.waker, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !h2.settle.has("conv-b", "conv-a") || !h2.settle.has("conv-b", "conv-w") {
		t.Fatal("subscriptions were not restored")
	}
	f.store.setState("conv-a", false, false) // its run did not survive the restart
	h2.settle.resumeAfterStart(context.Background())
	if len(f.waker.callsTo("conv-b", sourceSessionNotice)) != 0 {
		t.Fatal("nothing may be woken after a restart")
	}
	f.store.mu.Lock()
	appended := f.store.appended
	f.store.mu.Unlock()
	if len(appended) != 1 || appended[0].GetConversationId() != "conv-b" || !strings.Contains(appended[0].GetItem().GetContent(), "restarted") {
		t.Fatalf("restart note: %+v", appended)
	}
	if h2.settle.has("conv-b", "conv-a") || !h2.settle.has("conv-b", "conv-w") {
		t.Fatal("the cut-off subscription must be settled, the working one kept")
	}
}

func TestHeldMailDoesNotPromiseAReply(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-b", "乙"))
	f.store.put(session("conv-a", "甲"))
	f.waker.delivery["conv-a"] = "held"
	text, isErr := f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true,"message":"开工"}`)
	if isErr || !strings.Contains(text, "Not subscribed") || f.h.settle.has("conv-b", "conv-a") {
		t.Fatalf("waiting on a held message: %s", text)
	}
}

func TestRollbackDoesNotReportAnOlderReply(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-b", "乙"))
	a := session("conv-a", "甲")
	a.RoundCount = 2
	f.store.put(a)
	f.store.setState("conv-a", true, false)
	f.call(t, "conv-b", "vantaloom_session_send", `{"session_id":"conv-a","notify_on_response":true}`)
	lastRound(f, "conv-a", false, false, "旧回复")
	after := f.store.get("conv-a").CloneVT()
	after.Running = false
	after.RoundCount = 1
	f.store.put(after)
	f.h.OnDirectoryDelta(upsert(after))
	n := f.nextNotice(t, "conv-b")
	if !strings.Contains(n.GetText(), "stopped") || strings.Contains(n.GetText(), "旧回复") || f.h.settle.has("conv-b", "conv-a") {
		t.Fatalf("stale reply after rollback: %s", n.GetText())
	}
}
