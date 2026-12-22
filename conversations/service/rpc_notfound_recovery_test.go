package service_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestAppendAndPatchEventPropagatePackWriterErrors(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	h1, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	convDir := h1.Engine().ConvDir("conv-pack-err")
	if _, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-pack-err",
		Text:           "Seed round",
	})); err != nil {
		cleanup1()
		t.Fatalf("SendMessage: %v", err)
	}
	if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-pack-err",
		Event: &conversationsv1.ConversationEventItem{
			Id:          "ev-patch-target",
			Kind:        "tool",
			Title:       "initial tool",
			IsStreaming: true,
		},
	})); err != nil {
		cleanup1()
		t.Fatalf("Append initial tool: %v", err)
	}
	cleanup1()

	if err := os.MkdirAll(filepath.Join(convDir, "blobs-0000.pack"), 0o755); err != nil {
		t.Fatalf("MkdirAll obstruction: %v", err)
	}

	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	if _, err := cli2.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-pack-err",
		Event:          &conversationsv1.ConversationEventItem{Id: "ev-raw-in", Kind: "tool", Title: "t"},
		RawInput:       `{"cmd":"ls"}`,
	})); err == nil {
		t.Fatalf("expected AppendConversationEvent(RawInput) to propagate PackWriter error")
	}

	if _, err := cli2.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-pack-err",
		Event:          &conversationsv1.ConversationEventItem{Id: "ev-raw-out", Kind: "tool", Title: "t"},
		RawOutput:      "stdout line",
	})); err == nil {
		t.Fatalf("expected AppendConversationEvent(RawOutput) to propagate PackWriter error")
	}

	rawIn := `{"arg":1}`
	if _, err := cli2.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-pack-err",
		EventId:        "ev-patch-target",
		RawInput:       &rawIn,
	})); err == nil {
		t.Fatalf("expected PatchConversationEvent(RawInput) to propagate PackWriter error")
	}

	bigDetail := strings.Repeat("X", store.InlineTextThreshold+128)
	if _, err := cli2.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-pack-err",
		EventId:        "ev-patch-target",
		Detail:         &bigDetail,
		FinalFlush:     true,
	})); err == nil {
		t.Fatalf("expected PatchConversationEvent(FinalFlush >4KiB Detail) to propagate PackWriter error")
	}
}

func TestCodeNotFoundOnTimelineRoundsEventsAndBlobs(t *testing.T) {
	ctx := context.Background()
	_, cli, cleanup := setupTestServer(t, store.Options{})
	defer cleanup()

	if _, err := cli.GetTimelineIndex(ctx, connect.NewRequest(&conversationsv1.GetTimelineIndexRequest{
		ConversationId: "missing-conv",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetTimelineIndex missing conv: expected CodeNotFound, got %v", err)
	}
	if _, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "missing-conv",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ListRounds missing conv: expected CodeNotFound, got %v", err)
	}
	if _, err := cli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "missing-conv",
		RoundId:        "any",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetRoundEvents missing conv: expected CodeNotFound, got %v", err)
	}
	if _, err := cli.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		ConversationId: "missing-conv",
		BlobId:         "p0000:0:10:10:1",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ReadConversationBlob missing conv: expected CodeNotFound, got %v", err)
	}

	if _, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "existing-conv",
		ClientEventId:  "r-real",
		Text:           "Hello",
	})); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	if _, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "existing-conv",
		Page: &commonv1.PageRequest{
			Direction: commonv1.PageDirection_PAGE_DIRECTION_AROUND,
			AroundId:  "r-does-not-exist",
			Limit:     20,
		},
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ListRounds missing AroundId: expected CodeNotFound, got %v", err)
	}

	if _, err := cli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "existing-conv",
		RoundId:        "r-does-not-exist",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetRoundEvents missing RoundId: expected CodeNotFound, got %v", err)
	}

	for _, badReq := range []*conversationsv1.ReadConversationBlobRequest{
		{ConversationId: "existing-conv", BlobId: "nonexistent-blob"},
		{ConversationId: "existing-conv", BlobId: "p0099:0:10:10:1"},
		{ConversationId: "existing-conv", EventId: "nonexistent-event"},
	} {
		if _, err := cli.ReadConversationBlob(ctx, connect.NewRequest(badReq)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("ReadConversationBlob(%+v): expected CodeNotFound, got %v", badReq, err)
		}
	}
}

