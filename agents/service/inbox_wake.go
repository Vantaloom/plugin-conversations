package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func wakesAfterUserStop(source string) bool {
	return source == "subagent-report" || source == "subagent-mail"
}

func (h *Handler) noteUserStop(convID string) {
	h.holdWakes(convID)
	if h.isManaged(convID) {
		h.setPaused(convID, true)
	}
}

func (h *Handler) holdWakes(convID string) {
	h.inbox.mu.Lock()
	h.inbox.interrupted[convID] = true
	h.inbox.mu.Unlock()
}

func (h *Handler) afterTurnSettled(convID string, template *acphostv1.StartTurnRequest) bool {
	if !inboxEligible(convID) || h.convClient == nil || h.paused(convID) {
		return false
	}
	h.inbox.mu.Lock()
	if h.inbox.interrupted[convID] {
		h.inbox.mu.Unlock()
		return false
	}
	h.inbox.lastTurnEnd[convID] = time.Now()
	if template != nil {
		saved := template.CloneVT()
		// Never persist machine/mount grants in `lastReq`: woken turns must re-read authoritative grants from `conversations` so revocations are enforced immediately (`H-14`).
		saved.AccessibleMachineIds = nil
		saved.RemoteWorkspaces = nil
		h.inbox.lastReq[convID] = saved
	}
	h.inbox.mu.Unlock()

	queued, err := h.readInbox(context.Background(), convID)
	if err != nil {
		return false
	}
	if started, handled := h.handOverAroundCommand(convID, queued); handled {
		return started
	}
	ids := h.armAgentDoneTriggers(convID, queued)
	for _, it := range queued {
		if k := it.GetKind(); k == inboxKindInterjection || k == inboxKindNotice {
			ids = append(ids, it.GetId())
		}
	}
	ids = append(ids, h.firedIDs(convID)...)
	if len(ids) == 0 {
		return false
	}
	return h.startTurnFromInbox(convID, ids) == nil
}

func (h *Handler) handOverAroundCommand(convID string, queued []*conversationsv1.QueuedPromptItem) (started, handled bool) {
	h.sessMu.Lock()
	s := h.sessions[convID]
	h.sessMu.Unlock()
	if s == nil {
		return false, false
	}
	before, commandID := s.splitAtCommand(queued)
	if commandID == "" {
		return false, false
	}
	if len(before) == 0 {
		return h.runInboxCommand(s, commandID), true
	}
	return h.startTurnFromInbox(convID, before) == nil, true
}

func (h *Handler) handOverWaiting(convID string) bool {
	if !inboxEligible(convID) || h.convClient == nil || h.conversationBusy(convID) {
		return false
	}
	h.inbox.mu.Lock()
	held := h.inbox.interrupted[convID]
	h.inbox.mu.Unlock()
	if held {
		return false
	}
	queued, err := h.readInbox(context.Background(), convID)
	if err != nil {
		log.Printf("[acp-host] inbox: read %s: %v", convID, err)
		return false
	}
	if started, handled := h.handOverAroundCommand(convID, queued); handled {
		return started
	}
	var ids []string
	for _, it := range queued {
		if k := it.GetKind(); k == inboxKindInterjection || k == inboxKindNotice {
			ids = append(ids, it.GetId())
		}
	}
	ids = append(ids, h.firedIDs(convID)...)
	if len(ids) == 0 {
		return false
	}
	if err := h.startTurnFromInbox(convID, ids); err != nil {
		log.Printf("[acp-host] inbox: hand over %s: %v", convID, err)
		return false
	}
	return true
}

func (h *Handler) readInbox(ctx context.Context, convID string) ([]*conversationsv1.QueuedPromptItem, error) {
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil {
		return nil, err
	}
	queued := res.Msg.GetQueued()
	for _, it := range queued {
		if it.GetKind() == "" {
			it.Kind = inboxKindScheduled
		}
	}
	return queued, nil
}

func (h *Handler) startTurnFromInbox(convID string, ids []string) error {
	return h.startInboxTurn(convID, ids, false)
}

var errInboxHeld = errors.New("automatic wake stopped")

func (h *Handler) startInboxTurn(convID string, ids []string, scheduled bool) error {
	if h.paused(convID) {
		return errors.New("automatic wake paused")
	}
	if h.conversationClosed(convID) {
		return errConversationClosed
	}
	// Cover the handoff itself: Stop and rollback must see the wake even
	// before StartTurn registers it. A scheduled send has its own trigger.
	lk := h.convMutationLock(convID)
	lk.Lock()
	starting, release := h.markTurnStarting(convID)
	lk.Unlock()
	defer release()
	defer starting.stop()
	h.inbox.mu.Lock()
	held := h.inbox.interrupted[convID]
	h.inbox.mu.Unlock()
	if held && !scheduled {
		return errInboxHeld
	}
	template, err := h.turnTemplate(convID)
	if err != nil {
		return err
	}
	taken, events, err := h.takeInbox(starting.ctx, convID, "", nil, slices.Compact(slices.Sorted(slices.Values(ids))))
	if err != nil {
		return err
	}
	if len(taken) == 0 || len(events) == 0 {
		return errors.New("inbox: nothing to hand over")
	}
	req := template.CloneVT()
	req.RoundId = events[0].GetRoundId()
	req.PromptText = formatInboxForNewTurn(taken)
	req.Attachments = inboxPromptAttachments(taken)
	req.WaitUntilComplete = false
	req.Meta = &commonv1.CommandMeta{TargetNodeId: "local", Qos: commonv1.QosTier_QOS_TIER_P0_INTERACTIVE}
	_, err = h.StartTurn(hostStartedTurn(starting.ctx), connect.NewRequest(req))
	return err
}

