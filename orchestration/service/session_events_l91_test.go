package service

import (
	"fmt"
	"strings"
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestSessionEventsTailOverviewRangeFoldAndEventPagination(t *testing.T) {
	f := newFixture(t, "")
	fork := session("conv-fork", "接手审计任务")
	fork.Runtime = "vantaloom"
	fork.RuntimeName = "Vantaloom Agent"
	fork.RoundCount = 6
	fork.ForkSpecJson = `{"sourceConversationId":"conv-src","sourceRuntime":"claude-code","sourceRuntimeName":"Claude Code","forkedRoundCount":4,"retainContext":true}`
	f.store.put(fork)

	bigOut := "HEAD-MARKER\n" +
		strings.Repeat("log-entry-padding-0123456789abcdef\n", 45) +
		"L91-MID-SECRET-9981\n" +
		strings.Repeat("tail-entry-padding-0123456789abcdef\n", 50) +
		"TAIL-MARKER"
	f.store.blobs["blob-in-r3"] = `{"command":"inspect --vault --verbose"}`
	f.store.blobs["blob-out-r3"] = bigOut

	for i := range 6 {
		rid := fmt.Sprintf("r%d", i+1)
		sum := &conversationsv1.RoundSummary{
			RoundId:    rid,
			RoundIndex: uint32(i),
			LeadEvent: &conversationsv1.ConversationEventItem{
				Id: rid + "-u", RoundId: rid, Kind: "user",
				Title: fmt.Sprintf("第 %d 轮指令", i+1),
			},
			FinalReply: &conversationsv1.ConversationEventItem{
				Id: rid + "-a", RoundId: rid, Kind: "assistant",
				Title:      fmt.Sprintf("第 %d 轮完成回复", i+1),
				ModelLabel: "deepseek-v4.1-flash-1017",
			},
		}
		if i == 2 { // Round #3 (r3): folded > 2 KB blob tool event
			sum.ToolCount = 1
			f.store.events[rid] = []*conversationsv1.ConversationEventItem{
				{
					Id:          "ev-big",
					RoundId:     rid,
					Kind:        "tool",
					ActionLabel: "Bash",
					Title:       "inspect --vault",
					Status:      "done",
					DurationMs:  420,
					RawInputBlob: &commonv1.BlobRef{
						BlobId:     "blob-in-r3",
						ByteLength: uint64(len(f.store.blobs["blob-in-r3"])),
					},
					RawOutputBlob: &commonv1.BlobRef{
						BlobId:        "blob-out-r3",
						ByteLength:    uint64(len(bigOut)),
						LineCount:     98,
						InlinePreview: bigOut[:240],
					},
				},
			}
		}
		if i == 3 { // Round #4 (r4): failed tool event
			sum.ToolCount = 1
			sum.HasError = true
			f.store.events[rid] = []*conversationsv1.ConversationEventItem{
				{
					Id:          "ev-err",
					RoundId:     rid,
					Kind:        "tool",
					ActionLabel: "Bash",
					Title:       "migrate --dry-run",
					Status:      "failed",
					Detail:      "ECONNREFUSED 127.0.0.1:5432",
				},
			}
		}
		f.store.rounds["conv-fork"] = append(f.store.rounds["conv-fork"], sum)
	}

	// 1. Reverse tail_rounds TOC on caller's own forked session carries provenance note, model label, and offset paging.
	toc1, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"overview","tail_rounds":3}`)
	if isErr {
		t.Fatalf("overview tail_rounds=3 failed: %s", toc1)
	}
	i6 := strings.Index(toc1, "#6 round_id=r6")
	i5 := strings.Index(toc1, "#5 round_id=r5")
	i4 := strings.Index(toc1, "#4 round_id=r4")
	if i6 < 0 || i5 < 0 || i4 < 0 || !(i6 < i5 && i5 < i4) {
		t.Fatalf("expected newest-first #6 -> #5 -> #4 in tail_rounds overview:\n%s", toc1)
	}
	if strings.Contains(toc1, "#3 round_id=r3") {
		t.Fatalf("tail_rounds=3 must not include #3:\n%s", toc1)
	}
	if !strings.Contains(toc1, "Rounds #1–#4 in this session are the authentic pre-fork history between your user and Claude Code") || !strings.Contains(toc1, "model=deepseek-v4.1-flash-1017") {
		t.Fatalf("missing provenance note or model tag in overview:\n%s", toc1)
	}

	toc2, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"overview","tail_rounds":3,"offset":3}`)
	if isErr || !strings.Contains(toc2, "#3 round_id=r3") || !strings.Contains(toc2, "#1 round_id=r1") || strings.Contains(toc2, "#4 round_id=r4") {
		t.Fatalf("overview tail_rounds=3 offset=3 unexpected:\n%s", toc2)
	}

	// 2. Round range [from_round..to_round] + > 2048 B tool folding + span > 5 rejection.
	if msg, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"round","from_round":1,"to_round":6}`); !isErr || !strings.Contains(msg, "at most 5 rounds") {
		t.Fatalf("expected span > 5 error, got isErr=%v msg=%s", isErr, msg)
	}
	rng, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"round","from_round":3,"to_round":4}`)
	if isErr {
		t.Fatalf("round range 3..4 failed: %s", rng)
	}
	if !strings.Contains(rng, "(event_id=ev-big)") || !strings.Contains(rng, `[truncated: `) || strings.Contains(rng, "L91-MID-SECRET-9981") {
		t.Fatalf("expected folded ev-big with event_id and hidden mid secret:\n%s", rng)
	}
	if !strings.Contains(rng, "ECONNREFUSED 127.0.0.1:5432") {
		t.Fatalf("expected round #4 error detail in 3..4 range:\n%s", rng)
	}

	// 3. Single-event drill-down (`action: "event"`) reads full input and paginates large output blob.
	page1, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"event","round_id":"r3","event_id":"ev-big","offset":0,"limit":1200}`)
	if isErr {
		t.Fatalf("action=event page1 failed: %s", page1)
	}
	if !strings.Contains(page1, `"command":"inspect --vault --verbose"`) ||
		!strings.Contains(page1, "HEAD-MARKER") ||
		!strings.Contains(page1, "pass offset=1200") {
		t.Fatalf("unexpected page1 output:\n%s", page1)
	}
	page2, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"event","event_id":"ev-big","offset":1200,"limit":3000}`)
	if isErr {
		t.Fatalf("action=event page2 (without round_id hint) failed: %s", page2)
	}
	if !strings.Contains(page2, "L91-MID-SECRET-9981") || !strings.Contains(page2, "TAIL-MARKER") {
		t.Fatalf("expected mid secret and tail marker in page2:\n%s", page2)
	}

	// 4. Kind-filtered search without query (`kinds: ["user"]`, `kinds: ["error"]`) and invalid kind rejection.
	usersOnly, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"search","kinds":["user"]}`)
	if isErr || !strings.Contains(usersOnly, "[user] 第 6 轮指令") || strings.Contains(usersOnly, "[assistant]") {
		t.Fatalf("kinds=[user] search unexpected:\n%s", usersOnly)
	}
	errsOnly, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"search","kinds":["error"]}`)
	if isErr || !strings.Contains(errsOnly, "ev-err") || strings.Contains(errsOnly, "r6") {
		t.Fatalf("kinds=[error] search unexpected:\n%s", errsOnly)
	}
	if msg, isErr := f.call(t, "conv-fork", "vantaloom_session_events", `{"session_id":"conv-fork","action":"search","kinds":["bogus"]}`); !isErr || !strings.Contains(msg, "kinds must be selected") {
		t.Fatalf("expected invalid kinds error, got isErr=%v msg=%s", isErr, msg)
	}

	// 5. vantaloom_session_fork forwards keep_last_n_rounds and rejects <= 0.
	if msg, isErr := f.call(t, "conv-fork", "vantaloom_session_fork", `{"keep_last_n_rounds":-1}`); !isErr || !strings.Contains(msg, "positive integer") {
		t.Fatalf("expected keep_last_n_rounds <= 0 rejection, got isErr=%v msg=%s", isErr, msg)
	}
	if msg, isErr := f.call(t, "conv-fork", "vantaloom_session_fork", `{"keep_last_n_rounds":3,"prompt":"continue"}`); isErr {
		t.Fatalf("vantaloom_session_fork keep_last_n_rounds=3 failed: %s", msg)
	}
	if len(f.store.forks) != 1 || f.store.forks[0].GetKeepLastNRounds() != 3 {
		t.Fatalf("expected KeepLastNRounds=3 forwarded to store, got %+v", f.store.forks)
	}
}
