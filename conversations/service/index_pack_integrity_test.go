package service_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestVTLRI004StepCountsPersistAcrossColdLoadAndAutoUpgradeFromVTLRI003(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	h1, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	convDir := h1.Engine().ConvDir("conv-vtlri004")

	sRes, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-vtlri004",
		ClientEventId:  "round-1",
		Text:           "Verify VTLRI004 step counts",
	}))
	if err != nil {
		cleanup1()
		t.Fatalf("SendMessage: %v", err)
	}
	roundID := sRes.Msg.GetRound().GetRoundId()

	midSpecs := []struct {
		id   string
		kind string
	}{
		{"th-1", "thought"},
		{"th-2", "thought"},
		{"rd-1", "read"},
		{"rd-2", "read"},
		{"rd-3", "read"},
		{"ed-1", "change"},
		{"sr-1", "search"},
		{"sr-2", "search"},
		{"cm-1", "tool"},
		{"cm-2", "verify"},
		{"sa-1", "subagent"},
	}
	for _, ms := range midSpecs {
		if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "conv-vtlri004",
			Event: &conversationsv1.ConversationEventItem{
				Id:      ms.id,
				RoundId: roundID,
				Kind:    ms.kind,
				Title:   "step " + ms.id,
				Status:  "done",
			},
		})); err != nil {
			cleanup1()
			t.Fatalf("AppendConversationEvent(%s): %v", ms.id, err)
		}
	}
	if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-vtlri004",
		Event: &conversationsv1.ConversationEventItem{
			Id:      "asst-final",
			RoundId: roundID,
			Kind:    "assistant",
			Title:   "Completed all steps",
		},
	})); err != nil {
		cleanup1()
		t.Fatalf("AppendConversationEvent(asst-final): %v", err)
	}
	cleanup1()

	idxPath := filepath.Join(convDir, "rounds.idx")
	rawIdx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatalf("ReadFile rounds.idx: %v", err)
	}
	if string(rawIdx[0:8]) != "VTLRI006" {
		t.Fatalf("expected VTLRI006 magic on disk, got %q", string(rawIdx[0:8]))
	}

	// Phase 1: Cold-boot directly from VTLRI004 rounds.idx and verify all 5 step counts survive!
	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	lr2, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-vtlri004",
	}))
	if err != nil {
		cleanup2()
		t.Fatalf("ListRounds cold VTLRI004: %v", err)
	}
	r := lr2.Msg.GetRounds()[0]
	if r.GetThoughtCount() != 2 || r.GetReadCount() != 3 || r.GetEditCount() != 1 || r.GetSearchCount() != 2 || r.GetCommandCount() != 2 || r.GetToolCount() != 9 || r.GetMidEventCount() != 11 {
		cleanup2()
		t.Fatalf("unexpected VTLRI004 cold step counts: thought=%d read=%d edit=%d search=%d cmd=%d tool=%d mid=%d",
			r.GetThoughtCount(), r.GetReadCount(), r.GetEditCount(), r.GetSearchCount(), r.GetCommandCount(), r.GetToolCount(), r.GetMidEventCount())
	}
	cleanup2()

	// Phase 2: Downgrade rounds.idx on disk to a valid VTLRI003 header+body (zeroed step counts) and verify transparent auto-upgrade!
	castagnoli := crc32.MakeTable(crc32.Castagnoli)
	v3Buf := bytes.Clone(rawIdx)
	copy(v3Buf[0:8], "VTLRI003")
	binary.LittleEndian.PutUint32(v3Buf[8:12], 3)
	binary.LittleEndian.PutUint32(v3Buf[60:64], crc32.Checksum(v3Buf[0:60], castagnoli))
	clear(v3Buf[64+52 : 64+64])
	bodyEnd := len(v3Buf) - 4
	binary.LittleEndian.PutUint32(v3Buf[bodyEnd:], crc32.Checksum(v3Buf[64:bodyEnd], castagnoli))
	if err := os.WriteFile(idxPath, v3Buf, 0o644); err != nil {
		t.Fatalf("WriteFile VTLRI003 rounds.idx: %v", err)
	}

	_, cli3, cleanup3 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup3()
	lr3, err := cli3.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-vtlri004",
	}))
	if err != nil {
		t.Fatalf("ListRounds after VTLRI003 auto-upgrade: %v", err)
	}
	ru := lr3.Msg.GetRounds()[0]
	if ru.GetThoughtCount() != 2 || ru.GetReadCount() != 3 || ru.GetEditCount() != 1 || ru.GetSearchCount() != 2 || ru.GetCommandCount() != 2 || ru.GetToolCount() != 9 {
		t.Fatalf("expected VTLRI003 auto-rebuild to recover step counts, got %+v", ru)
	}
	upgradedIdx, err := os.ReadFile(idxPath)
	if err != nil || string(upgradedIdx[0:8]) != "VTLRI006" {
		t.Fatalf("expected rounds.idx on disk to be upgraded to VTLRI006, got %q (err=%v)", string(upgradedIdx[0:8]), err)
	}
}

