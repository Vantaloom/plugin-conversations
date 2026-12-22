package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// L75 danger reflection, the per-agent half. builtin.danger-reflection owns the prompt, the parsing and the rounds;
// acp-host knows which agent runs the conversation and asks it over the ACP extension
// `_vantaloom/danger_reflection/ask`; each adapter answers it its own way (canReflectLocked). An agent that cannot
// answers "unsupported"; the caller then falls back to the guardrail window.

const defaultReflectionTimeout = 90 * time.Second

func (h *Handler) AskPendingCallReflection(ctx context.Context, req *connect.Request[acphostv1.AskPendingCallReflectionRequest]) (*connect.Response[acphostv1.AskPendingCallReflectionResponse], error) {
	msg := req.Msg
	if strings.TrimSpace(msg.GetConversationId()) == "" || strings.TrimSpace(msg.GetQuestion()) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and question are required"))
	}
	out := &acphostv1.AskPendingCallReflectionResponse{}
	sess := h.liveSession(msg.GetConversationId())
	if sess == nil {
		out.UnsupportedReason = "这个会话此刻没有在运行的智能体"
		return connect.NewResponse(out), nil
	}
	sess.mu.Lock()
	sid, peer, kind := sess.acpSessionID, sess.peer, sess.baseRuntimeID
	canReflect := sess.canReflectLocked()
	question := reflectionQuestionLocked(sess, msg)
	sess.mu.Unlock()
	if !canReflect {
		out.UnsupportedReason = fmt.Sprintf("%s 智能体不支持危险反思", firstNonEmptyString(kind, "这个"))
		return connect.NewResponse(out), nil
	}
	timeout := time.Duration(msg.GetTimeoutMs()) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultReflectionTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// One reflection at a time per conversation; the wait counts toward this round's time.
	release, err := sess.reflectionSlot.acquire(cctx)
	if err != nil {
		if ctx.Err() != nil {
			out.Stopped = true
		} else {
			out.Error = fmt.Sprintf("反思超时（%d 秒，在等同一会话里的上一次反思）", int(timeout.Seconds()))
		}
		return connect.NewResponse(out), nil
	}
	defer release()
	var res acp.DangerReflectionResult
	err = peer.Call(cctx, acp.MethodVantaloomDangerReflection, acp.DangerReflectionParams{
		SessionID: sid, ToolCallID: msg.GetToolCallId(), Question: question, MaxOutputBytes: int(msg.GetMaxOutputBytes()),
		TimeoutMs: int(timeout.Milliseconds()),
	}, &res)
	switch {
	case ctx.Err() != nil:
		out.Stopped = true
		return connect.NewResponse(out), nil
	case err != nil && errors.Is(cctx.Err(), context.DeadlineExceeded):
		out.Error = fmt.Sprintf("反思超时（%d 秒）", int(timeout.Seconds()))
		return connect.NewResponse(out), nil
	case err != nil:
		out.Error = err.Error()
		return connect.NewResponse(out), nil
	}
	out.ReplyText = res.Text
	out.Error = res.Error
	out.UnsupportedReason = res.Unsupported
	for _, c := range res.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, &acphostv1.ReflectionToolCall{Name: c.Name, ArgumentsJson: c.Arguments})
	}
	if res.Usage != nil {
		out.InputTokens, out.OutputTokens, out.CachedReadTokens = res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.CachedReadTokens
	}
	return connect.NewResponse(out), nil
}

// canReflectLocked: this session's agent can be asked a reflection (s.mu held) — it advertised the ACP extension in
// initialize. Each agent's own way sits behind that one method in its adapter (L75 phase 3): Vantaloom and pi natively
// (same prefix, one appended message, nothing kept), Claude Code by an official `--resume --fork-session` copy, Codex
// by the app-server's `thread/sample` (an ephemeral fork it makes itself), Antigravity by ACP `session/fork`. An agent
// that did not advertise it answers "unsupported" and the gate opens the guardrail window instead.
func (s *managedACPSession) canReflectLocked() bool {
	return acp.AgentSupportsDangerReflection(s.agentCaps) && s.peer != nil && s.acpSessionID != ""
}

// reflectionQuestionLocked picks the question shape the agent asked for (s.mu held): a fork-based agent cannot add the
// 「裁决」 tool to its tool list, so it gets the question with the tool described at its end.
func reflectionQuestionLocked(s *managedACPSession, msg *acphostv1.AskPendingCallReflectionRequest) string {
	if acp.AgentWantsVerdictToolQuestion(s.agentCaps) && strings.TrimSpace(msg.GetQuestionVerdictTool()) != "" {
		return msg.GetQuestionVerdictTool()
	}
	return msg.GetQuestion()
}

// reflectionSlot admits one reflection at a time (a buffered channel used as a lock that honours the context).
type reflectionSlot struct {
	once sync.Once
	ch   chan struct{}
}

func (r *reflectionSlot) acquire(ctx context.Context) (func(), error) {
	r.once.Do(func() { r.ch = make(chan struct{}, 1) })
	select {
	case r.ch <- struct{}{}:
		return func() { <-r.ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Tool-call phases builtin.danger-reflection may set (the canvas colours the row by them; the status line says
// 「正在反思 <命令>」 while reflecting).
var reflectionPhases = map[string]bool{"": true, "reflecting": true, "reflected": true, "reflection-cancelled": true}

// MarkToolCallPhase sets a tool call's phase on its row (the event's tool_phase). acp-host writes tool-call events,
// so it is the one that knows the event id and keeps the phase across the call's later updates.
func (h *Handler) MarkToolCallPhase(_ context.Context, req *connect.Request[acphostv1.MarkToolCallPhaseRequest]) (*connect.Response[acphostv1.MarkToolCallPhaseResponse], error) {
	msg := req.Msg
	phase := strings.TrimSpace(msg.GetPhase())
	if !reflectionPhases[phase] {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unknown tool phase %q", phase))
	}
	sess := h.liveSession(msg.GetConversationId())
	if sess == nil {
		return connect.NewResponse(&acphostv1.MarkToolCallPhaseResponse{}), nil
	}
	sess.mu.Lock()
	if phase == "reflecting" && !sess.canReflectLocked() {
		// No reflection will run on this agent (it answers "unsupported"): the row does not flash yellow on the way to the
		// guardrail window.
		sess.mu.Unlock()
		return connect.NewResponse(&acphostv1.MarkToolCallPhaseResponse{}), nil
	}
	var tc *trackedToolEvent
	if ts := sess.activeTurn; ts != nil {
		tc = ts.openTools[msg.GetToolCallId()]
	}
	if tc == nil {
		tc, _ = sess.closedTool(msg.GetToolCallId())
	}
	evID := ""
	if tc != nil {
		evID = tc.eventID
	} else if sess.activeTurn != nil {
		// The row is not there yet (a permission request may come before the agent announces the call): it takes the
		// phase when it appears (project_tool_events.go).
		if sess.pendingPhases == nil {
			sess.pendingPhases = map[string]string{}
		}
		if phase == "" {
			delete(sess.pendingPhases, msg.GetToolCallId())
		} else {
			sess.pendingPhases[msg.GetToolCallId()] = phase
		}
	}
	sess.mu.Unlock()
	if evID == "" {
		return connect.NewResponse(&acphostv1.MarkToolCallPhaseResponse{}), nil
	}
	h.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: sess.conversationID,
		EventId:        evID,
		ToolPhase:      &phase,
	})
	return connect.NewResponse(&acphostv1.MarkToolCallPhaseResponse{Marked: true}), nil
}
