package service

import "strings"

// decorateContractWithSessionID tells a non-official agent its unified Vantaloom session id, once, when its session
// is created: a low-frequency fact, so the prompt prefix stays byte-identical for the whole session. Agents whose
// prompt the host does not touch learn it from vantaloom_whoami (core.orchestration).
func decorateContractWithSessionID(contract, convID string, isOfficial bool) string {
	convID = strings.TrimSpace(convID)
	if isOfficial || convID == "" || strings.Contains(contract, "[Session]") {
		return contract
	}
	line := "[Session] Your Vantaloom session id is " + convID + ". It names this conversation everywhere in Vantaloom: " +
		"give it when the user asks for your session id; other sessions reach you with it (vantaloom_session_send)."
	if strings.TrimSpace(contract) == "" {
		return line
	}
	return strings.TrimSpace(contract) + "\n\n" + line
}
