package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

const (
	inboxKindScheduled    = "scheduled"
	inboxKindInterjection = "interjection"
	inboxKindNotice       = "notice"
)

// inboxState is the host's in-memory view per conversation (persistent truth is the queue).
type inboxState struct {
	mu          sync.Mutex
	interrupted map[string]bool                        // the last turn was stopped by the user
	lastTurnEnd map[string]time.Time                   // when the last turn settled
	lastReq     map[string]*acphostv1.StartTurnRequest // template for host-started turns
	fired       map[string]map[string]bool             // scheduled ids whose condition was met mid-turn
	timers      map[string]map[string]*time.Timer      // armed delay triggers
	matchers    map[string]map[string]string           // output_match patterns per item id
	starting    map[string]map[*startingTurn]struct{}  // StartTurn calls not yet registered as the active turn
	timerLease  func()                                 // releases the kernel lease held while any timer is armed
}

func newInboxState() *inboxState {
	return &inboxState{
		interrupted: map[string]bool{},
		lastTurnEnd: map[string]time.Time{},
		lastReq:     map[string]*acphostv1.StartTurnRequest{},
		fired:       map[string]map[string]bool{},
		timers:      map[string]map[string]*time.Timer{},
		matchers:    map[string]map[string]string{},
		starting:    map[string]map[*startingTurn]struct{}{},
	}
}

// startingTurn is a StartTurn call whose turn is not the active one yet: reading the record, listing tools, launching
// the agent, waiting for the turn before it. ctx ends when the conversation is stopped meanwhile.
type startingTurn struct {
	ctx  context.Context
	stop context.CancelFunc
}

func (t *startingTurn) stopped() bool { return t.ctx.Err() != nil }

// markTurnStarting: registered is called once the turn is the active one (or will not be).
func (h *Handler) markTurnStarting(convID string) (t *startingTurn, registered func()) {
	t = &startingTurn{}
	t.ctx, t.stop = context.WithCancel(context.Background())
	if h.inbox == nil {
		return t, func() {}
	}
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	if h.inbox.starting[convID] == nil {
		h.inbox.starting[convID] = map[*startingTurn]struct{}{}
	}
	h.inbox.starting[convID][t] = struct{}{}
	return t, func() {
		h.inbox.mu.Lock()
		defer h.inbox.mu.Unlock()
		delete(h.inbox.starting[convID], t)
		if len(h.inbox.starting[convID]) == 0 {
			delete(h.inbox.starting, convID)
		}
	}
}

// stopStartingTurns stops what is on its way to being a turn, reporting whether there was anything.
func (h *Handler) stopStartingTurns(convID string) bool {
	if h.inbox == nil {
		return false
	}
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	for t := range h.inbox.starting[convID] {
		t.stop()
	}
	return len(h.inbox.starting[convID]) > 0
}

// turnStoppedInStart settles a turn that was stopped before it became the active one.
func (h *Handler) turnStoppedInStart(convID string) {
	if h.conversationBusy(convID) {
		return // another turn has taken over
	}
	h.holdWakes(convID) // the start may have lifted the stop's hold
	h.setConversationRunning(convID, false, false)
	h.subagentTurnEnded(convID, nil, true, "")
}

func inboxEligible(convID string) bool {
	return strings.TrimSpace(convID) != "" && !strings.HasPrefix(convID, "_probe_models_")
}

func (h *Handler) firedIDs(convID string) []string {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	var ids []string
	for id := range h.inbox.fired[convID] {
		ids = append(ids, id)
	}
	return ids
}

func (h *Handler) forgetFired(convID string, ids []string) {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	for _, id := range ids {
		delete(h.inbox.fired[convID], id)
	}
}

