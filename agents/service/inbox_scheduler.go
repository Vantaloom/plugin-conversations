package service

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Scheduled sends fire on a condition the user picked (no condition = never):
//   - "delay": delay_ms after an anchor — "set" / "last_sent" (armed_at written by the workbench when the
//     condition is set) or "agent_done" (armed here when a turn ends on its own; right away if the agent is idle);
//   - "output_match": the agent's reply in the current turn contains the pattern.
// A send whose condition is met while the agent works is handed over at its next step (or when the turn ends);
// otherwise it starts a turn. Timers are in memory and rebuilt from the persisted queue (RefreshInbox, every take)
// — and when acp-host starts (RearmInboxAfterRestart: the kernel wakes it at boot, manifest `wakeOnBoot`), so a send
// due while Vantaloom was down goes right away and one still waiting fires on time. While a timer waits, acp-host
// holds a kernel lease: an idle plugin is put to sleep, and its timers would go with it.

// RearmInboxAfterRestart rebuilds the timers and output matchers of every conversation's scheduled sends.
func (h *Handler) RearmInboxAfterRestart(ctx context.Context) error {
	if h.convClient == nil {
		return nil
	}
	res, err := h.convClient.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"}, Page: &commonv1.PageRequest{Limit: 500}, IncludeArchived: true,
	}))
	if err != nil {
		return err
	}
	for _, c := range res.Msg.GetItems() {
		if c.GetQueueRevision() == 0 || c.GetReadOnly() || !inboxEligible(c.GetId()) {
			continue // its inbox never held anything
		}
		queued, err := h.readInbox(ctx, c.GetId())
		if err != nil {
			return err
		}
		if slices.ContainsFunc(queued, func(it *conversationsv1.QueuedPromptItem) bool { return it.GetTrigger() != nil }) {
			h.syncInboxSchedule(c.GetId(), queued)
		}
	}
	return nil
}

// syncTimerLease holds a kernel lease while any scheduled send waits on a timer, and drops it when none does.
func (h *Handler) syncTimerLease() {
	h.inbox.mu.Lock()
	armed := 0
	for _, timers := range h.inbox.timers {
		armed += len(timers)
	}
	var release func()
	acquire := armed > 0 && h.inbox.timerLease == nil
	if armed == 0 && h.inbox.timerLease != nil {
		release, h.inbox.timerLease = h.inbox.timerLease, nil
	}
	h.inbox.mu.Unlock()
	if release != nil {
		release()
	}
	if !acquire {
		return
	}
	lease := h.env.StayAwake("acp.inbox-timers")
	h.inbox.mu.Lock()
	keep := h.inbox.timerLease == nil
	if keep {
		h.inbox.timerLease = lease
	}
	h.inbox.mu.Unlock()
	if !keep {
		lease()
	}
}

