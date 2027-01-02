package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// ── ConversationsService Event & Status Helpers (`M11`) ──────────────────────

func (h *Handler) appendConvEvent(convID string, ev *conversationsv1.ConversationEventItem, fullDetail string) bool {
	return h.appendConvEventWithIO(convID, ev, fullDetail, "", "")
}

func (h *Handler) appendConvEventWithIO(convID string, ev *conversationsv1.ConversationEventItem, fullDetail, rawInput, rawOutput string) bool {
	if h.convClient == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := h.convClient.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Event:          ev,
		FullDetail:     fullDetail,
		RawInput:       rawInput,
		RawOutput:      rawOutput,
	}))
	return err == nil
}

func (h *Handler) patchConvEvent(req *conversationsv1.PatchConversationEventRequest) bool {
	if h.convClient == nil {
		return false
	}
	req.Meta = &commonv1.CommandMeta{TargetNodeId: "local"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := h.convClient.PatchConversationEvent(ctx, connect.NewRequest(req))
	return err == nil
}

func (h *Handler) removeConvEvent(convID, evID string) {
	if h.convClient == nil || strings.TrimSpace(convID) == "" || strings.TrimSpace(evID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = h.convClient.RemoveConversationEvent(ctx, connect.NewRequest(&conversationsv1.RemoveConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		EventId:        evID,
	}))
}

// showRetry puts an agent's api_retry on the conversation: one event per turn, which counts up.
func (h *Handler) showRetry(convID, roundID, runID, runtimeID, evID string, u acp.NormalizedUpdate) {
	detail := ""
	if u.Content != nil {
		detail = strings.TrimSpace(u.Content.Text)
	}
	if detail == "" {
		detail = strings.TrimSpace(u.Title)
	}
	h.upsertRetryEvent(convID, roundID, runID, runtimeID, evID, detail,
		extractMetaInt(u.Meta, "attempt", "retryAttempt"),
		extractMetaInt(u.Meta, "maxRetries", "retryMax", "max_retries"),
		extractMetaInt(u.Meta, "httpStatus", "errorStatus", "error_status"),
		extractMetaInt(u.Meta, "retryDelayMs", "retry_delay_ms"))
}

func (h *Handler) upsertRetryEvent(
	convID, roundID, runID, runtimeID, evID, detail string,
	attempt, maxRetries, httpStatus, delayMs int,
) {
	if h.convClient == nil || strings.TrimSpace(convID) == "" {
		return
	}
	status := "retried"
	title := "正在重试请求"
	metaStr := ""
	payloadMap := map[string]any{
		"retryAttempt": max(1, attempt),
	}
	if maxRetries > 0 {
		payloadMap["retryMax"] = maxRetries
	}
	if delayMs > 0 {
		payloadMap["retryAtMs"] = time.Now().UnixMilli() + int64(delayMs)
	}
	if httpStatus >= 400 && httpStatus <= 599 && httpStatus != 424 {
		metaStr = fmt.Sprintf("%d", httpStatus)
		payloadMap["httpStatus"] = httpStatus
	}
	payloadBytes, _ := json.Marshal(payloadMap)
	payloadJSON := string(payloadBytes)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	patchReq := &conversationsv1.PatchConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		EventId:        evID,
		Title:          &title,
		Detail:         &detail,
		Status:         &status,
		PayloadJson:    &payloadJSON,
		FinalFlush:     true,
	}
	if metaStr != "" {
		patchReq.MetaLabel = &metaStr
	}
	if _, err := h.convClient.PatchConversationEvent(ctx, connect.NewRequest(patchReq)); err != nil {
		h.appendConvEvent(convID, &conversationsv1.ConversationEventItem{
			Id:              evID,
			RoundId:         roundID,
			RunId:           runID,
			Kind:            "error",
			Title:           title,
			Detail:          detail,
			Status:          status,
			Meta:            metaStr,
			ModelLabel:      runtimeID,
			IsStreaming:     false,
			CreatedAtUnixMs: time.Now().UnixMilli(),
			PayloadJson:     payloadJSON,
		}, detail)
	}
}

// appendPlanEvent records one published plan snapshot (a new event per publish, see turnState.planSeq).
func (h *Handler) appendPlanEvent(convID, roundID, runID, evID, title, status, payloadJSON string) {
	if strings.TrimSpace(status) == "" {
		status = "running"
	}
	if strings.TrimSpace(title) == "" {
		title = "更新计划"
	}
	h.appendConvEvent(convID, &conversationsv1.ConversationEventItem{
		Id:              evID,
		RoundId:         roundID,
		RunId:           runID,
		Kind:            "plan",
		ActionLabel:     "计划",
		Title:           title,
		Status:          status,
		PayloadJson:     payloadJSON,
		CreatedAtUnixMs: time.Now().UnixMilli(),
	}, "")
}

func (h *Handler) setConversationRunning(convID string, running bool, pendingApproval bool) bool {
	return h.updateRunFlags(convID, &running, pendingApproval)
}

func (h *Handler) updateRunFlags(convID string, running *bool, pendingApproval bool) bool {
	if h.convClient == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pendingSource := "acp-host"
	_, err := h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:                  &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:        convID,
		Running:               running,
		PendingApproval:       &pendingApproval,
		PendingApprovalSource: &pendingSource,
	}))
	return err == nil
}
