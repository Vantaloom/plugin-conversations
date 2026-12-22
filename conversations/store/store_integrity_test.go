package store

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestFDPoolConcurrentReleaseEvictInvalidateAndCloseNeverDoubleCloses(t *testing.T) {
	dir := t.TempDir()
	paths := make([]string, 12)
	for i := range paths {
		p := filepath.Join(dir, "seg-"+string(rune('a'+i))+".dat")
		if err := os.WriteFile(p, []byte("0123456789abcdef0123456789abcdef"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		paths[i] = p
	}

	pool := NewFDPool(8)
	var wg sync.WaitGroup
	for w := range 16 {
		wg.Go(func() {
			buf := make([]byte, 8)
			for iter := range 200 {
				p := paths[(w+iter)%len(paths)]
				_, _ = pool.ReadAt(p, buf, 0)
				if iter%7 == 0 {
					pool.Invalidate(p)
				}
				if iter%29 == 0 {
					pool.InvalidatePrefix(dir)
				}
			}
		})
	}
	wg.Wait()
	pool.Close()
}

func TestRunForkJobFailsFastOnUnknownUpToRoundIDWithoutFakeSleep(t *testing.T) {
	rootDir := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer eng.Close()

	for i := range 2 {
		if _, _, _, sErr := eng.SendMessage(&conversationsv1.SendMessageRequest{
			ConversationId: "src-conv",
			ClientEventId:  "r-" + string(rune('1'+i)),
			Text:           "round message",
		}); sErr != nil {
			t.Fatalf("SendMessage %d: %v", i, sErr)
		}
	}

	// Create a target fork entry directly to invoke runForkJob white-box style with an unknown UpToRoundID.
	if _, cErr := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "dst-fork",
		Title:          "Fork Target",
	}); cErr != nil {
		t.Fatalf("CreateConversation dst-fork: %v", cErr)
	}

	start := time.Now()
	jobErr := eng.runForkJob("dst-fork", persistedForkSpec{
		SourceConversationID: "src-conv",
		UpToRoundID:          "unknown-round-id-999",
		NewTitle:             "Fork Target",
		RetainContext:        true,
	})
	elapsed := time.Since(start)

	if !errors.Is(jobErr, ErrRoundNotFound) {
		t.Fatalf("expected ErrRoundNotFound from runForkJob, got %v", jobErr)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("expected runForkJob to fail fast without fake sleeps, took %v", elapsed)
	}

	dstConv, _, _, gErr := eng.GetConversation("dst-fork")
	if gErr != nil {
		t.Fatalf("GetConversation dst-fork: %v", gErr)
	}
	if dstConv.GetForkStatus() != "failed" {
		t.Fatalf("expected fork_status=failed, got %q", dstConv.GetForkStatus())
	}
	if dstConv.GetRoundCount() != 0 {
		t.Fatalf("expected 0 rounds copied on unknown UpToRoundID, got %d", dstConv.GetRoundCount())
	}
}

func TestHealCrossRoundDuplicateIDsRestoresScrambledRoundsOnRebuild(t *testing.T) {
	rootDir := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "c-scramble",
		Title:          "Scramble Test",
	}); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	ce := eng.lookupEntry("c-scramble")
	if ce == nil {
		t.Fatalf("missing convEntry")
	}
	convDir := ce.dir
	_ = eng.Close()

	// Simulate historical JSONL where Session 2 reset turnSeqGen to 1..2 and collided with Round 1 & Round 2's reply IDs.
	rawJSONL := `{"id":"u-r1","seq":0,"rev":1,"roundId":"u-r1","kind":"user","title":"Round 1 prompt","createdAt":1000}` + "\n" +
		`{"id":"asst-c-scramble-1-0","seq":1,"rev":2,"roundId":"u-r1","kind":"assistant","title":"Round 1 reply","createdAt":1010}` + "\n" +
		`{"id":"u-r2","seq":2,"rev":1,"roundId":"u-r2","kind":"user","title":"Round 2 prompt","createdAt":2000}` + "\n" +
		`{"id":"asst-c-scramble-2-0","seq":3,"rev":2,"roundId":"u-r2","kind":"assistant","title":"Round 2 intermediate","createdAt":2010}` + "\n" +
		`{"id":"tc-r2","seq":4,"rev":2,"roundId":"u-r2","kind":"tool","title":"PowerShell","status":"done","createdAt":2020}` + "\n" +
		`{"id":"asst-c-scramble-2-1","seq":5,"rev":2,"roundId":"u-r2","kind":"assistant","title":"Round 2 final","createdAt":2030}` + "\n" +
		`{"id":"u-r3","seq":6,"rev":1,"roundId":"u-r3","kind":"user","title":"Round 3 after workspace added","createdAt":3000}` + "\n" +
		`{"id":"tc-r3","seq":7,"rev":2,"roundId":"u-r3","kind":"tool","title":"List workspace","status":"done","createdAt":3010}` + "\n" +
		`{"id":"asst-c-scramble-1-0","seq":8,"rev":2,"roundId":"u-r3","kind":"assistant","title":"Round 3 reply","createdAt":3020}` + "\n" +
		`{"id":"u-r4","seq":9,"rev":1,"roundId":"u-r4","kind":"user","title":"Round 4 follow-up","createdAt":4000}` + "\n" +
		`{"id":"asst-c-scramble-2-0","seq":10,"rev":2,"roundId":"u-r4","kind":"assistant","title":"Round 4 reply","createdAt":4010}` + "\n"
	if err := os.WriteFile(filepath.Join(convDir, "events-0000.jsonl"), []byte(rawJSONL), 0o644); err != nil {
		t.Fatalf("write events-0000.jsonl: %v", err)
	}
	_ = os.Remove(filepath.Join(convDir, "rounds.idx"))

	eng2, err := OpenEngine(Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("reopen OpenEngine: %v", err)
	}
	defer eng2.Close()

	rounds, _, _, _, err := eng2.ListRounds(&conversationsv1.ListRoundsRequest{ConversationId: "c-scramble"})
	if err != nil {
		t.Fatalf("ListRounds: %v", err)
	}
	if len(rounds) != 4 {
		t.Fatalf("expected 4 rounds, got %d", len(rounds))
	}
	wantReplies := []string{"Round 1 reply", "Round 2 final", "Round 3 reply", "Round 4 reply"}
	seenFinalIDs := make(map[string]bool)
	for i, want := range wantReplies {
		if rounds[i].GetFinalReply() == nil {
			t.Fatalf("round %d missing FinalReply (interrupted=%v)", i+1, rounds[i].GetInterrupted())
		}
		if got := rounds[i].GetFinalReply().GetTitle(); got != want {
			t.Fatalf("round %d FinalReply = %q, want %q", i+1, got, want)
		}
		fid := rounds[i].GetFinalReply().GetId()
		if seenFinalIDs[fid] {
			t.Fatalf("round %d duplicate FinalReply ID %q", i+1, fid)
		}
		seenFinalIDs[fid] = true
	}
	r2Mid, _, err := eng2.GetRoundEvents(&conversationsv1.GetRoundEventsRequest{ConversationId: "c-scramble", RoundId: "u-r2"})
	if err != nil || len(r2Mid) != 2 || r2Mid[0].GetTitle() != "Round 2 intermediate" {
		t.Fatalf("round 2 mid events corrupted: err=%v evs=%+v", err, r2Mid)
	}
	if seenFinalIDs[r2Mid[0].GetId()] {
		t.Fatalf("round 2 intermediate ID %q still collides with a FinalReply ID", r2Mid[0].GetId())
	}
}
