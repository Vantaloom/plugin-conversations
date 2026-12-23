package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

func relayHandler(t *testing.T, store *fullRelayConvStore) *Handler {
	t.Helper()
	return relayHandlerWith(t, store, nil)
}

func relayHandlerWith(t *testing.T, store *fullRelayConvStore, adapters map[string]acp_hostv1connect.AcpAdapterServiceClient) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h, err := NewHandler(t.TempDir(), Options{
		SessionFiles: testSessionFiles(t),
		ConvClient:   conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),

		DirectAdapters: adapters,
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
			// Like the host: what a turn does carries its run, the user's /compact runs outside of any.
			if e.kind != "user" && !strings.HasPrefix(evs[0].title, "/compact") {
				ev.RunId = "run-" + rid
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

func compactedBy(trigger, summary string) string {
	return fmt.Sprintf(`{"compaction":{"trigger":%q,"summary":%q}}`, trigger, summary)
}

func replayOf(t *testing.T, h *Handler, conv, exclude string) string {
	t.Helper()
	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), conv, exclude)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(itemTexts(rounds), " | ")
}

// Whatever an agent calls its own reason for compacting, the message it was working on stays with the summary.
func TestReplayKeepsTheTaskOfACompactionMadeWhileWorking(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	for _, trigger := range []string{"auto", "codex", "overflow", "threshold", ""} {
		seedRounds(store, "own-"+trigger, [][]relayEv{
			{{"user", "old task", "", ""}, {"assistant", "old answer", "done", ""}},
			{{"user", "the task", "", ""}, {"thought", "", "done", ""},
				{"compression", "上下文已压缩", "done", compactedBy(trigger, "S")}, {"assistant", "going on", "done", ""}},
		})
		want := "user:<compacted_context_summary> | user:the task | assistant:going on"
		if got := replayOf(t, h, "own-"+trigger, ""); got != want {
			t.Errorf("trigger %q: replay = %s, want %s", trigger, got, want)
		}
	}
	// The user's /compact is not a task to go on with, whatever its trigger is called.
	for _, trigger := range []string{"manual", "codex"} {
		seedRounds(store, "typed-"+trigger, [][]relayEv{
			{{"user", "old task", "", ""}, {"assistant", "old answer", "done", ""}},
			{{"user", "/compact keep the API", "", ""}, {"compression", "上下文已压缩", "done", compactedBy(trigger, "S")}},
		})
		if got := replayOf(t, h, "typed-"+trigger, ""); got != "user:<compacted_context_summary>" {
			t.Errorf("typed /compact with trigger %q: replay = %s", trigger, got)
		}
	}
}

// The round that compacted fails: the compaction still stands, whether the round is retried or the next one starts.
func TestReplayKeepsTheCompactionOfAFailedRound(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c3", [][]relayEv{
		{{"user", "old task", "", ""}, {"assistant", "old answer", "done", ""}},
		{{"user", "the task", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("auto", "S")},
			{"error", "上游模型服务响应异常", "failed", `{"retryable":true,"httpStatus":503}`}},
		{{"user", "dead on arrival", "", ""}, {"error", "请求频率受限", "failed", ""}},
		{{"user", "next", "", ""}},
	})
	if got, want := replayOf(t, h, "c3", "r4"), "user:<compacted_context_summary> | user:the task"; got != want {
		t.Fatalf("replay = %s, want %s", got, want)
	}
}

// A request the agent repeated by itself leaves an error event behind; the round went on and did not fail.
func TestReplayKeepsARoundWhoseRequestWasRepeated(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c4", [][]relayEv{
		{{"user", "stopped while waiting", "", ""}, {"error", "请求频率受限", "retried", ""}},
	})
	if got := replayOf(t, h, "c4", ""); got != "user:stopped while waiting" {
		t.Fatalf("replay = %q", got)
	}
}

// A conversation longer than one page of rounds is read from its end back, and no further than its compaction.
func TestReplayReadsLongConversationsBackToTheCompaction(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	rounds := make([][]relayEv, 450)
	for i := range rounds {
		rounds[i] = []relayEv{{"user", fmt.Sprintf("u%d", i+1), "", ""}, {"assistant", fmt.Sprintf("a%d", i+1), "done", ""}}
	}
	seedRounds(store, "whole", rounds)
	all, _, _, err := h.loadCanonicalRounds(context.Background(), "whole", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 450 || all[0].GetRoundId() != "r1" || all[449].GetRoundId() != "r450" {
		t.Fatalf("replayed %d rounds, %s–%s", len(all), all[0].GetRoundId(), all[len(all)-1].GetRoundId())
	}
	if ids, err := h.listConversationRoundIDs(context.Background(), "whole"); err != nil || len(ids) != 450 || ids[0] != "r1" || ids[449] != "r450" {
		t.Fatalf("listed %d rounds", len(ids))
	}

	rounds[439] = []relayEv{{"user", "u440", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("auto", "S")}}
	seedRounds(store, "folded", rounds)
	store.eventReads = 0
	part, _, _, err := h.loadCanonicalRounds(context.Background(), "folded", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(part) != 11 || part[0].GetRoundId() != "r440" || store.eventReads != 11 {
		t.Fatalf("replayed %d rounds from %s, reading %d", len(part), part[0].GetRoundId(), store.eventReads)
	}
}

// An agent that is told the history in a message gets the summary whole, however much was said since.
func TestSafeHandoffKeepsTheWholeSummary(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	summary := strings.Repeat("s", 5000) + " END-OF-SUMMARY"
	rounds := [][]relayEv{{{"user", "the task", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("auto", summary)}}}
	for i := range 40 {
		rounds = append(rounds, []relayEv{{"user", fmt.Sprintf("u%d", i), "", ""}, {"assistant", strings.Repeat("a", 1500), "done", ""}})
	}
	seedRounds(store, "c", rounds)
	replay, _, _, err := h.loadCanonicalRounds(context.Background(), "c", "")
	if err != nil {
		t.Fatal(err)
	}
	text := buildSafeHandoffFromCanonicalRounds(replay)
	if !strings.HasPrefix(text, compactedSummaryOpen) || strings.Count(text, "END-OF-SUMMARY") != 1 || !strings.Contains(text, "- User: u39") {
		t.Fatalf("handoff (%d bytes) = %.300s", len(text), text)
	}
}

func TestReplayKeepsLinkedNotesAndLatestTaskWithoutRawHistory(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	payload := compactionPayload(map[string]any{"trigger": "codex", "summary": "current work", "earlierSummaries": "earlier artifact"})
	seedRounds(store, "linked", [][]relayEv{
		{{"user", "raw input", "", ""}, {"assistant", "old output", "done", ""}},
		{{"user", "latest task", "", ""}, {"compression", "compact", "done", payload}},
	})
	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "linked", "")
	if err != nil {
		t.Fatal(err)
	}
	text := rounds[0].GetItems()[0].GetText()
	if !strings.Contains(text, "earlier artifact") || !strings.Contains(text, "current work") || strings.Contains(text, "raw input") || len(rounds) != 1 || len(rounds[0].GetItems()) != 2 {
		t.Fatal(text)
	}
}
