package service

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

func TestAgentCommandsLiveThenCached(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := context.Background()

	none, err := h.ListAgentCommands(ctx, connect.NewRequest(&acphostv1.ListAgentCommandsRequest{ConversationId: "c0", RuntimeId: "vantaloom"}))
	if err != nil || none.Msg.GetSource() != "none" {
		t.Fatalf("none = %+v, %v", none, err)
	}
	// Before the agent ever reported, /plan is offered already.
	if cmds := none.Msg.GetCommands(); len(cmds) != 1 || cmds[0].GetName() != acp.TurnModePlan || cmds[0].GetInputHint() == "" {
		t.Fatalf("none commands = %+v", cmds)
	}

	sess := fakeLiveSession(h, "c1", false)
	sess.runtimeID = "vantaloom"
	sess.recordAgentCommands([]acp.AvailableCommand{
		{Name: "/compact", Description: "压缩", Input: &acp.AvailableCommandInput{Hint: "关注点"}},
		{Name: "  "},
	})
	live, err := h.ListAgentCommands(ctx, connect.NewRequest(&acphostv1.ListAgentCommandsRequest{ConversationId: "c1"}))
	if err != nil || live.Msg.GetSource() != "live" || len(live.Msg.GetCommands()) != 1 ||
		live.Msg.GetCommands()[0].GetName() != "compact" || live.Msg.GetCommands()[0].GetInputHint() != "关注点" {
		t.Fatalf("live = %+v, %v", live, err)
	}

	cached, err := h.ListAgentCommands(ctx, connect.NewRequest(&acphostv1.ListAgentCommandsRequest{ConversationId: "c2", RuntimeId: "vantaloom"}))
	if err != nil || cached.Msg.GetSource() != "cached" || len(cached.Msg.GetCommands()) != 1 {
		t.Fatalf("cached = %+v, %v", cached, err)
	}
}
