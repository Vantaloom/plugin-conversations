package store

import (
	"os"
	"path/filepath"
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// A round whose last event is patched to done keeps that event's creation time and carries how long it took; the
// round lasts until creation + duration (a compaction-only round used to read 「工作了 0s」). Live index and rebuilt
// index agree.
func TestRoundDurationCountsTheLastEventsOwnDuration(t *testing.T) {
	rootDir := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c-cmp", Title: "压缩"}); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, _, err := eng.AppendEvent(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "c-cmp",
		Event:          &conversationsv1.ConversationEventItem{Id: "u-1", RoundId: "u-1", Kind: "user", Title: "/compact", CreatedAtUnixMs: 10_000},
	}); err != nil {
		t.Fatalf("append lead: %v", err)
	}
	if _, _, err := eng.AppendEvent(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "c-cmp",
		Event:          &conversationsv1.ConversationEventItem{Id: "cmp-1", RoundId: "u-1", Kind: "system-note", Title: "正在压缩上下文…", Status: "running", CreatedAtUnixMs: 10_050},
	}); err != nil {
		t.Fatalf("append compaction: %v", err)
	}
	done, dur := "done", uint64(20_000)
	if _, err := eng.PatchEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "c-cmp", EventId: "cmp-1", Status: &done, DurationMs: &dur, FinalFlush: true,
	}); err != nil {
		t.Fatalf("patch compaction done: %v", err)
	}

	check := func(e *Engine, when string) {
		t.Helper()
		rounds, _, _, _, err := e.ListRounds(&conversationsv1.ListRoundsRequest{ConversationId: "c-cmp"})
		if err != nil || len(rounds) != 1 {
			t.Fatalf("%s: ListRounds = %d rounds, %v", when, len(rounds), err)
		}
		if got := rounds[0].GetDurationMs(); got != 20_050 {
			t.Fatalf("%s: round duration = %d ms, want 20050 (compaction start 50 ms in + its 20 s)", when, got)
		}
	}
	check(eng, "live index")

	ce := eng.lookupEntry("c-cmp")
	if ce == nil {
		t.Fatalf("missing convEntry")
	}
	convDir := ce.dir
	_ = eng.Close()
	_ = os.Remove(filepath.Join(convDir, "rounds.idx"))
	eng2, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer eng2.Close()
	check(eng2, "rebuilt index")
}

// Plugin-contributed canvas cards (`plugin:*`, e.g. L82 `plugin:task-mode-plan`) and question rows (`question`)
// stay pinned outside collapsed round skeletons in both the live round index and rebuilt `rounds.idx`.
func TestPinnedPluginAndQuestionEventsStayInListRounds(t *testing.T) {
	rootDir := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c-pin", Title: "钉住卡片"}); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	for _, ev := range []*conversationsv1.ConversationEventItem{
		{Id: "u-1", RoundId: "u-1", Kind: "user", Title: "/goal 验收", CreatedAtUnixMs: 1_000},
		{Id: "t-1", RoundId: "u-1", Kind: "tool", Title: "记录计划", Status: "done", CreatedAtUnixMs: 1_100},
		{Id: "tm-plan-1", RoundId: "u-1", Kind: "plugin:task-mode-plan", Title: "任务模式端到端验收", Status: "done", CreatedAtUnixMs: 1_200},
		{Id: "q-1", RoundId: "u-1", Kind: "question", Title: "确认方案", Status: "done", CreatedAtUnixMs: 1_300},
		{Id: "a-1", RoundId: "u-1", Kind: "assistant", Title: "第一轮先到这里", Status: "done", CreatedAtUnixMs: 1_500},
	} {
		if _, _, err := eng.AppendEvent(&conversationsv1.AppendConversationEventRequest{ConversationId: "c-pin", Event: ev}); err != nil {
			t.Fatalf("append %s: %v", ev.Id, err)
		}
	}

	check := func(e *Engine, when string) {
		t.Helper()
		rounds, _, _, _, err := e.ListRounds(&conversationsv1.ListRoundsRequest{ConversationId: "c-pin"})
		if err != nil || len(rounds) != 1 {
			t.Fatalf("%s: ListRounds = %d rounds, %v", when, len(rounds), err)
		}
		pinned := rounds[0].GetPinnedEvents()
		if len(pinned) != 2 || pinned[0].GetId() != "tm-plan-1" || pinned[1].GetId() != "q-1" {
			t.Fatalf("%s: expected [tm-plan-1, q-1] in PinnedEvents, got %+v", when, pinned)
		}
	}
	check(eng, "live index")

	ce := eng.lookupEntry("c-pin")
	if ce == nil {
		t.Fatalf("missing convEntry")
	}
	convDir := ce.dir
	_ = eng.Close()
	_ = os.Remove(filepath.Join(convDir, "rounds.idx"))
	eng2, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer eng2.Close()
	check(eng2, "rebuilt index")
}
