package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

var tokenSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func sanitizeToken(s string) string {
	s = tokenSanitizeRe.ReplaceAllString(strings.TrimSpace(s), "_")
	if s == "" {
		return "x"
	}
	return s
}

func planCardEventID(convID, roundID string) string {
	return fmt.Sprintf("tm-plan-%s-%s", sanitizeToken(convID), sanitizeToken(roundID))
}

func goalEventID(convID, roundID string) string {
	return fmt.Sprintf("tm-goal-%s-%s", sanitizeToken(convID), sanitizeToken(roundID))
}

func mapTaskStatusToGoalStatus(status string) string {
	switch status {
	case StatusActive:
		return "active"
	case StatusPaused:
		return "paused"
	case StatusBlocked:
		return "blocked"
	case StatusBudgetLimited:
		return "budget_limited"
	case StatusComplete:
		return "complete"
	default:
		return "cleared"
	}
}

// upsertGoalSnapshotEvent writes or updates the round's L81 goal row (`kind: "plan"` + `goal` snapshot) so the
// conversation flow and round header display the breathing goal ring micro-animation (L82 §10).
func (s *Service) upsertGoalSnapshotEvent(ctx context.Context, rec *taskRecord, roundID string) {
	if s.convs == nil || rec == nil || strings.TrimSpace(roundID) == "" {
		return
	}
	evID := goalEventID(rec.ConversationID, roundID)
	goalStatus := mapTaskStatusToGoalStatus(rec.Status)
	objective := strings.TrimSpace(rec.Objective)
	if objective == "" {
		unfinished, doneCount := rec.counts()
		if unfinished+doneCount > 0 {
			objective = fmt.Sprintf("任务模式（未完成 %d / 已归档 %d）", unfinished, doneCount)
		} else {
			objective = "任务模式"
		}
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"goal": map[string]any{
			"id":        "task-mode",
			"objective": objective,
			"status":    goalStatus,
		},
	})
	payloadStr := string(payloadBytes)
	statusDone := "done"
	notStreaming := false
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := s.convs.PatchConversationEvent(cctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: rec.ConversationID,
		EventId:        evID,
		Title:          &objective,
		Status:         &statusDone,
		IsStreaming:    &notStreaming,
		PayloadJson:    &payloadStr,
		FinalFlush:     true,
	}))
	if err != nil {
		_, _ = s.convs.AppendConversationEvent(cctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: rec.ConversationID,
			Event: &conversationsv1.ConversationEventItem{
				Id:              evID,
				RoundId:         roundID,
				Kind:            "plan",
				ActionLabel:     "目标",
				Title:           objective,
				Status:          statusDone,
				CreatedAtUnixMs: s.now().UnixMilli(),
				PayloadJson:     payloadStr,
			},
		}))
	}
}

// upsertPlanCardEvent writes or updates one artifact-styled Plan Card event per round (`kind: "task-mode-plan"`)
// whenever the two-part plan is recorded or updated in that round (L82 §4).
func (s *Service) upsertPlanCardEvent(ctx context.Context, rec *taskRecord, roundID string) {
	if s.convs == nil || rec == nil || strings.TrimSpace(roundID) == "" {
		return
	}
	evID := planCardEventID(rec.ConversationID, roundID)
	title := strings.TrimSpace(rec.Objective)
	if title == "" {
		title = "任务计划"
	}
	unfinished, doneCount := rec.counts()
	payloadBytes, _ := json.Marshal(map[string]any{
		"taskModePlan": map[string]any{
			"objective":         title,
			"framework":         rec.Plan.Framework,
			"decisionsAndNotes": rec.Plan.DecisionsAndNotes,
			"unfinishedCount":   unfinished,
			"doneCount":         doneCount,
			"status":            rec.Status,
		},
	})
	payloadStr := string(payloadBytes)
	detail := strings.TrimSpace(rec.Plan.Framework)
	statusDone := "done"
	notStreaming := false
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := s.convs.PatchConversationEvent(cctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: rec.ConversationID,
		EventId:        evID,
		Title:          &title,
		Detail:         &detail,
		Status:         &statusDone,
		IsStreaming:    &notStreaming,
		PayloadJson:    &payloadStr,
		FinalFlush:     true,
	}))
	if err != nil {
		_, _ = s.convs.AppendConversationEvent(cctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: rec.ConversationID,
			Event: &conversationsv1.ConversationEventItem{
				Id:              evID,
				RoundId:         roundID,
				Kind:            "plugin:task-mode-plan",
				Title:           title,
				Detail:          detail,
				Status:          statusDone,
				CreatedAtUnixMs: s.now().UnixMilli(),
				PayloadJson:     payloadStr,
			},
		}))
	}
}

// appendContinuationDividerEvent writes the single round-cutting divider row ("任务模式自动续跑") between rounds when
// Phase 2 fork reflection decides to continue (L82 §11). Using `kind: "system-note"` + `noteKind: "bg-wake"` +
// `WakeAnchor: true` cuts a clean visual round without swallowing the previous round's final reply.
func (s *Service) appendContinuationDividerEvent(ctx context.Context, convID, runtimeID, reason string, seq uint32) string {
	nextRoundID := fmt.Sprintf("tm-cont-%s-%d-%d", sanitizeToken(convID), seq, s.now().UnixMilli())
	if s.convs == nil {
		return nextRoundID
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"noteKind": "bg-wake",
		"source":   "task-mode-continue",
		"reason":   reason,
	})
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, _ = s.convs.AppendConversationEvent(cctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Event: &conversationsv1.ConversationEventItem{
			Id:              nextRoundID,
			RoundId:         nextRoundID,
			Kind:            "system-note",
			ActionLabel:     "目标",
			Title:           "任务模式自动续跑",
			Detail:          reason,
			Status:          "done",
			WakeAnchor:      true,
			ModelLabel:      runtimeID,
			CreatedAtUnixMs: s.now().UnixMilli(),
			PayloadJson:     string(payloadBytes),
		},
	}))
	return nextRoundID
}
