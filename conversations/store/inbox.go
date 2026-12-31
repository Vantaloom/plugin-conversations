package store

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

// The conversation inbox is the prompt queue: everything not yet handed to the agent (scheduled sends, user
// interjections waiting for the agent's next step, plugin notices). It lives in the conversation manifest, so
// it survives reloads and restarts; delivering an item takes it out and records it as a flow event.

const (
	QueuedKindScheduled    = "scheduled"
	QueuedKindInterjection = "interjection"
	QueuedKindNotice       = "notice"
)

var (
	ErrInvalidQueuedKind  = errors.New("invalid queued item kind")
	ErrQueuedItemNotFound = errors.New("queued item not found")
)

func normalizeQueuedKind(kind string) (string, error) {
	switch k := strings.TrimSpace(kind); k {
	case "", QueuedKindScheduled:
		return QueuedKindScheduled, nil
	case QueuedKindInterjection, QueuedKindNotice:
		return k, nil
	default:
		return "", ErrInvalidQueuedKind
	}
}

func cloneTrigger(t *conversationsv1.SendTrigger) *conversationsv1.SendTrigger {
	if t == nil || strings.TrimSpace(t.GetKind()) == "" {
		return nil
	}
	return proto.Clone(t).(*conversationsv1.SendTrigger)
}

// mutateQueue applies fn to the queue under the entry locks, bumps the queue revision when fn reports a change,
// persists the manifest and broadcasts the new queue.
func (e *Engine) mutateQueue(convID string, fn func(q []*conversationsv1.QueuedPromptItem) ([]*conversationsv1.QueuedPromptItem, bool, error)) (uint64, []*conversationsv1.QueuedPromptItem, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return 0, nil, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	if ce.deleted {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return 0, nil, ErrConversationNotFound
	}
	if ce.header.GetReadOnly() {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return 0, nil, ErrReadOnlyConversation
	}
	next, changed, err := fn(ce.queued)
	if err != nil {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return 0, nil, err
	}
	if changed {
		ce.queued = next
		ce.header.QueueRevision++
		ce.header.Revision++
	}
	qRev := ce.header.GetQueueRevision()
	snap := cloneQueuedSlice(ce.queued)
	ce.mu.Unlock()
	if changed {
		if err := writeManifestLocked(ce, false); err != nil {
			ce.dirtyManifest = true
			ce.writeMu.Unlock()
			return 0, nil, err
		}
		ce.dirtyManifest = false
	}
	ce.writeMu.Unlock()
	if changed {
		e.broadcastQueueUpdated(convID, qRev, snap)
	}
	return qRev, snap, nil
}

// AppendQueuedPrompt adds one item at the end of the inbox (server-assigned id, no CAS).
func (e *Engine) AppendQueuedPrompt(convID string, item *conversationsv1.QueuedPromptItem) (*conversationsv1.QueuedPromptItem, uint64, []*conversationsv1.QueuedPromptItem, error) {
	if item == nil {
		return nil, 0, nil, ErrInvalidQueuedKind
	}
	kind, err := normalizeQueuedKind(item.GetKind())
	if err != nil {
		return nil, 0, nil, err
	}
	text, _ := arena.NormalizeLF(item.GetContent())
	added := &conversationsv1.QueuedPromptItem{
		Id:              GenerateID("q"),
		Content:         text,
		Attachments:     cloneAttachments(item.GetAttachments()),
		CreatedAtUnixMs: time.Now().UnixMilli(),
		Kind:            kind,
		Trigger:         cloneTrigger(item.GetTrigger()),
		Source:          strings.TrimSpace(item.GetSource()),
		SourceLabel:     strings.TrimSpace(item.GetSourceLabel()),
	}
	// Receipts live in the same manifest as the queue, even after a take.
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, 0, nil, ErrConversationNotFound
	}
	qRev, snap, err := e.mutateQueue(convID, func(q []*conversationsv1.QueuedPromptItem) ([]*conversationsv1.QueuedPromptItem, bool, error) {
		if id := item.GetId(); kind == QueuedKindNotice && strings.HasPrefix(id, "mail-") && len(id) <= 100 {
			if prior, ok := ce.receipts[id]; ok {
				added.Id = prior
				return q, false, nil
			}
			if ce.receipts == nil {
				ce.receipts = map[string]string{}
			}
			ce.receipts[id] = added.Id
		}
		return append(slices.Clone(q), added), true, nil
	})
	if err != nil {
		return nil, 0, nil, err
	}
	// The user's interjection is sent the moment it is written (the agent reads it at its next step, L65 clock).
	if kind == QueuedKindInterjection {
		e.noteUserPrompt(convID)
	}
	return proto.Clone(added).(*conversationsv1.QueuedPromptItem), qRev, snap, nil
}

// UpdateQueuedTrigger replaces one item's trigger (nil / empty kind = no condition, never fires).
func (e *Engine) UpdateQueuedTrigger(convID, id string, trigger *conversationsv1.SendTrigger) (uint64, []*conversationsv1.QueuedPromptItem, error) {
	return e.mutateQueue(convID, func(q []*conversationsv1.QueuedPromptItem) ([]*conversationsv1.QueuedPromptItem, bool, error) {
		out := cloneQueuedSlice(q)
		for _, it := range out {
			if it.GetId() == id {
				it.Trigger = cloneTrigger(trigger)
				return out, true, nil
			}
		}
		return nil, false, ErrQueuedItemNotFound
	})
}

