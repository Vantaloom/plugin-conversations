package service

import (
	"context"
	"log"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
)

// TaskModeContinuation is the subset of builtin.task-mode RPCs acp-host calls around turn boundaries (L82 Phase 2).
type TaskModeContinuation interface {
	NotifyTurnStarted(context.Context, *connect.Request[tmv1.NotifyTurnStartedRequest]) (*connect.Response[tmv1.NotifyTurnStartedResponse], error)
	EvaluateTurnEnd(context.Context, *connect.Request[tmv1.EvaluateTurnEndRequest]) (*connect.Response[tmv1.EvaluateTurnEndResponse], error)
}

type autoContinuedTurnKey struct{}

func autoContinuedTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, autoContinuedTurnKey{}, true)
}

func isAutoContinuedTurn(ctx context.Context) bool {
	v, _ := ctx.Value(autoContinuedTurnKey{}).(bool)
	return v
}

func (s *managedACPSession) notifyTaskModeTurnStarted(ctx context.Context, roundID string, autoContinued bool) {
	if s == nil || s.host == nil || s.host.taskMode == nil {
		return
	}
	if skipsCrossAgentCapabilities(s.conversationID, s.trackMode) {
		return
	}
	nctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := s.host.taskMode.NotifyTurnStarted(nctx, connect.NewRequest(&tmv1.NotifyTurnStartedRequest{
		ConversationId: s.conversationID,
		RoundId:        strings.TrimSpace(roundID),
		AutoContinued:  autoContinued,
	}))
	if err != nil && !providerAbsent(err) {
		log.Printf("[acp-host] task-mode NotifyTurnStarted %s: %v", s.conversationID, err)
	}
}

func (s *managedACPSession) stopTaskModeEval() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	cancel := s.taskModeEvalCancel
	s.taskModeEvalCancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// maybeContinueTaskMode evaluates L82 Task Mode state at the end of a turn:
//   - user stop (isCancelled) or turn error updates Task Mode state (pauses on stop, counts errors) without continuing;
//   - a clean turn end with no waiting inbox items runs the fork continuation reflection via builtin.task-mode and,
//     when the reflection says "continue", starts the next turn right away on the newly recorded divider round.
func (h *Handler) maybeContinueTaskMode(
	s *managedACPSession,
	roundID string,
	reqSnap *acphostv1.StartTurnRequest,
	turnErr error,
	isCancelled bool,
	turnDurationMs uint64,
) bool {
	if h == nil || h.taskMode == nil || s == nil || s.isClosed() {
		return false
	}
	if skipsCrossAgentCapabilities(s.conversationID, s.trackMode) {
		return false
	}
	evalCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return false
	}
	s.taskModeEvalCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.taskModeEvalCancel = nil
		s.mu.Unlock()
	}()

	errStr := ""
	if turnErr != nil && !isCancelled {
		errStr = turnErr.Error()
	}
	res, err := h.taskMode.EvaluateTurnEnd(evalCtx, connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
		ConversationId: s.conversationID,
		RoundId:        strings.TrimSpace(roundID),
		RuntimeId:      s.runtimeID,
		Cancelled:      isCancelled,
		TurnError:      errStr,
		TurnDurationMs: turnDurationMs,
	}))
	if err != nil {
		if evalCtx.Err() != nil {
			// User clicked Stop while the reflection was running: notify task-mode once so auto-continue pauses.
			nctx, ncancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = h.taskMode.EvaluateTurnEnd(nctx, connect.NewRequest(&tmv1.EvaluateTurnEndRequest{
				ConversationId: s.conversationID,
				RoundId:        strings.TrimSpace(roundID),
				RuntimeId:      s.runtimeID,
				Cancelled:      true,
				TurnDurationMs: turnDurationMs,
			}))
			ncancel()
		} else if !providerAbsent(err) {
			log.Printf("[acp-host] task-mode EvaluateTurnEnd %s: %v", s.conversationID, err)
		}
		return false
	}
	// If the user sent an interjection while the reflection was running, the user's message takes priority.
	if !s.isClosed() && h.afterTurnSettled(s.conversationID, reqSnap) {
		return true
	}
	if !res.Msg.GetShouldContinue() || s.isClosed() || h.conversationClosed(s.conversationID) {
		return false
	}
	prompt := strings.TrimSpace(res.Msg.GetContinuationPrompt())
	if prompt == "" {
		return false
	}
	var template *acphostv1.StartTurnRequest
	if reqSnap != nil {
		template = h.withNextTurnSettings(s.conversationID, reqSnap.CloneVT())
	} else {
		var tErr error
		template, tErr = h.turnTemplate(s.conversationID)
		if tErr != nil {
			log.Printf("[acp-host] task-mode turn template %s: %v", s.conversationID, tErr)
			return false
		}
	}
	nextReq := template.CloneVT()
	nextReq.RoundId = strings.TrimSpace(res.Msg.GetNextRoundId())
	nextReq.PromptText = prompt
	nextReq.Attachments = nil
	nextReq.WaitUntilComplete = false
	nextReq.Meta = &commonv1.CommandMeta{TargetNodeId: "local", Qos: commonv1.QosTier_QOS_TIER_P0_INTERACTIVE}
	if _, sErr := h.StartTurn(autoContinuedTurn(hostStartedTurn(context.Background())), connect.NewRequest(nextReq)); sErr != nil {
		log.Printf("[acp-host] task-mode start continuation turn %s: %v", s.conversationID, sErr)
		return false
	}
	return true
}