func TestSendMessageClientEventIdIdempotencyStopClearsApprovalForkFailFastAndSalvagePreservesJSONL(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()

	h1, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	closed1 := false
	close1 := func() {
		if !closed1 {
			closed1 = true
			cleanup1()
		}
	}
	defer close1()

	s1, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-idem",
		ClientEventId:  "client-ev-stable-42",
		Text:           "Idempotent prompt",
	}))
	if err != nil {
		t.Fatalf("SendMessage 1: %v", err)
	}
	s2, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		Meta:           &commonv1.CommandMeta{CommandId: "different-cmd-id"},
		ConversationId: "conv-idem",
		ClientEventId:  "client-ev-stable-42",
		Text:           "Idempotent prompt",
	}))
	if err != nil {
		t.Fatalf("SendMessage 2 (hot retry): %v", err)
	}
	if s1.Msg.GetUserEvent().GetId() != "client-ev-stable-42" || s2.Msg.GetUserEvent().GetId() != "client-ev-stable-42" {
		t.Fatalf("expected stable client_event_id preserved, got %q and %q", s1.Msg.GetUserEvent().GetId(), s2.Msg.GetUserEvent().GetId())
	}
	if s2.Msg.GetConversation().GetRoundCount() != 1 || s2.Msg.GetConversation().GetEventCount() != 1 {
		t.Fatalf("expected 1 round / 1 event on hot ClientEventId retry, got rounds=%d events=%d",
			s2.Msg.GetConversation().GetRoundCount(), s2.Msg.GetConversation().GetEventCount())
	}

	runningTrue := true
	pendingTrue := true
	if _, err := cli1.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		ConversationId:  "conv-idem",
		Running:         &runningTrue,
		PendingApproval: &pendingTrue,
	})); err != nil {
		t.Fatalf("UpdateConversation: %v", err)
	}
	stopped, err := cli1.StopConversationRun(ctx, connect.NewRequest(&conversationsv1.StopConversationRunRequest{
		ConversationId: "conv-idem",
	}))
	if err != nil {
		t.Fatalf("StopConversationRun: %v", err)
	}
	if stopped.Msg.GetConversation().GetRunning() || stopped.Msg.GetConversation().GetPendingApproval() {
		t.Fatalf("expected StopConversationRun to clear Running and PendingApproval, got running=%v pending=%v",
			stopped.Msg.GetConversation().GetRunning(), stopped.Msg.GetConversation().GetPendingApproval())
	}

	if _, err := cli1.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "conv-idem",
		UpToRoundId:          "missing-round-xyz",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound on sync ForkConversation with unknown UpToRoundId, got %v", err)
	}
	retainTrue := true
	if _, err := cli1.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "conv-idem",
		UpToRoundId:          "missing-round-xyz",
		TargetRuntime:        "codex",
		RetainContext:        &retainTrue,
		AsyncExecution:       true,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound on async ForkConversation with unknown UpToRoundId, got %v", err)
	}

	for i := 1; i <= 2; i++ {
		rid := "salv-r" + string(rune('0'+i))
		if _, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			ConversationId: "conv-salvage",
			ClientEventId:  rid,
			Text:           "Preserved round " + string(rune('0'+i)),
		})); err != nil {
			t.Fatalf("SendMessage conv-salvage %d: %v", i, err)
		}
		if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "conv-salvage",
			Event: &conversationsv1.ConversationEventItem{
				Id:      rid + "-asst",
				RoundId: rid,
				Kind:    "assistant",
				Title:   "Reply " + string(rune('0'+i)),
			},
		})); err != nil {
			t.Fatalf("Append assistant conv-salvage %d: %v", i, err)
		}
	}
	salvageDir := h1.Engine().ConvDir("conv-salvage")
	close1()

	seg0Path := filepath.Join(salvageDir, "events-0000.jsonl")
	origJSONL, err := os.ReadFile(seg0Path)
	if err != nil {
		t.Fatalf("ReadFile events-0000.jsonl: %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(origJSONL), []byte("\n"))
	var damaged bytes.Buffer
	damaged.Write(lines[0])
	damaged.WriteByte('\n')
	damaged.Write(lines[1])
	damaged.WriteByte('\n')
	damaged.WriteString("<<<CORRUPT_MIDDLE_LINE_NOT_JSON>>>\n")
	for _, remLine := range lines[2:] {
		damaged.Write(remLine)
		damaged.WriteByte('\n')
	}
	damaged.WriteString(`{"id":"torn-tail-event","kind":"tool","title":"unterminated`)
	if err := os.WriteFile(seg0Path, damaged.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile damaged events-0000.jsonl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(salvageDir, "rounds.idx"), []byte("CORRUPT_INDEX_BYTES"), 0o644); err != nil {
		t.Fatalf("WriteFile corrupt rounds.idx: %v", err)
	}

	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	s3, err := cli2.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-idem",
		ClientEventId:  "client-ev-stable-42",
		Text:           "Idempotent prompt",
	}))
	if err != nil {
		t.Fatalf("SendMessage 3 (cold retry): %v", err)
	}
	if s3.Msg.GetUserEvent().GetId() != "client-ev-stable-42" || s3.Msg.GetConversation().GetRoundCount() != 1 || s3.Msg.GetConversation().GetEventCount() != 1 {
		t.Fatalf("expected cold ClientEventId retry to remain idempotent (1 round / 1 event), got %+v", s3.Msg)
	}
	if s3.Msg.GetConversation().GetPendingApproval() {
		t.Fatalf("expected PendingApproval=false persisted after cold boot")
	}

	recRes, err := cli2.RecoverConversation(ctx, connect.NewRequest(&conversationsv1.RecoverConversationRequest{
		ConversationId: "conv-salvage",
		Action:         "salvage_minimal",
	}))
	if err != nil {
		t.Fatalf("RecoverConversation(salvage_minimal): %v", err)
	}
	if recRes.Msg.GetConversation().GetRoundCount() != 2 || recRes.Msg.GetConversation().GetEventCount() != 4 {
		t.Fatalf("expected salvage_minimal to preserve 2 valid rounds / 4 events, got rounds=%d events=%d",
			recRes.Msg.GetConversation().GetRoundCount(), recRes.Msg.GetConversation().GetEventCount())
	}
	if _, stErr := os.Stat(seg0Path); stErr != nil {
		t.Fatalf("events-0000.jsonl must NEVER be deleted by salvage_minimal: %v", stErr)
	}
	quarantined, qErr := os.ReadFile(seg0Path + ".corrupt")
	if qErr != nil || !bytes.Contains(quarantined, []byte("CORRUPT_MIDDLE_LINE_NOT_JSON")) || !bytes.Contains(quarantined, []byte("torn-tail-event")) {
		t.Fatalf("expected corrupt lines quarantined in events-0000.jsonl.corrupt, got %q (err=%v)", string(quarantined), qErr)
	}

	salvRounds, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-salvage",
	}))
	if err != nil || len(salvRounds.Msg.GetRounds()) != 2 {
		t.Fatalf("ListRounds after salvage_minimal: len=%d err=%v", len(salvRounds.Msg.GetRounds()), err)
	}
	if salvRounds.Msg.GetRounds()[0].GetLeadEvent().GetTitle() != "Preserved round 1" ||
		salvRounds.Msg.GetRounds()[1].GetFinalReply().GetTitle() != "Reply 2" {
		t.Fatalf("unexpected salvaged round contents: %+v", salvRounds.Msg.GetRounds())
	}
}
