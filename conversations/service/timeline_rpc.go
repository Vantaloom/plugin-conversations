package service

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func (h *Handler) GetTimelineIndex(
	_ context.Context,
	req *connect.Request[conversationsv1.GetTimelineIndexRequest],
) (*connect.Response[conversationsv1.GetTimelineIndexResponse], error) {
	ticks, err := h.eng.GetTimelineIndex(req.Msg.GetConversationId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.GetTimelineIndexResponse{
		Envelope:       h.readyEnvelope(1),
		ConversationId: req.Msg.GetConversationId(),
		Rounds:         ticks,
		TotalRounds:    uint32(len(ticks)),
	}), nil
}

func (h *Handler) GetRoundPreview(
	_ context.Context,
	req *connect.Request[conversationsv1.GetRoundPreviewRequest],
) (*connect.Response[conversationsv1.GetRoundPreviewResponse], error) {
	res, err := h.eng.GetRoundPreview(req.Msg.GetConversationId(), req.Msg.GetRoundId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ListRounds(
	_ context.Context,
	req *connect.Request[conversationsv1.ListRoundsRequest],
) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	rounds, meta, running, runStartedAt, err := h.eng.ListRounds(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.ListRoundsResponse{
		Envelope:           h.readyEnvelope(1),
		ConversationId:     req.Msg.GetConversationId(),
		Rounds:             rounds,
		PageMeta:           meta,
		Running:            running,
		RunStartedAtUnixMs: runStartedAt,
	}), nil
}

func (h *Handler) GetRoundEvents(
	_ context.Context,
	req *connect.Request[conversationsv1.GetRoundEventsRequest],
) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	evs, meta, err := h.eng.GetRoundEvents(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.GetRoundEventsResponse{
		Envelope:       h.readyEnvelope(1),
		ConversationId: req.Msg.GetConversationId(),
		RoundId:        req.Msg.GetRoundId(),
		Events:         evs,
		PageMeta:       meta,
	}), nil
}

func (h *Handler) ReadConversationBlob(
	_ context.Context,
	req *connect.Request[conversationsv1.ReadConversationBlobRequest],
) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error) {
	res, err := h.eng.ReadBlob(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ManageTimeline(_ context.Context, req *connect.Request[conversationsv1.ManageTimelineRequest]) (*connect.Response[conversationsv1.ManageTimelineResponse], error) {
	if req.Msg.Request == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("missing request"))
	}
	out, e := h.eng.RollbackTimeline(req.Msg.Request)
	if e != nil {
		return nil, mapStoreErr(e)
	}
	h.eng.ResolveConversationWorkspaces(out.GetConversation())
	return connect.NewResponse(&conversationsv1.ManageTimelineResponse{Result: out}), nil
}

func (h *Handler) TruncateAfterRound(
	_ context.Context,
	req *connect.Request[conversationsv1.TruncateAfterRoundRequest],
) (*connect.Response[conversationsv1.TruncateAfterRoundResponse], error) {
	if req.Msg.Action != "" {
		return nil, errors.New("use ManageTimeline")
	}
	conv, err := h.eng.TruncateAfterRound(req.Msg.GetConversationId(), req.Msg.GetRoundId(), req.Msg.GetInclusive())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.TruncateAfterRoundResponse{
		Conversation: conv,
	}), nil
}

func (h *Handler) SendMessage(
	_ context.Context,
	req *connect.Request[conversationsv1.SendMessageRequest],
) (*connect.Response[conversationsv1.SendMessageResponse], error) {
	conv, ev, round, err := h.eng.SendMessage(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.SendMessageResponse{
		Conversation: conv,
		UserEvent:    ev,
		Round:        round,
	}), nil
}

func (h *Handler) SetPromptQueue(
	_ context.Context,
	req *connect.Request[conversationsv1.SetPromptQueueRequest],
) (*connect.Response[conversationsv1.SetPromptQueueResponse], error) {
	rev, q, err := h.eng.SetPromptQueue(req.Msg.GetConversationId(), req.Msg.GetExpectedQueueRevision(), req.Msg.GetQueued())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.SetPromptQueueResponse{
		QueueRevision: rev,
		Queued:        q,
	}), nil
}

func (h *Handler) NudgeQueuedMessage(
	_ context.Context,
	req *connect.Request[conversationsv1.NudgeQueuedMessageRequest],
) (*connect.Response[conversationsv1.NudgeQueuedMessageResponse], error) {
	conv, qRev, q, ev, err := h.eng.NudgeQueuedMessage(req.Msg.GetConversationId(), req.Msg.GetMessageId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.NudgeQueuedMessageResponse{
		Conversation:  conv,
		QueueRevision: qRev,
		Queued:        q,
		UserEvent:     ev,
	}), nil
}

func (h *Handler) StopConversationRun(
	_ context.Context,
	req *connect.Request[conversationsv1.StopConversationRunRequest],
) (*connect.Response[conversationsv1.StopConversationRunResponse], error) {
	conv, err := h.eng.StopConversationRun(req.Msg.GetConversationId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.StopConversationRunResponse{
		Conversation: conv,
	}), nil
}

func (h *Handler) AppendConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.AppendConversationEventRequest],
) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	ev, conv, err := h.eng.AppendEvent(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{
		Event:        ev,
		Conversation: conv,
	}), nil
}

func (h *Handler) PatchConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.PatchConversationEventRequest],
) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	ev, err := h.eng.PatchEvent(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{
		Event: ev,
	}), nil
}

func (h *Handler) RemoveConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.RemoveConversationEventRequest],
) (*connect.Response[conversationsv1.RemoveConversationEventResponse], error) {
	removed, err := h.eng.RemoveEvent(req.Msg.GetConversationId(), req.Msg.GetEventId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.RemoveConversationEventResponse{
		Removed: removed,
	}), nil
}