func (h *Handler) RefreshInbox(ctx context.Context, req *connect.Request[acphostv1.RefreshInboxRequest]) (*connect.Response[acphostv1.RefreshInboxResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if !inboxEligible(convID) || h.convClient == nil {
		return connect.NewResponse(&acphostv1.RefreshInboxResponse{}), nil
	}
	queued, err := h.readInbox(ctx, convID)
	if err != nil {
		return nil, err
	}
	h.syncInboxSchedule(convID, queued)
	// An interjection sent as the turn was ending finds the agent idle: it starts the next turn now instead of
	// waiting unread for the user's next message.
	h.handOverWaiting(convID)
	return connect.NewResponse(&acphostv1.RefreshInboxResponse{}), nil
}

// syncInboxSchedule makes timers and matchers match the queue: new conditions are armed, removed items forgotten.
func (h *Handler) syncInboxSchedule(convID string, queued []*conversationsv1.QueuedPromptItem) {
	busy := h.conversationBusy(convID)
	present := map[string]bool{}
	var armNow []*conversationsv1.QueuedPromptItem
	var dueNow []string

	h.inbox.mu.Lock()
	timers := h.inbox.timers[convID]
	if timers == nil {
		timers = map[string]*time.Timer{}
		h.inbox.timers[convID] = timers
	}
	matchers := map[string]string{}
	for _, it := range queued {
		kind := it.GetKind()
		if kind != "" && kind != inboxKindScheduled {
			continue
		}
		t := it.GetTrigger()
		if t == nil {
			continue
		}
		id := it.GetId()
		switch t.GetKind() {
		case "output_match":
			if p := strings.TrimSpace(t.GetPattern()); p != "" {
				matchers[id] = p
			}
		case "delay":
			if t.GetArmedAtUnixMs() <= 0 {
				if t.GetAnchor() == "agent_done" && !busy {
					armNow = append(armNow, it)
				}
				continue
			}
			present[id] = true
			fireAt := time.UnixMilli(t.GetArmedAtUnixMs() + max(0, t.GetDelayMs()))
			if old := timers[id]; old != nil {
				old.Stop()
			}
			wait := time.Until(fireAt)
			if wait <= 0 {
				delete(timers, id)
				dueNow = append(dueNow, id)
				continue
			}
			fireID := id
			timers[id] = time.AfterFunc(wait, func() { h.fireScheduled(convID, fireID) })
		}
	}
	for id, tm := range timers {
		if !present[id] {
			tm.Stop()
			delete(timers, id)
		}
	}
	if len(matchers) == 0 {
		delete(h.inbox.matchers, convID)
	} else {
		h.inbox.matchers[convID] = matchers
	}
	ended := h.inbox.lastTurnEnd[convID]
	h.inbox.mu.Unlock()
	h.syncTimerLease()

	for _, it := range armNow {
		at := ended
		if at.IsZero() {
			at = time.Now()
		}
		go h.armTrigger(convID, it, at)
	}
	for _, id := range dueNow {
		go h.fireScheduled(convID, id)
	}
}

// armAgentDoneTriggers arms "delay after the agent is done" conditions at the end of a turn; returns the ids
// whose delay is zero (due now).
func (h *Handler) armAgentDoneTriggers(convID string, queued []*conversationsv1.QueuedPromptItem) []string {
	var due []string
	now := time.Now()
	for _, it := range queued {
		t := it.GetTrigger()
		if (it.GetKind() != "" && it.GetKind() != inboxKindScheduled) || t == nil || t.GetKind() != "delay" || t.GetAnchor() != "agent_done" || t.GetArmedAtUnixMs() > 0 {
			continue
		}
		if t.GetDelayMs() <= 0 {
			due = append(due, it.GetId())
			continue
		}
		h.armTrigger(convID, it, now)
	}
	return due
}

func (h *Handler) armTrigger(convID string, it *conversationsv1.QueuedPromptItem, at time.Time) {
	t := it.GetTrigger().CloneVT()
	t.ArmedAtUnixMs = at.UnixMilli()
	uCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := h.convClient.UpdateQueuedTrigger(uCtx, connect.NewRequest(&conversationsv1.UpdateQueuedTriggerRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Id:             it.GetId(),
		Trigger:        t,
	}))
	if err != nil {
		log.Printf("[acp-host] inbox: arm %s/%s: %v", convID, it.GetId(), err)
		return
	}
	h.syncInboxSchedule(convID, res.Msg.GetQueued())
}

// fireScheduled: a condition was met.
func (h *Handler) fireScheduled(convID, id string) {
	h.inbox.mu.Lock()
	if timers := h.inbox.timers[convID]; timers != nil {
		delete(timers, id)
	}
	h.inbox.mu.Unlock()
	h.syncTimerLease()
	if h.conversationBusy(convID) {
		h.markFired(convID, id)
		return
	}
	if err := h.startInboxTurn(convID, []string{id}, true); err != nil {
		log.Printf("[acp-host] inbox: scheduled send %s/%s: %v", convID, id, err)
	}
}

func (h *Handler) markFired(convID, id string) {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	if h.inbox.fired[convID] == nil {
		h.inbox.fired[convID] = map[string]bool{}
	}
	h.inbox.fired[convID][id] = true
}

func (h *Handler) inboxHasMatchers(convID string) bool {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	return len(h.inbox.matchers[convID]) > 0
}

// checkOutputMatch is fed the running turn's reply so far; matched sends are handed over at the next step.
func (h *Handler) checkOutputMatch(convID, reply string) {
	h.inbox.mu.Lock()
	var hit []string
	for id, pattern := range h.inbox.matchers[convID] {
		if strings.Contains(reply, pattern) {
			hit = append(hit, id)
			delete(h.inbox.matchers[convID], id)
		}
	}
	h.inbox.mu.Unlock()
	for _, id := range hit {
		h.markFired(convID, id)
	}
}
