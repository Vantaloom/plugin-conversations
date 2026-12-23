package service

import (
	"context"
	"strings"

	"vantaloom.dev/sdk/go/acp"
)

// An agent restarted with the safe-prompt relay (Claude Code, Antigravity: a rollback, changed launch settings, a
// restart of Vantaloom) has not seen the conversation yet; it is handed over with the first message after the
// restart. Normally the history goes in front of that message. An agent recognises its own commands (`/<skill>`,
// `/goal`, a custom command) only at the very start of a message, though — with the history in front, the command
// would reach the model as plain text. So when the message leads with a command the agent announced, the history is
// handed over first as an exchange of its own (the agent only acknowledges it; nothing of it shows in the flow), and the
// message then goes untouched.

// handoffAckPrompt follows the history when it is handed over on its own.
const handoffAckPrompt = "This is the conversation so far in this session (the agent process was restarted and starts from this record). Keep it as your context for the next message. Reply with ONLY the word OK and do NOT call any tools."

// withHandoff puts the pending history in front of the prompt, or — when the prompt leads with one of the agent's
// commands — hands it over on its own first and leaves the prompt as it is.
func (s *managedACPSession) withHandoff(ctx context.Context, prompt string) (string, error) {
	handoff := strings.TrimSpace(s.takePendingHandoffPreamble())
	if handoff == "" {
		return prompt, nil
	}
	if !s.leadsWithAgentCommand(prompt) {
		return handoff + "\n\n" + prompt, nil
	}
	if err := s.handOverHistorySilently(ctx, handoff); err != nil {
		s.mu.Lock()
		s.pendingHandoffPreamble = handoff // still due
		s.mu.Unlock()
		return "", err
	}
	return prompt, nil
}

// leadsWithAgentCommand: the text starts with "/name" and the agent announced a command of that name.
func (s *managedACPSession) leadsWithAgentCommand(text string) bool {
	m := turnCommandHead.FindStringSubmatch(text)
	if m == nil {
		return false
	}
	for _, c := range s.knownCommands() {
		if strings.EqualFold(c.Name, m[1]) {
			return true
		}
	}
	return false
}

// handOverHistorySilently sends the history as a prompt of its own; while it runs the projector drops what the agent
// streams (its "OK"), so the flow shows only the user's message and the command's own outcome.
func (s *managedACPSession) handOverHistorySilently(ctx context.Context, handoff string) error {
	s.mu.Lock()
	s.handingOverHistory = true
	sid := s.acpSessionID
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.handingOverHistory = false
		s.mu.Unlock()
	}()
	var res acp.SessionPromptResult
	return s.peer.Call(ctx, acp.MethodSessionPrompt, acp.SessionPromptParams{
		SessionID: sid,
		Prompt:    []acp.ContentBlock{acp.TextBlock(handoff + "\n\n" + handoffAckPrompt)},
	}, &res)
}
