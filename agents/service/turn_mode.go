package service

import (
	"fmt"
	"regexp"
	"strings"

	"vantaloom.dev/sdk/go/acp"
)

// A message that starts with a turn-mode command the agent announced (acp.PlanTurnCommand: "/plan <task>") runs that
// turn in the mode: the head is cut off the text the agent gets and the mode goes on the prompt's
// `_meta["vantaloom/turnMode"]`. The user's message keeps the head (the flow shows it as the command chip). A command of
// that name without the marker is the agent's own (Antigravity's `plan`, a Claude custom command) and the text passes
// untouched.

// turnCommandHead matches the composer's head command grammar (HEAD_COMMAND_REGEX): "/name" at offset 0.
var turnCommandHead = regexp.MustCompile(`^/([A-Za-z][\w:.-]*)(?:\s|$)`)

// splitTurnMode returns the text to send and the prompt `_meta` for the turn (nil meta: a normal turn).
func (s *managedACPSession) splitTurnMode(text string, hasAttachments bool) (string, map[string]any, error) {
	m := turnCommandHead.FindStringSubmatch(text)
	if m == nil {
		return text, nil, nil
	}
	mode := ""
	for _, c := range s.knownCommands() {
		if strings.EqualFold(c.Name, m[1]) {
			mode = acp.CommandTurnMode(c)
			break
		}
	}
	if mode == "" {
		return text, nil, nil
	}
	rest := strings.TrimSpace(text[len("/"+m[1]):])
	if rest == "" && !hasAttachments {
		return "", nil, fmt.Errorf("/%s 后面要写任务", m[1])
	}
	return rest, map[string]any{acp.MetaTurnMode: mode}, nil
}
