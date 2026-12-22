package service

import (
	"context"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Conversation inbox RPCs (see store/inbox.go): take, append, retarget.

func (h *Handler) TakeQueuedPrompts(
	_ context.Context,
	req *connect.Request[conversationsv1.TakeQueuedPromptsRequest],
) (*connect.Response[conversationsv1.TakeQueuedPromptsResponse], error) {
	m := req.Msg
	taken, events, qRev, q, err := h.eng.TakeQueuedPrompts(m.GetConversationId(), m.GetIds(), m.GetKinds(), m.GetRecordEvents(), m.GetRoundId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.TakeQueuedPromptsResponse{
		Taken:         taken,
		Events:        events,
		QueueRevision: qRev,
		Queued:        q,
	}), nil
}

func (h *Handler) AppendQueuedPrompt(
	_ context.Context,
	req *connect.Request[conversationsv1.AppendQueuedPromptRequest],
) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error) {
	item, qRev, q, err := h.eng.AppendQueuedPrompt(req.Msg.GetConversationId(), req.Msg.GetItem())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.AppendQueuedPromptResponse{Item: item, QueueRevision: qRev, Queued: q}), nil
}

func (h *Handler) UpdateQueuedTrigger(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateQueuedTriggerRequest],
) (*connect.Response[conversationsv1.UpdateQueuedTriggerResponse], error) {
	qRev, q, err := h.eng.UpdateQueuedTrigger(req.Msg.GetConversationId(), req.Msg.GetId(), req.Msg.GetTrigger())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.UpdateQueuedTriggerResponse{QueueRevision: qRev, Queued: q}), nil
}
