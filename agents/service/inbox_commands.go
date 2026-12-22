package service

import (
	"context"
	"log"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// A command typed while the agent works (G2, docs/research/v3-roadmap-2026-12/G-batch-2026-12-11-should.md): an
// interjection whose text starts with "/<a command the agent or Vantaloom offers>" is not handed to the running turn
// as text (a command means nothing in the middle of a turn). Interjections queued before it go first, as usual; when
// it is the first thing waiting, the turn is cut at that step (the end of a tool call, where interjections are read),
// and once the cut turn has settled the command runs as the next message: /compact through the host's compaction,
// any other command as a new turn the agent (or the host's /plan) executes. A command the user retracts in time
// never cuts anything.

// inboxCommandName is the command an inbox text runs ("" = plain text, not a known command).
func (s *managedACPSession) inboxCommandName(text string) string {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "/") {
		return ""
	}
	fields := strings.Fields(t)
	name := strings.TrimPrefix(fields[0], "/")
	if name == "" {
		return ""
	}
	if strings.EqualFold(name, "compact") {
		return "compact"
	}
	for _, c := range append(vantaloomProvidedCommands(), s.knownCommands()...) {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(c.Name), "/"), name) {
			return strings.ToLower(name)
		}
	}
	return ""
}

// commandReader is what tells a conversation's commands: its live session, else (no agent started yet) the commands its
// agent announced last time.
func (h *Handler) commandReader(convID, runtimeID string) *managedACPSession {
	h.sessMu.Lock()
	s := h.sessions[convID]
	h.sessMu.Unlock()
	if s != nil {
		return s
	}
	return &managedACPSession{host: h, conversationID: convID, runtimeID: runtimeID}
}

// splitAtCommand reads the queue in order: the interjections before the first command (they go as usual) and that
// command's item ("" = no command waiting).
func (s *managedACPSession) splitAtCommand(queued []*conversationsv1.QueuedPromptItem) (before []string, commandID string) {
	for _, it := range queued {
		if it.GetKind() != inboxKindInterjection {
			continue
		}
		if s.inboxCommandName(it.GetContent()) != "" {
			return before, it.GetId()
		}
		before = append(before, it.GetId())
	}
	return before, ""
}

// cutForCommand stops the running turn at this step so the waiting command runs next (once per turn).
func (s *managedACPSession) cutForCommand(itemID string) {
	s.mu.Lock()
	if s.commandCut != "" {
		s.mu.Unlock()
		return
	}
	s.commandCut = itemID
	s.mu.Unlock()
	go s.cancelActiveTurn()
}

// takeCommandCut is the command a cut turn was stopped for ("" = the turn was not cut for a command).
func (s *managedACPSession) takeCommandCut() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.commandCut
	s.commandCut = ""
	return id
}

// runInboxCommand runs a waiting command as the next message. Reports whether something was started.
func (h *Handler) runInboxCommand(s *managedACPSession, itemID string) bool {
	queued, err := h.readInbox(context.Background(), s.conversationID)
	if err != nil {
		log.Printf("[acp-host] inbox command: read %s: %v", s.conversationID, err)
		return false
	}
	var item *conversationsv1.QueuedPromptItem
	for _, it := range queued {
		if it.GetId() == itemID {
			item = it
		}
	}
	if item == nil {
		return false // retracted meanwhile
	}
	if s.inboxCommandName(item.GetContent()) != "compact" {
		if err := h.startTurnFromInbox(s.conversationID, []string{itemID}); err != nil {
			log.Printf("[acp-host] inbox command: start %s: %v", s.conversationID, err)
			return false
		}
		return true
	}
	if !h.takeCompactCommand(s.conversationID, itemID) {
		return false
	}
	template, err := h.turnTemplate(s.conversationID)
	if err != nil {
		log.Printf("[acp-host] inbox command: template %s: %v", s.conversationID, err)
		return false
	}
	go func() {
		_, err := h.CompactSession(context.Background(), connect.NewRequest(&acphostv1.CompactSessionRequest{
			Meta:             &commonv1.CommandMeta{TargetNodeId: "local", Qos: commonv1.QosTier_QOS_TIER_P0_INTERACTIVE},
			ConversationId:   s.conversationID,
			RuntimeId:        template.GetRuntimeId(),
			WorkspaceRoots:   template.GetWorkspaceRoots(),
			ModelId:          template.GetModelId(),
			ModeId:           template.GetModeId(),
			Effort:           template.GetEffort(),
			TrackMode:        template.GetTrackMode(),
			LaunchConfigJson: template.GetLaunchConfigJson(),
			CommandText:      strings.TrimSpace(item.GetContent()),
		}))
		if err != nil {
			log.Printf("[acp-host] inbox command: compact %s: %v", s.conversationID, err)
		}
	}()
	return true
}

// takeCompactCommand takes a /compact off the inbox for the host's compaction, which writes the command as its
// round's user message — so it is taken without a row of its own (that would show the command twice).
func (h *Handler) takeCompactCommand(convID, itemID string) bool {
	if err := h.dropInbox(context.Background(), convID, []string{itemID}); err != nil {
		log.Printf("[acp-host] inbox command: take %s: %v", convID, err)
		return false
	}
	return true
}
