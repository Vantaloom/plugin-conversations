package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

func relayHandler(t *testing.T, store *fullRelayConvStore) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h, err := NewHandler(t.TempDir(), Options{
		SessionFiles: testSessionFiles(t),
		ConvClient:   conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

type relayEv struct{ kind, title, status, payload string }

func seedRounds(store *fullRelayConvStore, conv string, rounds [][]relayEv) {
	store.mu.Lock()
	defer store.mu.Unlock()
	seq := uint64(0)
	for i, evs := range rounds {
		rid := fmt.Sprintf("r%d", i+1)
		store.rounds[conv] = append(store.rounds[conv], &conversationsv1.RoundSummary{RoundId: rid, RoundIndex: uint32(i)})
		for j, e := range evs {
			seq++
			ev := &conversationsv1.ConversationEventItem{
				Id: fmt.Sprintf("%s-e%d", rid, j), RoundId: rid, Kind: e.kind, Title: e.title,
				Status: e.status, PayloadJson: e.payload, Seq: seq,
			}
			store.events[conv] = append(store.events[conv], ev)
		}
	}
}

func itemTexts(rounds []*acphostv1.CanonicalRound) []string {
	var out []string
	for _, r := range rounds {
		for _, it := range r.GetItems() {
			out = append(out, it.GetKind()+":"+strings.TrimSpace(strings.SplitN(it.GetText(), "\n", 3)[0]))
		}
	}
	return out
}

func TestReplayCutsAtLatestCompaction(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c1", [][]relayEv{
		{{"user", "first task", "", ""}, {"assistant", "first answer", "done", ""}},
		{{"user", "/compact", "", ""}, {"compression", "上下文已压缩", "done", `{"compaction":{"trigger":"manual","summary":"SUMMARY-ONE"}}`}},
		{{"user", "third task", "", ""}, {"assistant", "working", "done", ""},
			{"compression", "上下文已压缩", "done", `{"compaction":{"trigger":"auto","summary":"SUMMARY-TWO"}}`},
			{"assistant", "after auto compaction", "done", ""}},
		{{"user", "fourth task", "", ""}, {"assistant", "fourth answer", "done", ""}},
	})
	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(itemTexts(rounds), " | ")
	want := "user:<compacted_context_summary> | user:third task | assistant:after auto compaction | user:fourth task | assistant:fourth answer"
	if got != want {
		t.Fatalf("replay =\n  %s\nwant\n  %s", got, want)
	}
	if !strings.Contains(rounds[0].GetItems()[0].GetText(), "SUMMARY-TWO") {
		t.Fatalf("latest summary not used: %q", rounds[0].GetItems()[0].GetText())
	}
}

func TestReplayWithoutSummaryOrAfterRollbackKeepsFullHistory(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	// A failed compaction and one without a recorded summary do not cut; rounds before them stay.
	seedRounds(store, "c2", [][]relayEv{
		{{"user", "first task", "", ""}, {"assistant", "first answer", "done", ""}},
		{{"user", "second task", "", ""}, {"compression", "上下文压缩失败", "failed", `{"compaction":{"summary":"NOPE"}}`},
			{"compression", "上下文已压缩", "done", ""}, {"assistant", "second answer", "done", ""}},
	})
	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "c2", "")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(itemTexts(rounds), " | ")
	want := "user:first task | assistant:first answer | user:second task | assistant:second answer"
	if got != want {
		t.Fatalf("replay = %s", got)
	}
}
