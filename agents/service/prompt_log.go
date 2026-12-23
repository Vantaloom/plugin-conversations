package service

import (
	"fmt"
	"slices"
	"strings"

	"vantaloom.dev/sdk/go/acp"
)

// What this agent process was sent, as far as going on in it or taking it back needs to know. A round can be prompted
// more than once (a failed one that is retried, turn_retry.go), and an agent files what happened under the round id its
// prompt carried — so each attempt goes out under an id of its own, and a rollback names the first or the last of them.

type sentPrompt struct {
	roundID string
	wireID  string // _meta.roundId
	history string // the earlier conversation it carried (history_handoff.go), "" when the agent had it already
}

// notePrompt records a prompt about to be sent and returns the id it goes out under. resumes: the round began before
// this prompt; a process that knows its beginning only from the replayed history cannot take it back by itself.
func (s *managedACPSession) notePrompt(roundID, history string, resumes bool) string {
	roundID = strings.TrimSpace(roundID)
	s.mu.Lock()
	defer s.mu.Unlock()
	attempts := 0
	for _, p := range s.prompts {
		if p.roundID == roundID {
			attempts++
		}
	}
	if attempts == 0 && resumes {
		s.prompts = append(s.prompts, sentPrompt{roundID: roundID, wireID: roundID})
		attempts = 1
	}
	wireID := roundID
	if attempts > 0 && roundID != "" {
		wireID = fmt.Sprintf("%s#%d", roundID, attempts+1)
	}
	s.prompts = append(s.prompts, sentPrompt{roundID: roundID, wireID: wireID, history: history})
	return wireID
}

// settlePrompt closes the books on a prompt that failed or was stopped. An agent may drop such a prompt whole when none
// of its steps finished, and with it what the prompt had brought along: that goes out again with the next one.
func (s *managedACPSession) settlePrompt(ts *turnState, history string) {
	s.mu.Lock()
	for _, tc := range ts.openTools {
		if tc.status == "done" {
			s.mu.Unlock()
			return
		}
	}
	if history != "" {
		s.pendingHandoffPreamble = history
	}
	s.mu.Unlock()
	s.clearInjectedTurnContext()
}

// wireRollback words a rollback with the ids this process's prompts went out under.
func (s *managedACPSession) wireRollback(params acp.SessionRollbackParams) acp.SessionRollbackParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := make(map[string]string, len(s.prompts))
	first := make(map[string]string, len(s.prompts))
	for _, p := range s.prompts {
		if first[p.roundID] == "" {
			first[p.roundID] = p.wireID
		}
		last[p.roundID] = p.wireID
	}
	target := last
	if params.Inclusive {
		target = first
	}
	if id := target[params.RoundID]; id != "" {
		params.RoundID = id
	}
	params.KeptRoundIDs = slices.Clone(params.KeptRoundIDs)
	for i, id := range params.KeptRoundIDs {
		if wire := last[id]; wire != "" {
			params.KeptRoundIDs[i] = wire
		}
	}
	return params
}

// forgetPrompts drops what a rollback the agent did itself took back: the prompts of the rounds that are gone, the
// turn context they told, and the size measured with them. The earlier conversation one of them carried is due again.
func (s *managedACPSession) forgetPrompts(kept []string) {
	s.mu.Lock()
	s.pendingHandoffPreamble = ""
	cut := slices.IndexFunc(s.prompts, func(p sentPrompt) bool { return !slices.Contains(kept, p.roundID) })
	if cut >= 0 {
		for _, p := range s.prompts[cut:] {
			if p.history != "" {
				s.pendingHandoffPreamble = p.history
				break
			}
		}
		s.prompts = s.prompts[:cut]
	}
	s.mu.Unlock()
	s.clearInjectedTurnContext()
	s.forgetMeasuredContextUsage()
}
