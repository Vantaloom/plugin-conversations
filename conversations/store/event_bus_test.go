package store

import (
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// A directory-only subscriber (a backend plugin watching conversation state) gets header / inbox deltas but none of
// the event-level stream of any conversation.
func TestDirectoryOnlySubscriberSkipsEventDeltas(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	dirOnly := eng.Subscribe("", true)
	defer eng.Unsubscribe(dirOnly)
	all := eng.Subscribe("", false)
	defer eng.Unsubscribe(all)

	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "c1", Text: "hello"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	running := true
	if _, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c1", Running: &running}); err != nil {
		t.Fatalf("UpdateConversation: %v", err)
	}

	drain := func(s *Subscriber) (events, upserts int) {
		for {
			select {
			case msg := <-s.Chan():
				switch msg.GetKind() {
				case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_APPEND,
					conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_PATCH,
					conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_EVENT_REMOVE:
					events++
				case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT:
					upserts++
				}
			default:
				return events, upserts
			}
		}
	}
	if ev, up := drain(dirOnly); ev != 0 || up == 0 {
		t.Fatalf("directory-only subscriber: %d event deltas (want 0), %d upserts (want > 0)", ev, up)
	}
	if ev, _ := drain(all); ev == 0 {
		t.Fatal("a normal subscriber without an active conversation still gets event deltas")
	}
}