func (h *Handler) takeInbox(ctx context.Context, convID, roundID string, kinds, ids []string) ([]*conversationsv1.QueuedPromptItem, []*conversationsv1.ConversationEventItem, error) {
	if h.convClient == nil || !inboxEligible(convID) {
		return nil, nil, nil
	}
	var taken []*conversationsv1.QueuedPromptItem
	var events []*conversationsv1.ConversationEventItem
	take := func(byKinds, byIDs []string) error {
		if len(byKinds) == 0 && len(byIDs) == 0 {
			return nil
		}
		tCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := h.convClient.TakeQueuedPrompts(tCtx, connect.NewRequest(&conversationsv1.TakeQueuedPromptsRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
			Ids:            byIDs,
			Kinds:          byKinds,
			RecordEvents:   true,
			RoundId:        roundID,
		}))
		if err != nil {
			return err
		}
		taken = append(taken, res.Msg.GetTaken()...)
		events = append(events, res.Msg.GetEvents()...)
		if roundID == "" && len(res.Msg.GetEvents()) > 0 {
			roundID = res.Msg.GetEvents()[0].GetRoundId()
		}
		h.syncInboxSchedule(convID, res.Msg.GetQueued())
		return nil
	}
	if err := take(nil, ids); err != nil {
		return nil, nil, err
	}
	if err := take(kinds, nil); err != nil {
		return taken, events, err
	}
	var gone []string
	for _, it := range taken {
		gone = append(gone, it.GetId())
	}
	h.forgetFired(convID, gone)
	return taken, events, nil
}

func (h *Handler) dropInbox(ctx context.Context, convID string, ids []string) error {
	if h.convClient == nil || !inboxEligible(convID) || len(ids) == 0 {
		return nil
	}
	tCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := h.convClient.TakeQueuedPrompts(tCtx, connect.NewRequest(&conversationsv1.TakeQueuedPromptsRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Ids:            ids,
	}))
	if err != nil {
		return err
	}
	h.syncInboxSchedule(convID, res.Msg.GetQueued())
	h.forgetFired(convID, ids)
	return nil
}

func formatInboxForRunningTurn(items []*conversationsv1.QueuedPromptItem) string {
	var user []string
	var blocks []string
	for _, it := range items {
		switch it.GetKind() {
		case inboxKindNotice:
			blocks = append(blocks, formatNotice(it))
		default:
			user = append(user, "<message>\n"+strings.TrimSpace(it.GetContent())+attachmentLines(it)+"\n</message>")
		}
	}
	if len(user) > 0 {
		blocks = append([]string{"<system-reminder>\nThe user sent this while you were working (user interjection). Read it now and take it into account from here on; it does not stop what you are doing unless it says so.\n\n" +
			strings.Join(user, "\n") + "\n</system-reminder>"}, blocks...)
	}
	return strings.Join(blocks, "\n\n")
}

func formatInboxForNewTurn(items []*conversationsv1.QueuedPromptItem) string {
	var parts []string
	var notices []string
	for _, it := range items {
		if it.GetKind() == inboxKindNotice {
			notices = append(notices, formatNotice(it))
			continue
		}
		parts = append(parts, strings.TrimSpace(it.GetContent()))
	}
	return strings.TrimSpace(strings.Join(append(parts, notices...), "\n\n"))
}

func inboxPromptAttachments(items []*conversationsv1.QueuedPromptItem) []*acphostv1.PromptAttachment {
	var out []*acphostv1.PromptAttachment
	for _, it := range items {
		if it.GetKind() == inboxKindNotice {
			continue
		}
		for _, a := range it.GetAttachments() {
			out = append(out, &acphostv1.PromptAttachment{
				Label:    a.GetLabel(),
				Name:     a.GetName(),
				MimeType: a.GetMimeType(),
				Path:     a.GetLocalPath(),
				Size:     a.GetByteLength(),
				Width:    a.GetImageDimensions().GetWidth(),
				Height:   a.GetImageDimensions().GetHeight(),
			})
		}
	}
	return out
}

func formatNotice(it *conversationsv1.QueuedPromptItem) string {
	label := strings.TrimSpace(it.GetSourceLabel())
	if label == "" {
		label = strings.TrimSpace(it.GetSource())
	}
	return formatNoticeText(label, it.GetContent())
}

func formatNoticeText(label, content string) string {
	return "<system-reminder>\n" + strings.TrimSpace(label) + ":\n" + strings.TrimSpace(content) + "\n</system-reminder>"
}

