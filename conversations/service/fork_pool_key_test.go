package service_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// The store does not interpret agents or tracks: a fork stays in its source's connection pool when agent and track
// stay, takes the pool key the caller gives when they change, and is refused when they change without one.
func TestForkConnectionPoolKeyComesFromTheCaller(t *testing.T) {
	ctx := context.Background()
	_, cli, cleanup := setupTestServer(t, store.Options{})
	defer cleanup()

	if _, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:    "conv-pool",
		Title:             "pool",
		Runtime:           "claude-code",
		RuntimeName:       "Claude Code",
		TrackMode:         "official",
		ConnectionPoolKey: "official:claude-code",
	})); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	// "Fork here": same agent, same track, no pool key -> the source's pool.
	same, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "conv-pool",
	}))
	if err != nil {
		t.Fatalf("ForkConversation (same agent and track): %v", err)
	}
	if got := same.Msg.GetConversation().GetConnectionPoolKey(); got != "official:claude-code" {
		t.Fatalf("same-agent fork pool = %q, want the source's official:claude-code", got)
	}

	// Switching agent or track without a pool key is refused, not guessed.
	for _, req := range []*conversationsv1.ForkConversationRequest{
		{SourceConversationId: "conv-pool", TargetRuntime: "codex"},
		{SourceConversationId: "conv-pool", TargetTrackMode: "custom"},
		{SourceConversationId: "conv-pool", TargetRuntime: "vantaloom", TargetTrackMode: "custom"},
	} {
		if _, err := cli.ForkConversation(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("fork to runtime %q track %q without a pool key: got %v, want InvalidArgument",
				req.GetTargetRuntime(), req.GetTargetTrackMode(), err)
		}
	}

	// With the caller's pool key the switch goes through and keeps exactly that key.
	switched, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    "conv-pool",
		TargetRuntime:           "codex",
		TargetTrackMode:         "custom",
		TargetConnectionPoolKey: "gateway",
	}))
	if err != nil {
		t.Fatalf("ForkConversation (switch with pool key): %v", err)
	}
	if got := switched.Msg.GetConversation().GetConnectionPoolKey(); got != "gateway" {
		t.Fatalf("switched fork pool = %q, want gateway", got)
	}
}