// TakeQueuedPrompts removes items from the inbox atomically (by ids, else by kinds) and, with recordEvents,
// records them as flow events:
//   - roundID set (delivered into a running round): user items become in-round user messages, notices become
//     system notes of that round;
//   - roundID empty (they start a new turn): the first user item is a normal user message (the round lead) and
//     the rest join its round; with no user item the first notice is a wake-anchor system note leading the round.
func (e *Engine) TakeQueuedPrompts(convID string, ids, kinds []string, recordEvents bool, roundID string) ([]*conversationsv1.QueuedPromptItem, []*conversationsv1.ConversationEventItem, uint64, []*conversationsv1.QueuedPromptItem, error) {
	var taken []*conversationsv1.QueuedPromptItem
	qRev, snap, err := e.mutateQueue(convID, func(q []*conversationsv1.QueuedPromptItem) ([]*conversationsv1.QueuedPromptItem, bool, error) {
		rest := make([]*conversationsv1.QueuedPromptItem, 0, len(q))
		for _, it := range q {
			kind, _ := normalizeQueuedKind(it.GetKind())
			match := slices.Contains(ids, it.GetId()) || (len(ids) == 0 && slices.Contains(kinds, kind))
			if match {
				c := proto.Clone(it).(*conversationsv1.QueuedPromptItem)
				c.Kind = kind
				taken = append(taken, c)
				continue
			}
			rest = append(rest, it)
		}
		return rest, len(taken) > 0, nil
	})
	if err != nil || len(taken) == 0 || !recordEvents {
		return taken, nil, qRev, snap, err
	}
	events, err := e.recordTakenItems(convID, taken, strings.TrimSpace(roundID))
	return taken, events, qRev, snap, err
}

func (e *Engine) recordTakenItems(convID string, items []*conversationsv1.QueuedPromptItem, roundID string) ([]*conversationsv1.ConversationEventItem, error) {
	var userItems, notices []*conversationsv1.QueuedPromptItem
	for _, it := range items {
		if it.GetKind() == QueuedKindNotice {
			notices = append(notices, it)
		} else {
			userItems = append(userItems, it)
		}
	}
	var events []*conversationsv1.ConversationEventItem
	if roundID == "" && len(userItems) > 0 {
		lead := userItems[0]
		userItems = userItems[1:]
		_, ev, _, err := e.SendMessage(&conversationsv1.SendMessageRequest{
			ConversationId: convID,
			Text:           lead.GetContent(),
			Source:         lead.GetKind(),
			Attachments:    lead.GetAttachments(),
		})
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
		roundID = ev.GetRoundId()
	}
	if len(userItems) > 0 {
		// The user's own messages handed over inside a running round are prompts too (the lead went through SendMessage).
		defer e.noteUserPrompt(convID)
	}
	for _, it := range userItems {
		payload, _ := json.Marshal(map[string]any{"source": it.GetKind(), "inRound": true})
		ev, _, err := e.AppendEvent(&conversationsv1.AppendConversationEventRequest{
			ConversationId: convID,
			Event: &conversationsv1.ConversationEventItem{
				Id:              GenerateID("u"),
				RoundId:         roundID,
				Kind:            "user",
				Title:           it.GetContent(),
				Status:          "done",
				Attachments:     it.GetAttachments(),
				PayloadJson:     string(payload),
				CreatedAtUnixMs: time.Now().UnixMilli(),
			},
		})
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	for _, it := range notices {
		id := GenerateID("note")
		lead := roundID == ""
		if lead {
			roundID = id
		}
		// A notice that starts a turn is a wake-up ("bg-wake" leads its round in the workbench); one handed over
		// into a running turn is just a notice line inside that round.
		noteKind, label := "notice", "通知"
		if lead {
			noteKind, label = "bg-wake", "唤醒"
		}
		title := it.GetSourceLabel()
		fields := map[string]any{"source": it.GetSource(), "notice": true, "noteKind": noteKind}
		// Messages between agents (a sub-agent and its caller), sub-agent reports and watchdog nudges read as mail:
		// who sent it, on which channel (the workbench's mail bubble).
		if channel := mailChannelOfSource(it.GetSource()); channel != "" {
			fields["noteKind"] = "mail"
			fields["mailChannel"] = channel
			fields["mailFrom"] = it.GetSourceLabel()
			label = "来信"
			title = mailSubject(it.GetContent())
		}
		payload, _ := json.Marshal(fields)
		ev, _, err := e.AppendEvent(&conversationsv1.AppendConversationEventRequest{
			ConversationId: convID,
			Event: &conversationsv1.ConversationEventItem{
				Id:              id,
				RoundId:         roundID,
				Kind:            "system-note",
				ActionLabel:     label,
				Title:           title,
				Detail:          it.GetContent(),
				Status:          "done",
				WakeAnchor:      lead,
				PayloadJson:     string(payload),
				CreatedAtUnixMs: time.Now().UnixMilli(),
			},
			FullDetail: it.GetContent(),
		})
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	return events, nil
}

func cloneAttachments(in []*conversationsv1.ConversationAttachment) []*conversationsv1.ConversationAttachment {
	out := make([]*conversationsv1.ConversationAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, proto.Clone(a).(*conversationsv1.ConversationAttachment))
	}
	return out
}

// mailChannelOfSource maps the inbox sources that are agent mail to the workbench's mail channels.
func mailChannelOfSource(source string) string {
	switch source {
	case "agent-mail", "subagent-mail":
		return "direct"
	case "subagent-report":
		return "reports"
	case "watchdog":
		return "watchdog"
	}
	return ""
}

// mailSubject is a mail row's one-line subject: the first non-empty line of the message, shortened.
func mailSubject(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if r := []rune(line); len(r) > 60 {
				return string(r[:60]) + "…"
			}
			return line
		}
	}
	return ""
}
