package service_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestAsyncForkPlacementCrossPoolIsolationAndFaultRecovery(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: rootDir})
	closed1 := false
	closeServer1 := func() {
		if !closed1 {
			closed1 = true
			cleanup()
		}
	}
	t.Cleanup(closeServer1)

	// 1. Create a folder and a source conversation with 2 rounds on claude-code (official track)
	if _, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId: "f-work",
		Name:     "主力研发",
	})); err != nil {
		t.Fatalf("UpsertFolder: %v", err)
	}

	createRes, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:    "conv-src",
		Title:             "重构网关鉴权",
		Runtime:           "claude-code",
		RuntimeName:       "Claude Code",
		FolderId:          "f-work",
		TrackMode:         "official",
		ConnectionPoolKey: "official:claude-code",
		AllowedModelIds:   []string{"claude-sonnet-4-6"},
	}))
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if createRes.Msg.GetConversation().GetTrackMode() != "official" {
		t.Fatalf("expected track_mode=official, got %q", createRes.Msg.GetConversation().GetTrackMode())
	}

	for i := 1; i <= 2; i++ {
		if _, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			ConversationId: "conv-src",
			Text:           "第 " + string(rune('0'+i)) + " 轮架构讨论",
			Source:         "user",
		})); err != nil {
			t.Fatalf("SendMessage %d: %v", i, err)
		}
	}

	// 2. Async Fork to Antigravity (gateway track), retaining context, dropping incompatible official pool models
	retainCtx := true
	retainModels := false
	forkRes, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    "conv-src",
		TargetRuntime:           "antigravity",
		TargetRuntimeName:       "Antigravity",
		TargetTrackMode:         "custom",
		TargetConnectionPoolKey: "gateway",
		RetainContext:           &retainCtx,
		RetainAllowedModels:     &retainModels,
		AsyncExecution:          true,
	}))
	if err != nil {
		t.Fatalf("ForkConversation async: %v", err)
	}
	forkID := forkRes.Msg.GetConversation().GetId()
	if forkRes.Msg.GetConversation().GetParentConversationId() != "" {
		t.Fatalf("expected empty parent_conversation_id so fork sits as peer below source, got %q",
			forkRes.Msg.GetConversation().GetParentConversationId())
	}
	if forkRes.Msg.GetConversation().GetFolderId() != "f-work" {
		t.Fatalf("expected fork to inherit folder_id=f-work, got %q", forkRes.Msg.GetConversation().GetFolderId())
	}

	// Poll until async fork completes (fork_status == "")
	var readyConv *conversationsv1.ConversationItem
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		gRes, err := cli.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			ConversationId: forkID,
		}))
		if err != nil {
			t.Fatalf("GetConversation(%s): %v", forkID, err)
		}
		c := gRes.Msg.GetConversation()
		if c.GetForkStatus() == "" {
			readyConv = c
			break
		}
		if c.GetForkStatus() == "failed" {
			t.Fatalf("unexpected fork failure: %s", c.GetForkErrorMessage())
		}
		time.Sleep(25 * time.Millisecond)
	}
	if readyConv == nil {
		t.Fatalf("timed out waiting for async fork %s to complete", forkID)
	}
	if readyConv.GetRuntime() != "antigravity" || readyConv.GetTrackMode() != "custom" || readyConv.GetConnectionPoolKey() != "gateway" {
		t.Fatalf("unexpected forked target metadata: runtime=%q track=%q pool=%q",
			readyConv.GetRuntime(), readyConv.GetTrackMode(), readyConv.GetConnectionPoolKey())
	}
	if readyConv.GetRoundCount() != 2 {
		t.Fatalf("expected 2 retained rounds in forked conversation, got %d", readyConv.GetRoundCount())
	}
	if len(readyConv.GetAllowedModelIds()) != 0 {
		t.Fatalf("expected incompatible pool allowed_model_ids to be cleared, got %v", readyConv.GetAllowedModelIds())
	}

	// Verify directory order places forked conversation immediately after conv-src
	listRes, err := cli.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{}))
	if err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	if len(listRes.Msg.GetItems()) < 2 || listRes.Msg.GetItems()[0].GetId() != "conv-src" || listRes.Msg.GetItems()[1].GetId() != forkID {
		t.Fatalf("expected [conv-src, %s] order in directory, got [%s, %s]",
			forkID,
			listRes.Msg.GetItems()[0].GetId(),
			listRes.Msg.GetItems()[1].GetId())
	}

	// 3. Simulate mid-fork failure -> isolated to fork_status="failed", then recover via retry_fork
	failForkRes, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    "conv-src",
		NewTitle:                "故障演练 Fork",
		TargetRuntime:           "codex",
		TargetRuntimeName:       "Codex",
		TargetTrackMode:         "official",
		TargetConnectionPoolKey: "official:codex",
		RetainContext:           &retainCtx,
		AsyncExecution:          false,
		SimulateFailureForTest:  true,
	}))
	if err != nil {
		t.Fatalf("ForkConversation simulated failure should isolate without RPC crash: %v", err)
	}
	failedConv := failForkRes.Msg.GetConversation()
	if failedConv.GetForkStatus() != "failed" || failedConv.GetForkErrorMessage() == "" {
		t.Fatalf("expected fork_status=failed with error message, got status=%q err=%q",
			failedConv.GetForkStatus(), failedConv.GetForkErrorMessage())
	}

	if _, err := cli.RecoverConversation(ctx, connect.NewRequest(&conversationsv1.RecoverConversationRequest{
		ConversationId: failedConv.GetId(),
		Action:         "retry_fork",
	})); err != nil {
		t.Fatalf("RecoverConversation(retry_fork): %v", err)
	}
	var retriedConv *conversationsv1.ConversationItem
	retryDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(retryDeadline) {
		gRes, err := cli.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			ConversationId: failedConv.GetId(),
		}))
		if err != nil {
			t.Fatalf("GetConversation(%s): %v", failedConv.GetId(), err)
		}
		if gRes.Msg.GetConversation().GetForkStatus() == "" {
			retriedConv = gRes.Msg.GetConversation()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if retriedConv == nil || retriedConv.GetRoundCount() != 2 {
		t.Fatalf("expected retry_fork to clear fork_status and copy 2 rounds, got %v", retriedConv)
	}

	// 4. Close server, inject two corrupted conversation directories on disk, cold boot, and verify isolation + salvage + force_delete
	closeServer1()

	for _, badID := range []string{"conv-corrupt-salvage", "conv-corrupt-delete"} {
		badDir := filepath.Join(rootDir, "conversations", store.BucketHex(badID), store.SanitizeDirKey(badID))
		if err := os.MkdirAll(badDir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", badDir, err)
		}
		if err := os.WriteFile(filepath.Join(badDir, "manifest.json"), []byte("{corrupted-json-manifest"), 0o644); err != nil {
			t.Fatalf("WriteFile corrupt manifest: %v", err)
		}
	}

	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	list2, err := cli2.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{}))
	if err != nil {
		t.Fatalf("ListConversations after corrupt disk injection: %v", err)
	}
	statusByID := make(map[string]string)
	for _, item := range list2.Msg.GetItems() {
		statusByID[item.GetId()] = item.GetForkStatus()
	}
	if statusByID["conv-src"] != "" {
		t.Fatalf("expected healthy conv-src unaffected, got fork_status=%q", statusByID["conv-src"])
	}
	if statusByID["conv-corrupt-salvage"] != "corrupted" || statusByID["conv-corrupt-delete"] != "corrupted" {
		t.Fatalf("expected corrupted conversations isolated with fork_status=corrupted, got %v", statusByID)
	}

	salvaged, err := cli2.RecoverConversation(ctx, connect.NewRequest(&conversationsv1.RecoverConversationRequest{
		ConversationId: "conv-corrupt-salvage",
		Action:         "salvage_minimal",
	}))
	if err != nil {
		t.Fatalf("RecoverConversation(salvage_minimal): %v", err)
	}
	if salvaged.Msg.GetConversation().GetForkStatus() != "" {
		t.Fatalf("expected salvage_minimal to clear fork_status, got %q", salvaged.Msg.GetConversation().GetForkStatus())
	}
	// Verify salvaged conversation accepts new messages cleanly
	if _, err := cli2.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-corrupt-salvage",
		Text:           "恢复后继续对话",
		Source:         "user",
	})); err != nil {
		t.Fatalf("SendMessage on salvaged conversation: %v", err)
	}

	deletedRes, err := cli2.RecoverConversation(ctx, connect.NewRequest(&conversationsv1.RecoverConversationRequest{
		ConversationId: "conv-corrupt-delete",
		Action:         "force_delete",
	}))
	if err != nil {
		t.Fatalf("RecoverConversation(force_delete): %v", err)
	}
	if !deletedRes.Msg.GetDeleted() {
		t.Fatalf("expected deleted=true from force_delete")
	}
}

