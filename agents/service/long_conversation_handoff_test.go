package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func longConversation(t *testing.T, rounds [][]relayEv) (*Handler, *fullRelayConvStore) {
	t.Helper()
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	volume := 0
	for _, evs := range rounds {
		for _, e := range evs {
			volume += len(e.title)
		}
	}
	store.convs["long"] = &conversationsv1.ConversationItem{Id: "long", RoundCount: uint32(len(rounds)), TotalVolume: uint64(volume)}
	seedRounds(store, "long", rounds)
	return h, store
}

func launchHistoryOf(t *testing.T, h *Handler, exclude string) ([]*acphostv1.CanonicalRound, string, int) {
	t.Helper()
	prior, envelope, err := h.resolveLaunchHistory(context.Background(), "long", exclude, "vantaloom", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if err != nil {
		t.Fatal(err)
	}
	size := len(envelope)
	for _, r := range prior {
		size += replaySize(r.GetItems())
	}
	return prior, envelope, size
}

// A long conversation that compacted comes back from its compaction on, as the agent had it, not as a bare link.
func TestLongConversationRestartsFromItsCompaction(t *testing.T) {
	big := strings.Repeat("x", 32*1024)
	var rounds [][]relayEv
	for i := 1; i <= 260; i++ {
		rounds = append(rounds, []relayEv{{"user", fmt.Sprintf("u%d", i), "", ""}, {"assistant", big, "done", ""}})
	}
	rounds[255] = []relayEv{{"user", "u256", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("auto", "WHERE WE ARE")}, {"assistant", "a256", "done", ""}}
	h, _ := longConversation(t, rounds)
	prior, envelope, _ := launchHistoryOf(t, h, "r260")
	if envelope != "" || len(prior) != 4 {
		t.Fatalf("got %d rounds, envelope:\n%s", len(prior), envelope)
	}
	if got, want := strings.Join(itemTexts(prior[:1]), " | "), "user:<compacted_context_summary> | user:u256 | assistant:a256"; got != want {
		t.Fatalf("starts with %s, want %s", got, want)
	}
}

// Too long even since the compaction: the summary and the newest rounds go with the link to the rest.
func TestTooLongSinceTheCompactionKeepsSummaryAndRecentRounds(t *testing.T) {
	big := strings.Repeat("x", 40*1024)
	var rounds [][]relayEv
	for i := 1; i <= 300; i++ {
		rounds = append(rounds, []relayEv{{"user", fmt.Sprintf("u%d", i), "", ""}, {"assistant", big, "done", ""}})
	}
	rounds[9] = []relayEv{{"user", "u10", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("auto", "OLDER SUMMARY")}}
	rounds[49] = []relayEv{{"user", "u50", "", ""}, {"compression", "上下文已压缩", "done", compactedBy("codex", "WHERE WE ARE")}}
	h, _ := longConversation(t, rounds)
	prior, envelope, size := launchHistoryOf(t, h, "r300")
	if len(prior) != 4 || !isCompactedSummary(prior[0].GetItems()[0]) || !strings.Contains(prior[0].GetItems()[0].GetText(), "WHERE WE ARE") {
		t.Fatalf("got %d rounds: %.300v", len(prior), itemTexts(prior))
	}
	if prior[1].GetRoundId() != "r297" || prior[3].GetRoundId() != "r299" {
		t.Fatalf("recent rounds are %s–%s", prior[1].GetRoundId(), prior[3].GetRoundId())
	}
	for _, want := range []string{"rounds #1–#296", "(round_id=r296)", "the summary of your last context compaction and the most recent rounds", "vantaloom_session_events"} {
		if !strings.Contains(envelope, want) {
			t.Errorf("envelope misses %q:\n%s", want, envelope)
		}
	}
	if size > recentReplayBytes+4096 {
		t.Fatalf("handed over %d bytes", size)
	}
}

// One enormous unfinished round: the message it works on stays, with the end of what was done for it.
func TestLongLastRoundKeepsItsTask(t *testing.T) {
	big := strings.Repeat("x", 100*1024)
	round := []relayEv{{"user", "the task", "", ""}}
	for i := 1; i <= 60; i++ {
		round = append(round, relayEv{"assistant", fmt.Sprintf("step%d\n%s", i, big), "done", ""})
	}
	rounds := [][]relayEv{{{"user", "old", "", ""}, {"assistant", "old answer", "done", ""}}, round, {{"user", "next", "", ""}}}
	h, _ := longConversation(t, rounds)
	prior, envelope, size := launchHistoryOf(t, h, "r3")
	if got, want := strings.Join(itemTexts(prior), " | "), "user:the task | assistant:step60"; got != want {
		t.Fatalf("handed over %.200s, want %s", got, want)
	}
	if !strings.Contains(envelope, "rounds #1–#1)") || size > recentReplayBytes+4096 {
		t.Fatalf("%d bytes, envelope:\n%s", size, envelope)
	}
}

// Failed rounds are not replayed; that must not be read as a conversation too long to replay, or the other way round.
func TestRecentRoundsSkipFailedOnes(t *testing.T) {
	var rounds [][]relayEv
	for i := 1; i <= 150; i++ {
		rounds = append(rounds,
			[]relayEv{{"user", fmt.Sprintf("u%d", i), "", ""}, {"assistant", "a", "done", ""}},
			[]relayEv{{"user", fmt.Sprintf("dead%d", i), "", ""}, {"error", "请求频率受限", "failed", ""}})
	}
	h, _ := longConversation(t, rounds)
	prior, envelope, _ := launchHistoryOf(t, h, "")
	if len(prior) != 150 || envelope != "" {
		t.Fatalf("got %d rounds, envelope:\n%s", len(prior), envelope)
	}
}
