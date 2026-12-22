package store

import (
	"fmt"
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestUnsealedRoundInlineMidEventsCappedAt120(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "c-inline-cap",
		Title:          "Unsealed cap",
	}); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, _, err := eng.AppendEvent(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "c-inline-cap",
		Event: &conversationsv1.ConversationEventItem{
			Id: "u-1", RoundId: "u-1", Kind: "user", Title: "start", CreatedAtUnixMs: 1_000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Append 180 mid-round tool events without sealing the round (no final assistant event).
	for i := 1; i <= 180; i++ {
		if _, _, err := eng.AppendEvent(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "c-inline-cap",
			Event: &conversationsv1.ConversationEventItem{
				Id: fmt.Sprintf("t-%03d", i), RoundId: "u-1", Kind: "tool",
				Title: fmt.Sprintf("tool %d", i), Status: "done", CreatedAtUnixMs: int64(1_000 + i),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	rounds, _, _, _, err := eng.ListRounds(&conversationsv1.ListRoundsRequest{ConversationId: "c-inline-cap"})
	if err != nil || len(rounds) != 1 {
		t.Fatalf("ListRounds = %d rounds, err=%v", len(rounds), err)
	}
	mid := rounds[0].GetInlineEvents()
	if len(mid) != 120 {
		t.Fatalf("expected 120 inline mid events, got %d", len(mid))
	}
	if mid[0].GetId() != "t-061" || mid[len(mid)-1].GetId() != "t-180" {
		t.Fatalf("expected tail window [t-061 .. t-180], got [%s .. %s]", mid[0].GetId(), mid[len(mid)-1].GetId())
	}
	// Full round events must still be preserved intact on disk via GetRoundEvents.
	allEvs, _, err := eng.GetRoundEvents(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "c-inline-cap",
		RoundId:        "u-1",
	})
	if err != nil {
		t.Fatalf("GetRoundEvents: %v", err)
	}
	if len(allEvs) != 180 {
		t.Fatalf("expected all 180 mid events intact via GetRoundEvents, got %d", len(allEvs))
	}
}
