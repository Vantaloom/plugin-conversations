package service

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// G7: the host lists and stops the agent's own background tasks through the live session's agent; an agent that does
// not know the methods lists none; a conversation whose agent is not running lists none and cannot stop one.
func TestAgentTasksGoThroughTheLiveAgent(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connectAgent := func(convID string, withTasks bool) (stopped *string) {
		sess := fakeLiveSession(h, convID, false)
		sess.acpSessionID = "s-" + convID
		hostIn, agentOut := io.Pipe()
		agentIn, hostOut := io.Pipe()
		sess.peer = acp.NewPeer(hostIn, hostOut)
		agent := acp.NewPeer(agentIn, agentOut)
		var got string
		if withTasks {
			agent.Handle(acp.MethodVantaloomTasksList, func(_ context.Context, raw json.RawMessage) (any, error) {
				var p acp.AgentTasksListParams
				_ = json.Unmarshal(raw, &p)
				if p.SessionID != "s-"+convID {
					t.Errorf("list asked for session %q", p.SessionID)
				}
				return acp.AgentTasksListResult{Tasks: []acp.AgentTaskInfo{{ID: "b1", Command: "npm run dev", Kind: "local_bash", Running: true, StartedAtUnixMs: 42}}}, nil
			})
			agent.Handle(acp.MethodVantaloomTasksStop, func(_ context.Context, raw json.RawMessage) (any, error) {
				var p acp.AgentTasksStopParams
				_ = json.Unmarshal(raw, &p)
				got = p.TaskID
				return acp.AgentTasksStopResult{Stopped: true}, nil
			})
		}
		go func() { _ = sess.peer.Serve(ctx) }()
		go func() { _ = agent.Serve(ctx) }()
		return &got
	}

	stopped := connectAgent("c-tasks", true)
	res, err := h.ListAgentTasks(ctx, connect.NewRequest(&acphostv1.ListAgentTasksRequest{ConversationId: "c-tasks"}))
	if err != nil || len(res.Msg.GetTasks()) != 1 || res.Msg.GetTasks()[0].GetCommand() != "npm run dev" || res.Msg.GetTasks()[0].GetStartedAtUnixMs() != 42 {
		t.Fatalf("list: %v %v", res, err)
	}
	sres, err := h.StopAgentTask(ctx, connect.NewRequest(&acphostv1.StopAgentTaskRequest{ConversationId: "c-tasks", TaskId: "b1"}))
	if err != nil || !sres.Msg.GetStopped() || *stopped != "b1" {
		t.Fatalf("stop: %v %v %q", sres, err, *stopped)
	}

	connectAgent("c-plain", false)
	res, err = h.ListAgentTasks(ctx, connect.NewRequest(&acphostv1.ListAgentTasksRequest{ConversationId: "c-plain"}))
	if err != nil || len(res.Msg.GetTasks()) != 0 {
		t.Fatalf("an agent without the methods lists none: %v %v", res, err)
	}

	res, err = h.ListAgentTasks(ctx, connect.NewRequest(&acphostv1.ListAgentTasksRequest{ConversationId: "c-none"}))
	if err != nil || len(res.Msg.GetTasks()) != 0 {
		t.Fatalf("no live agent lists none: %v %v", res, err)
	}
	if _, err := h.StopAgentTask(ctx, connect.NewRequest(&acphostv1.StopAgentTaskRequest{ConversationId: "c-none", TaskId: "b1"})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("no live agent cannot stop: %v", err)
	}
}