func TestRebuildIndexPatchedMultiRevisionDeltasAndTombstoneDecrements(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	h1, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	convDir := h1.Engine().ConvDir("conv-patch-tomb")

	sRes, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-patch-tomb",
		ClientEventId:  "u-r1",
		Text:           "Hi",
	}))
	if err != nil {
		cleanup1()
		t.Fatalf("SendMessage: %v", err)
	}
	roundID := sRes.Msg.GetRound().GetRoundId()

	if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		Event: &conversationsv1.ConversationEventItem{
			Id:          "tool-1",
			RoundId:     roundID,
			Kind:        "tool",
			Title:       "run",
			Status:      "running",
			Tokens:      10,
			IsStreaming: true,
		},
	})); err != nil {
		cleanup1()
		t.Fatalf("Append tool-1: %v", err)
	}

	failedStatus := "failed"
	tok100 := uint64(100)
	detailFail := "fail-log"
	streamingFalse := false
	if _, err := cli1.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		EventId:        "tool-1",
		Status:         &failedStatus,
		Tokens:         &tok100,
		Detail:         &detailFail,
		IsStreaming:    &streamingFalse,
		FinalFlush:     true,
	})); err != nil {
		cleanup1()
		t.Fatalf("Patch tool-1 rev2: %v", err)
	}

	doneStatus := "done"
	tok250 := uint64(250)
	detailOK := "recovered-ok-output"
	if _, err := cli1.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		EventId:        "tool-1",
		Status:         &doneStatus,
		Tokens:         &tok250,
		Detail:         &detailOK,
		FinalFlush:     true,
	})); err != nil {
		cleanup1()
		t.Fatalf("Patch tool-1 rev3: %v", err)
	}

	if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		Event: &conversationsv1.ConversationEventItem{
			Id:      "tool-2",
			RoundId: roundID,
			Kind:    "tool",
			Title:   "bad",
			Detail:  "boom",
			Status:  "failed",
			Tokens:  40,
		},
	})); err != nil {
		cleanup1()
		t.Fatalf("Append tool-2: %v", err)
	}
	if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		Event: &conversationsv1.ConversationEventItem{
			Id:      "thought-1",
			RoundId: roundID,
			Kind:    "thought",
			Title:   "think",
			Tokens:  30,
		},
	})); err != nil {
		cleanup1()
		t.Fatalf("Append thought-1: %v", err)
	}
	cleanup1()

	_ = os.Remove(filepath.Join(convDir, "rounds.idx"))

	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	lrBeforeTomb, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-patch-tomb",
	}))
	if err != nil {
		cleanup2()
		t.Fatalf("ListRounds rebuilt: %v", err)
	}
	rb := lrBeforeTomb.Msg.GetRounds()[0]
	wantVolBefore := uint64(2 + 22 + 7 + 5)
	wantTokBefore := uint64(250 + 40 + 30)
	if rb.GetCommandCount() != 2 || rb.GetToolCount() != 2 || rb.GetThoughtCount() != 1 || rb.GetMidEventCount() != 3 {
		cleanup2()
		t.Fatalf("unexpected counts before tombstone: cmd=%d tool=%d thought=%d mid=%d",
			rb.GetCommandCount(), rb.GetToolCount(), rb.GetThoughtCount(), rb.GetMidEventCount())
	}
	if rb.GetVolume() != wantVolBefore || rb.GetTotalTokens() != wantTokBefore || !rb.GetHasError() {
		cleanup2()
		t.Fatalf("unexpected volume/tokens/error before tombstone: vol=%d (want %d) tok=%d (want %d) hasErr=%v",
			rb.GetVolume(), wantVolBefore, rb.GetTotalTokens(), wantTokBefore, rb.GetHasError())
	}

	if _, err := cli2.RemoveConversationEvent(ctx, connect.NewRequest(&conversationsv1.RemoveConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		EventId:        "tool-2",
	})); err != nil {
		cleanup2()
		t.Fatalf("RemoveConversationEvent(tool-2): %v", err)
	}
	if _, err := cli2.RemoveConversationEvent(ctx, connect.NewRequest(&conversationsv1.RemoveConversationEventRequest{
		ConversationId: "conv-patch-tomb",
		EventId:        "thought-1",
	})); err != nil {
		cleanup2()
		t.Fatalf("RemoveConversationEvent(thought-1): %v", err)
	}
	cleanup2()

	_ = os.Remove(filepath.Join(convDir, "rounds.idx"))
	_, cli3, cleanup3 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup3()

	lrAfterTomb, err := cli3.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-patch-tomb",
	}))
	if err != nil {
		t.Fatalf("ListRounds after tombstone: %v", err)
	}
	ra := lrAfterTomb.Msg.GetRounds()[0]
	wantVolAfter := uint64(2 + 22)
	wantTokAfter := uint64(250)
	if ra.GetCommandCount() != 1 || ra.GetToolCount() != 1 || ra.GetThoughtCount() != 0 || ra.GetMidEventCount() != 1 {
		t.Fatalf("unexpected counts after tombstone: cmd=%d tool=%d thought=%d mid=%d",
			ra.GetCommandCount(), ra.GetToolCount(), ra.GetThoughtCount(), ra.GetMidEventCount())
	}
	if ra.GetVolume() != wantVolAfter || ra.GetTotalTokens() != wantTokAfter || ra.GetHasError() {
		t.Fatalf("unexpected volume/tokens/error after tombstone: vol=%d (want %d) tok=%d (want %d) hasErr=%v",
			ra.GetVolume(), wantVolAfter, ra.GetTotalTokens(), wantTokAfter, ra.GetHasError())
	}
	gConv, err := cli3.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		ConversationId: "conv-patch-tomb",
	}))
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if gConv.Msg.GetConversation().GetEventCount() != 2 || gConv.Msg.GetConversation().GetTotalVolume() != wantVolAfter {
		t.Fatalf("unexpected header stats after tombstone: events=%d totalVol=%d",
			gConv.Msg.GetConversation().GetEventCount(), gConv.Msg.GetConversation().GetTotalVolume())
	}
}

