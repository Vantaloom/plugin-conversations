package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// A take (`_vantaloom/inbox/take`) removes items from the inbox and records them in the flow as read. An agent that
// passes them on to its model in a second step can fail there (Codex: `turn/steer` is refused when the turn has just
// ended). It then returns the take (`_vantaloom/inbox/return`): the read rows are removed, the items go back into the
// inbox as unread, nothing more is handed to that turn, and they go with the next turn (now, if the agent is idle and
// the user did not stop it). Nothing the user sent is lost while the workbench shows it as read.

// maxRememberedTakes bounds the takes a session keeps for a possible return (a return follows its take at once).
const maxRememberedTakes = 16

// inboxTake is one hand-over to the running turn: the items and the flow events that recorded them.
type inboxTake struct {
	id             string
	items          []*conversationsv1.QueuedPromptItem
	eventIDs       []string
	firedIDs       []string // scheduled sends among the items whose condition had been met
	effortSwitched bool
	prevEffort     string
	appliedEffort  string
}

// rememberTake keeps a take for a possible return and names it.
func (s *managedACPSession) rememberTake(taken []*conversationsv1.QueuedPromptItem, events []*conversationsv1.ConversationEventItem, fired []string) string {
	return s.rememberTakeWithEffort(taken, events, fired, false, "", "")
}

func (s *managedACPSession) rememberTakeWithEffort(
	taken []*conversationsv1.QueuedPromptItem,
	events []*conversationsv1.ConversationEventItem,
	fired []string,
	effortSwitched bool,
	prevEffort, appliedEffort string,
) string {
	tk := inboxTake{
		items:          taken,
		effortSwitched: effortSwitched,
		prevEffort:     prevEffort,
		appliedEffort:  appliedEffort,
	}
	for _, ev := range events {
		tk.eventIDs = append(tk.eventIDs, ev.GetId())
	}
	for _, it := range taken {
		for _, f := range fired {
			if it.GetId() == f {
				tk.firedIDs = append(tk.firedIDs, f)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeSeq++
	tk.id = fmt.Sprintf("take-%d", s.takeSeq)
	s.takes = append(s.takes, tk)
	if len(s.takes) > maxRememberedTakes {
		s.takes = s.takes[len(s.takes)-maxRememberedTakes:]
	}
	return tk.id
}

// forgetTake removes and returns a remembered take.
func (s *managedACPSession) forgetTake(id string) (inboxTake, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, tk := range s.takes {
		if tk.id == id {
			s.takes = append(s.takes[:i:i], s.takes[i+1:]...)
			return tk, true
		}
	}
	return inboxTake{}, false
}

// handleInboxReturn answers `_vantaloom/inbox/return`.
func (s *managedACPSession) handleInboxReturn(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.InboxReturnParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	tk, ok := s.forgetTake(strings.TrimSpace(p.TakeID))
	if !ok {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "inbox: unknown take " + p.TakeID}
	}
	log.Printf("[acp-host] inbox: %s returned %d item(s) it could not deliver: %s", s.conversationID, len(tk.items), p.Reason)
	// Nothing more goes into this turn: what arrives now waits for the next one with the returned items.
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil {
		ts.inboxClosed = true
	}
	s.mu.Unlock()
	if err := s.host.putBackInbox(ctx, s.conversationID, tk); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "inbox: put back: " + err.Error()}
	}
	if tk.effortSwitched {
		s.host.rollbackMidTurnEffortSwitch(s, s.conversationID, tk.prevEffort, tk.appliedEffort)
	}
	if !s.host.conversationBusy(s.conversationID) {
		go s.host.handOverWaiting(s.conversationID)
	}
	return map[string]any{}, nil
}

// putBackInbox undoes a take: the rows that showed the items as read go, the items are queued again (a scheduled
// send whose condition was met stays due).
func (h *Handler) putBackInbox(ctx context.Context, convID string, tk inboxTake) error {
	if h.convClient == nil {
		return fmt.Errorf("conversations service unavailable")
	}
	for _, evID := range tk.eventIDs {
		h.removeConvEvent(convID, evID)
	}
	for _, it := range tk.items {
		aCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		res, err := h.convClient.AppendQueuedPrompt(aCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
			Item: &conversationsv1.QueuedPromptItem{
				Kind:        it.GetKind(),
				Content:     it.GetContent(),
				Attachments: it.GetAttachments(),
				Trigger:     it.GetTrigger(),
				Source:      it.GetSource(),
				SourceLabel: it.GetSourceLabel(),
			},
		}))
		cancel()
		if err != nil {
			return err
		}
		for _, f := range tk.firedIDs {
			if f == it.GetId() {
				h.markFired(convID, res.Msg.GetItem().GetId())
			}
		}
	}
	return nil
}