func TestStreamingAssistantFinalFlushDoesNotDuplicateReplyOnReload(t *testing.T) {
	rootDir := t.TempDir()
	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: rootDir})
	closed := false
	closeServer1 := func() {
		if !closed {
			closed = true
			cleanup()
		}
	}
	defer closeServer1()

	ctx := context.Background()
	sent, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "conv-stream-hello",
		Text:           "你好",
		Source:         "user",
	}))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	roundID := sent.Msg.GetRound().GetRoundId()

	// 1. Append streaming assistant message (rev=1, is_streaming=true)
	replyText := "你好！我能帮你做什么？比如写代码、调试问题或回答问题。"
	if _, err := cli.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-stream-hello",
		Event: &conversationsv1.ConversationEventItem{
			Id:          "asst-conv-stream-hello-1",
			RoundId:     roundID,
			RunId:       "run-1",
			Kind:        "assistant",
			Title:       replyText,
			ModelLabel:  "claude-code",
			IsStreaming: true,
		},
	})); err != nil {
		t.Fatalf("AppendConversationEvent(streaming): %v", err)
	}

	// 2. Finalize streaming assistant message via PatchConversationEvent (rev=2, is_streaming=false, final_flush=true)
	isStreamingFalse := false
	if _, err := cli.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-stream-hello",
		EventId:        "asst-conv-stream-hello-1",
		Title:          &replyText,
		IsStreaming:    &isStreamingFalse,
		FinalFlush:     true,
	})); err != nil {
		t.Fatalf("PatchConversationEvent(final_flush): %v", err)
	}

	// Verify in-memory live round state BEFORE restart: MidEventCount MUST be 0, FinalReply MUST exist!
	roundsLive, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-stream-hello",
	}))
	if err != nil {
		t.Fatalf("ListRounds(live): %v", err)
	}
	if len(roundsLive.Msg.GetRounds()) != 1 {
		t.Fatalf("expected 1 round, got %d", len(roundsLive.Msg.GetRounds()))
	}
	r0 := roundsLive.Msg.GetRounds()[0]
	if r0.GetMidEventCount() != 0 {
		t.Fatalf("expected MidEventCount=0 after streaming final flush, got %d", r0.GetMidEventCount())
	}
	if r0.GetFinalReply() == nil || r0.GetFinalReply().GetTitle() != replyText || r0.GetFinalReply().GetIsStreaming() {
		t.Fatalf("unexpected FinalReply on live round: %+v", r0.GetFinalReply())
	}

	// 3. Close server (writes rounds.idx checkpoint) and cold-boot a fresh Engine to simulate page reload / restart!
	closeServer1()

	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	roundsCold, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "conv-stream-hello",
	}))
	if err != nil {
		t.Fatalf("ListRounds(cold): %v", err)
	}
	if len(roundsCold.Msg.GetRounds()) != 1 {
		t.Fatalf("expected 1 round after cold reload, got %d", len(roundsCold.Msg.GetRounds()))
	}
	rc0 := roundsCold.Msg.GetRounds()[0]
	if rc0.GetMidEventCount() != 0 {
		t.Fatalf("expected MidEventCount=0 after cold reload, got %d", rc0.GetMidEventCount())
	}
	if rc0.GetFinalReply() == nil || rc0.GetFinalReply().GetTitle() != replyText || rc0.GetFinalReply().GetIsStreaming() {
		t.Fatalf("unexpected FinalReply after cold reload: %+v", rc0.GetFinalReply())
	}

	evRes, err := cli2.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "conv-stream-hello",
		RoundId:        roundID,
	}))
	if err != nil {
		t.Fatalf("GetRoundEvents(cold): %v", err)
	}
	// GetRoundEvents excludes final reply (`excludeFinal=true`), so for a pure [user -> assistant] round, mid-events MUST be 0!
	if len(evRes.Msg.GetEvents()) != 0 {
		t.Fatalf("expected 0 mid-events in GetRoundEvents for pure reply turn, got %d: %+v",
			len(evRes.Msg.GetEvents()), evRes.Msg.GetEvents())
	}
}