func noticeLabel(ev *conversationsv1.ConversationEventItem) (string, bool) {
	var p struct {
		Notice bool   `json:"notice"`
		Source string `json:"source"`
	}
	if json.Unmarshal([]byte(ev.GetPayloadJson()), &p) != nil || !p.Notice {
		return "", false
	}
	if label := strings.TrimSpace(ev.GetTitle()); label != "" {
		return label, true
	}
	return strings.TrimSpace(p.Source), true
}

func attachmentLines(it *conversationsv1.QueuedPromptItem) string {
	return storedAttachmentLines(it.GetAttachments())
}

func storedAttachmentLines(atts []*conversationsv1.ConversationAttachment) string {
	var lines []string
	for _, a := range atts {
		p := strings.TrimSpace(a.GetLocalPath())
		if p == "" {
			continue
		}
		label := ""
		if l := strings.TrimSpace(a.GetLabel()); l != "" {
			label = "[" + l + "] "
		}
		lines = append(lines, fmt.Sprintf("- %s%q (%s) at %s", label, a.GetName(), formatBytes(a.GetByteLength()), p))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n<attachments>\nAttached files, in this conversation's downloads folder (read them with your file tools; images included):\n" +
		strings.Join(lines, "\n") + "\n</attachments>"
}

func (h *Handler) inboxForUserTurn(ctx context.Context, req *acphostv1.StartTurnRequest) *acphostv1.StartTurnRequest {
	convID := req.GetConversationId()
	if !inboxEligible(convID) {
		return req
	}
	h.inbox.mu.Lock()
	delete(h.inbox.interrupted, convID)
	h.inbox.lastReq[convID] = req.CloneVT()
	h.inbox.mu.Unlock()
	if h.paused(convID) {
		h.setPaused(convID, false)
	}
	reader := h.commandReader(convID, req.GetRuntimeId())
	if reader.inboxCommandName(req.GetPromptText()) != "" {
		return req
	}
	kinds := []string{inboxKindInterjection, inboxKindNotice}
	ids := h.firedIDs(convID)
	if queued, qErr := h.readInbox(ctx, convID); qErr == nil {
		if before, commandID := reader.splitAtCommand(queued); commandID != "" {
			kinds = []string{inboxKindNotice}
			ids = append(ids, before...)
		}
	}
	taken, _, err := h.takeInbox(ctx, convID, req.GetRoundId(), kinds, ids)
	if err != nil || len(taken) == 0 {
		return req
	}
	out := req.CloneVT()
	out.PromptText = strings.TrimSpace(req.GetPromptText()) + "\n\n" + formatInboxForRunningTurn(taken)
	return out
}

func (s *managedACPSession) handleInboxTake(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.InboxTakeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	s.mu.Lock()
	ts := s.activeTurn
	roundID := ""
	closed := false
	if ts != nil {
		roundID = ts.roundID
		closed = ts.inboxClosed || s.handingOverHistory
	}
	s.mu.Unlock()
	if ts == nil || closed || s.host.paused(s.conversationID) {
		return acp.InboxTakeResult{}, nil
	}
	fired := s.host.firedIDs(s.conversationID)
	kinds := []string{inboxKindInterjection, inboxKindNotice}
	ids := fired
	if queued, qErr := s.host.readInbox(ctx, s.conversationID); qErr == nil {
		if before, commandID := s.splitAtCommand(queued); commandID != "" {
			if len(before) == 0 {
				s.cutForCommand(commandID)
				return acp.InboxTakeResult{}, nil
			}
			kinds = []string{inboxKindNotice}
			ids = append(append([]string(nil), fired...), before...)
		}
	}
	taken, events, err := s.host.takeInbox(ctx, s.conversationID, roundID, kinds, ids)
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "inbox: " + err.Error()}
	}
	if len(taken) == 0 {
		return acp.InboxTakeResult{}, nil
	}
	prevEff, appliedEff, effSwitched := s.trySwitchEffortOnInterjectionTake(ctx, taken)
	return acp.InboxTakeResult{
		Text:   formatInboxForRunningTurn(taken),
		Count:  len(taken),
		TakeID: s.rememberTakeWithEffort(taken, events, fired, effSwitched, prevEff, appliedEff),
	}, nil
}