func (h *Handler) turnTemplate(convID string) (*acphostv1.StartTurnRequest, error) {
	h.inbox.mu.Lock()
	last := h.inbox.lastReq[convID]
	h.inbox.mu.Unlock()
	if last != nil {
		return h.withNextTurnSettings(convID, last.CloneVT()), nil
	}
	gCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil {
		return nil, err
	}
	c := res.Msg.GetConversation()
	if strings.TrimSpace(c.GetRuntime()) == "" {
		return nil, fmt.Errorf("inbox: conversation %s has no agent to start", convID)
	}
	return h.withNextTurnSettings(convID, &acphostv1.StartTurnRequest{
		ConversationId:       convID,
		RuntimeId:            c.GetRuntime(),
		WorkspaceRoots:       c.GetWorkspaceRoots(),
		RemoteWorkspaces:     c.GetRemoteWorkspaces(),
		AccessibleMachineIds: c.GetAccessibleMachineIds(),
		ModelId:              c.GetActiveModelId(),
		ModeId:               c.GetActiveModeId(),
		Effort:               c.GetActiveEffort(),
		TrackMode:            trackModeFromRecord(c.GetTrackMode()),
		LaunchConfigJson:     c.GetLaunchConfigJson(),
	}), nil
}

func trackModeFromRecord(track string) acphostv1.AgentTrackMode {
	switch strings.TrimSpace(track) {
	case "official":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	case "direct":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT
	case "custom", "gateway":
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	default:
		return acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED
	}
}

func (h *Handler) conversationBusy(convID string) bool {
	if h.inbox != nil {
		h.inbox.mu.Lock()
		starting := len(h.inbox.starting[convID]) > 0
		h.inbox.mu.Unlock()
		if starting {
			return true
		}
	}
	h.sessMu.Lock()
	sess := h.sessions[convID]
	launching := h.launchCancels[convID] != nil
	h.sessMu.Unlock()
	if launching {
		return true
	}
	if sess == nil || sess.isClosed() {
		return false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.activeTurn != nil || sess.compacting || sess.taskModeEvalCancel != nil
}

func (h *Handler) WakeConversation(ctx context.Context, req *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	text := strings.TrimSpace(req.Msg.GetText())
	if !inboxEligible(convID) || text == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and text are required"))
	}
	if h.conversationClosed(convID) {
		return nil, dropWakeOfClosed(convID, req.Msg.GetSource())
	}
	// When a remote child sub-agent pushes its end report while its parent's foreground `spawn_subagent` call is
	// still awaiting `rec.waiter`, deliver directly to `rec.waiter` so the tool call unblocks immediately without
	// leaving a duplicate queued inbox message.
	if strings.TrimSpace(req.Msg.GetSource()) == "subagent-report" &&
		h.consumeForegroundRemoteSubagentReport(convID, strings.TrimSpace(req.Msg.GetSourceLabel()), text) {
		return connect.NewResponse(&acphostv1.WakeConversationResponse{Delivery: "foreground"}), nil
	}
	if h.convClient == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("conversations service unavailable"))
	}
	aCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.AppendQueuedPrompt(aCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Item: &conversationsv1.QueuedPromptItem{
			Id:          req.Msg.GetMessageId(),
			Kind:        inboxKindNotice,
			Content:     text,
			Source:      strings.TrimSpace(req.Msg.GetSource()),
			SourceLabel: strings.TrimSpace(req.Msg.GetSourceLabel()),
		},
	}))
	if err != nil {
		return nil, err
	}
	if req.Msg.GetMessageId() != "" {
		if req.Msg.Source == "subagent-report" && req.Msg.SenderConversationId != "" {
			if err := h.recordManagedReport(req.Msg); err != nil {
				return nil, err
			}
		}
		h.markManaged()
		present := false
		for _, item := range res.Msg.GetQueued() {
			if item.Id == res.Msg.GetItem().GetId() {
				present = true
				break
			}
		}
		if !present {
			return connect.NewResponse(&acphostv1.WakeConversationResponse{MessageId: req.Msg.MessageId, Delivery: "received"}), nil
		}
	}
	if h.paused(convID) {
		return connect.NewResponse(&acphostv1.WakeConversationResponse{MessageId: req.Msg.MessageId, Delivery: "held"}), nil
	}
	if req.Msg.GetHold() {
		delivery := "held"
		if h.conversationBusy(convID) {
			delivery = "next_step"
		}
		return connect.NewResponse(&acphostv1.WakeConversationResponse{MessageId: req.Msg.MessageId, Delivery: delivery}), nil
	}
	delivery, err := h.dispatchIdleInbox(convID, []string{res.Msg.GetItem().GetId()}, !h.isManaged(convID) && wakesAfterUserStop(req.Msg.GetSource()))
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("wake: could not start a turn: %w", err))
	}
	return connect.NewResponse(&acphostv1.WakeConversationResponse{MessageId: req.Msg.MessageId, Delivery: delivery}), nil
}

func (h *Handler) dispatchIdleInbox(convID string, ids []string, overrideStop bool) (string, error) {
	if h.conversationBusy(convID) {
		return "next_step", nil
	}
	h.inbox.mu.Lock()
	held := h.inbox.interrupted[convID] && !overrideStop
	if overrideStop {
		delete(h.inbox.interrupted, convID)
	}
	h.inbox.mu.Unlock()
	if held {
		return "held", nil
	}
	if err := h.startTurnFromInbox(convID, ids); err != nil {
		if errors.Is(err, errInboxHeld) {
			return "held", nil
		}
		return "", err
	}
	return "woke", nil
}