func TestPackRawAndChunkedCRC32VerificationAndArtifactBlobErrorPropagation(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	h1, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	rawConvDir := h1.Engine().ConvDir("conv-crc-raw")
	if _, err := cli1.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: "conv-crc-raw",
		Title:          "CRC Raw Test",
	})); err != nil {
		cleanup1()
		t.Fatalf("CreateConversation raw: %v", err)
	}
	rawArtifactText := "Small raw packfile payload under 256 bytes for CRC32C check!"
	putRaw, err := cli1.PutArtifact(ctx, connect.NewRequest(&conversationsv1.PutArtifactRequest{
		ConversationId: "conv-crc-raw",
		ArtifactId:     "art-raw",
		Name:           "small.txt",
		Kind:           "report",
		MimeType:       "text/plain",
		Data:           []byte(rawArtifactText),
	}))
	if err != nil {
		cleanup1()
		t.Fatalf("PutArtifact raw: %v", err)
	}
	rawBlobID := putRaw.Msg.GetArtifact().GetBlobRef().GetBlobId()

	chunkConvDir := h1.Engine().ConvDir("conv-crc-chunked")
	if _, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-crc-chunked",
		Text:           "Start chunked CRC test",
	})); err != nil {
		cleanup1()
		t.Fatalf("SendMessage chunked: %v", err)
	}
	bigChunked := strings.Repeat("Chunked Zstd Payload Line 0123456789ABCDEF\n", 4000)
	appChunk, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-crc-chunked",
		Event: &conversationsv1.ConversationEventItem{
			Id:    "ev-chunked",
			Kind:  "tool",
			Title: "big output",
		},
		FullDetail: bigChunked,
	}))
	if err != nil {
		cleanup1()
		t.Fatalf("AppendConversationEvent chunked: %v", err)
	}
	chunkBlobID := appChunk.Msg.GetEvent().GetDetailBlob().GetBlobId()
	cleanup1()

	rawPackPath := filepath.Join(rawConvDir, "blobs-0000.pack")
	rawPackBytes, err := os.ReadFile(rawPackPath)
	if err != nil {
		t.Fatalf("ReadFile raw pack: %v", err)
	}
	rawPackBytes[36] ^= 0xff
	if err := os.WriteFile(rawPackPath, rawPackBytes, 0o644); err != nil {
		t.Fatalf("WriteFile corrupted raw pack: %v", err)
	}

	chunkPackPath := filepath.Join(chunkConvDir, "blobs-0000.pack")
	chunkPackBytes, err := os.ReadFile(chunkPackPath)
	if err != nil {
		t.Fatalf("ReadFile chunk pack: %v", err)
	}
	chunkPackBytes[len(chunkPackBytes)-5] ^= 0xff
	if err := os.WriteFile(chunkPackPath, chunkPackBytes, 0o644); err != nil {
		t.Fatalf("WriteFile corrupted chunk pack: %v", err)
	}

	h2, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	if _, sErr := store.ReadBlobSlice(rawConvDir, h2.Engine().FDPool(), nil, rawBlobID, nil, nil, 1024); !errors.Is(sErr, store.ErrCorruptBlobFrame) {
		t.Fatalf("expected ErrCorruptBlobFrame on corrupted packFlagRaw, got %v", sErr)
	}
	if _, rErr := cli2.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		ConversationId: "conv-crc-raw",
		BlobId:         rawBlobID,
	})); rErr == nil {
		t.Fatalf("expected ReadConversationBlob error on corrupted packFlagRaw")
	}
	if _, aErr := cli2.GetArtifact(ctx, connect.NewRequest(&conversationsv1.GetArtifactRequest{
		ConversationId: "conv-crc-raw",
		ArtifactId:     "art-raw",
		IncludeContent: true,
	})); aErr == nil {
		t.Fatalf("expected GetArtifact to propagate ReadBlobSlice error on corrupted packfile")
	}
	afterZero := uint64(0)
	if _, cErr := cli2.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		ConversationId: "conv-crc-chunked",
		BlobId:         chunkBlobID,
		AfterOffset:    &afterZero,
		MaxBytes:       256,
	})); cErr == nil {
		t.Fatalf("expected ReadConversationBlob error on corrupted packFlagZstdChunked")
	}
}
