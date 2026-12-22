package service_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/service"
	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// A sub-agent conversation keeps its parent, the parent event that dispatched it and (for a mirror of an external
// agent's sub-agent) its read-only mark across a restart; a read-only mirror takes only the host's sub-agent prompt.
func TestSubagentConversationLinkAndReadOnlyMirror(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: root})

	parent, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{Title: "parent"}))
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	parentID := parent.Msg.GetConversation().GetId()
	mirror, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		Title:                "explore the repo",
		ParentConversationId: parentID,
		ParentEventId:        "tc-r1-1-toolu_1",
		ReadOnly:             true,
	}))
	if err != nil {
		t.Fatalf("create mirror: %v", err)
	}
	mirrorID := mirror.Msg.GetConversation().GetId()

	if _, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: mirrorID, Text: "hello", Source: "user",
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("user message into a read-only mirror: want FailedPrecondition, got %v", err)
	}
	if _, err := cli.AppendQueuedPrompt(ctx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
		Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, ConversationId: mirrorID,
		Item: &conversationsv1.QueuedPromptItem{Kind: "interjection", Content: "hi"},
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("interjection into a read-only mirror: want FailedPrecondition, got %v", err)
	}
	sent, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: mirrorID, Text: "Explore the repo and list the packages.", Source: "subagent",
	}))
	if err != nil {
		t.Fatalf("host writes the sub-agent prompt: %v", err)
	}
	if sent.Msg.GetRound().GetRoundId() == "" {
		t.Fatal("the sub-agent prompt opens a round")
	}
	cleanup()

	// After a restart the link and the read-only mark come back from the manifest.
	h, err := service.NewHandler(store.Options{RootDir: root})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer h.Close()
	got, err := h.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{ConversationId: mirrorID}))
	if err != nil {
		t.Fatalf("get mirror after restart: %v", err)
	}
	c := got.Msg.GetConversation()
	if c.GetParentConversationId() != parentID || c.GetParentEventId() != "tc-r1-1-toolu_1" || !c.GetReadOnly() {
		t.Fatalf("link lost across restart: parent=%q event=%q readOnly=%v", c.GetParentConversationId(), c.GetParentEventId(), c.GetReadOnly())
	}
	if _, err := h.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: mirrorID, Text: "again", Source: "user",
	})); !errors.Is(err, store.ErrReadOnlyConversation) && connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("read-only survives restart: got %v", err)
	}
}
