package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// The agent's own background tasks (G7, user decision 2026-12-11: they belong in the background-commands panel too).
// An external agent runs some commands in the background with its own tools (Claude Code's Bash run_in_background /
// Monitor, Codex's background terminals); Vantaloom's process supervisor never sees them. The host asks the live
// session's agent (`_vantaloom/tasks/list`, `_vantaloom/tasks/stop`); an agent that has no such tasks or does not
// know the methods simply lists none. A conversation whose agent is not running has none either (they ended with it).

func (h *Handler) liveSession(convID string) *managedACPSession {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	s := h.sessions[strings.TrimSpace(convID)]
	if s == nil || s.isClosed() {
		return nil
	}
	return s
}

func (h *Handler) ListAgentTasks(ctx context.Context, req *connect.Request[acphostv1.ListAgentTasksRequest]) (*connect.Response[acphostv1.ListAgentTasksResponse], error) {
	s := h.liveSession(req.Msg.GetConversationId())
	if s == nil {
		return connect.NewResponse(&acphostv1.ListAgentTasksResponse{}), nil
	}
	s.mu.Lock()
	sid := s.acpSessionID
	s.mu.Unlock()
	if sid == "" {
		return connect.NewResponse(&acphostv1.ListAgentTasksResponse{}), nil
	}
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var res acp.AgentTasksListResult
	if err := s.peer.Call(cCtx, acp.MethodVantaloomTasksList, acp.AgentTasksListParams{SessionID: sid}, &res); err != nil {
		var rpcErr *acp.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeMethodNotFound {
			return connect.NewResponse(&acphostv1.ListAgentTasksResponse{}), nil
		}
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("list the agent's background tasks: %w", err))
	}
	out := &acphostv1.ListAgentTasksResponse{}
	for _, t := range res.Tasks {
		out.Tasks = append(out.Tasks, &acphostv1.AgentTask{
			TaskId: t.ID, Command: t.Command, Purpose: t.Purpose, Kind: t.Kind, Running: t.Running, Status: t.Status,
			StartedAtUnixMs: t.StartedAtUnixMs, EndedAtUnixMs: t.EndedAtUnixMs, HasOutput: t.HasOutput,
		})
	}
	return connect.NewResponse(out), nil
}

func (h *Handler) StopAgentTask(ctx context.Context, req *connect.Request[acphostv1.StopAgentTaskRequest]) (*connect.Response[acphostv1.StopAgentTaskResponse], error) {
	taskID := strings.TrimSpace(req.Msg.GetTaskId())
	if taskID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("task_id is required"))
	}
	s := h.liveSession(req.Msg.GetConversationId())
	if s == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("这个会话的智能体没有在运行，它的后台任务已经随它结束"))
	}
	s.mu.Lock()
	sid := s.acpSessionID
	s.mu.Unlock()
	cCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var res acp.AgentTasksStopResult
	if err := s.peer.Call(cCtx, acp.MethodVantaloomTasksStop, acp.AgentTasksStopParams{SessionID: sid, TaskID: taskID}, &res); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("stop the agent's background task: %w", err))
	}
	return connect.NewResponse(&acphostv1.StopAgentTaskResponse{Stopped: res.Stopped}), nil
}

// ReadAgentTaskOutput is the end of a background task's output, read by the live session's adapter (H8). Not running:
// the agent's tasks ended with it; an agent that cannot read output says so (no made-up text).
func (h *Handler) ReadAgentTaskOutput(ctx context.Context, req *connect.Request[acphostv1.ReadAgentTaskOutputRequest]) (*connect.Response[acphostv1.ReadAgentTaskOutputResponse], error) {
	taskID := strings.TrimSpace(req.Msg.GetTaskId())
	if taskID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("task_id is required"))
	}
	s := h.liveSession(req.Msg.GetConversationId())
	if s == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("这个会话的智能体没有在运行，它的后台任务已经随它结束"))
	}
	s.mu.Lock()
	sid := s.acpSessionID
	s.mu.Unlock()
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var res acp.AgentTaskOutputResult
	err := s.peer.Call(cCtx, acp.MethodVantaloomTasksOutput, acp.AgentTaskOutputParams{SessionID: sid, TaskID: taskID, TailBytes: int(req.Msg.GetTailBytes())}, &res)
	if err != nil {
		var rpcErr *acp.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeMethodNotFound {
			return nil, connect.NewError(connect.CodeUnimplemented, errors.New("这个智能体不提供后台任务的输出"))
		}
		if errors.As(err, &rpcErr) {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New(rpcErr.Message))
		}
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("read the agent's task output: %w", err))
	}
	return connect.NewResponse(&acphostv1.ReadAgentTaskOutputResponse{Text: res.Text, Truncated: res.Truncated}), nil
}
