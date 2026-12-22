package service

import (
	"context"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// Agents announce their slash commands with `available_commands_update` (any time: right after session/new, or later
// when a plugin or skill appears). The live list is kept on the session; the last list of each agent is also kept on
// disk so the composer can offer the commands before the conversation has started its agent.

type persistedAgentCommandsState struct {
	CommandsByRuntime map[string][]acp.AvailableCommand `json:"commandsByRuntime"`
}

// recordAgentCommands keeps the session's latest commands and remembers them for the agent.
func (s *managedACPSession) recordAgentCommands(commands []acp.AvailableCommand) {
	clean := make([]acp.AvailableCommand, 0, len(commands))
	for _, c := range commands {
		c.Name = strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
		if c.Name == "" {
			continue
		}
		clean = append(clean, c)
	}
	s.mu.Lock()
	s.agentCommands = clean
	s.hasAgentCommands = true
	s.mu.Unlock()

	h := s.host
	rtID := strings.TrimSpace(s.runtimeID)
	if rtID == "" || h.commandsStore == nil {
		return
	}
	_, _, _ = h.commandsStore.Update(0, func(cur persistedAgentCommandsState) (persistedAgentCommandsState, error) {
		if slices.EqualFunc(cur.CommandsByRuntime[rtID], clean, sameCommand) {
			return cur, nil
		}
		next := make(map[string][]acp.AvailableCommand, len(cur.CommandsByRuntime)+1)
		maps.Copy(next, cur.CommandsByRuntime)
		next[rtID] = clean
		return persistedAgentCommandsState{CommandsByRuntime: next}, nil
	})
}

// forgetAgentCommands drops the remembered command lists of deleted agents.
func (h *Handler) forgetAgentCommands(rtIDs ...string) {
	if h.commandsStore == nil || len(rtIDs) == 0 {
		return
	}
	_, _, _ = h.commandsStore.Update(0, func(cur persistedAgentCommandsState) (persistedAgentCommandsState, error) {
		next := make(map[string][]acp.AvailableCommand, len(cur.CommandsByRuntime))
		for id, cmds := range cur.CommandsByRuntime {
			if !slices.Contains(rtIDs, id) {
				next[id] = cmds
			}
		}
		if len(next) == len(cur.CommandsByRuntime) {
			return cur, nil
		}
		return persistedAgentCommandsState{CommandsByRuntime: next}, nil
	})
}

// forgetDeletedAgentsCommands drops, at start, the lists of the user's agents ("<adapter>--<id>") that no longer exist —
// agents deleted before their deletion forgot the list. The adapters' own lists stay.
func (h *Handler) forgetDeletedAgentsCommands() {
	if h.commandsStore == nil || h.overridesStore == nil {
		return
	}
	agents, _ := h.overridesStore.Get()
	st, _ := h.commandsStore.Get()
	var gone []string
	for id := range st.CommandsByRuntime {
		if _, ok := agents.Overrides[id]; !ok && strings.Contains(id, "--") {
			gone = append(gone, id)
		}
	}
	h.forgetAgentCommands(gone...)
}

func sameCommand(a, b acp.AvailableCommand) bool {
	return a.Name == b.Name && a.Description == b.Description && commandHint(a) == commandHint(b) &&
		acp.CommandTurnMode(a) == acp.CommandTurnMode(b)
}

// knownCommands is what the session's agent announced, else what this agent announced last time (nil: never).
func (s *managedACPSession) knownCommands() []acp.AvailableCommand {
	s.mu.Lock()
	live, has := s.agentCommands, s.hasAgentCommands
	s.mu.Unlock()
	if has {
		return live
	}
	h := s.host
	rtID := strings.TrimSpace(s.runtimeID)
	if rtID == "" || h.commandsStore == nil {
		return nil
	}
	st, _ := h.commandsStore.Get()
	return st.CommandsByRuntime[rtID]
}

func commandHint(c acp.AvailableCommand) string {
	if c.Input == nil {
		return ""
	}
	return strings.TrimSpace(c.Input.Hint)
}

func (h *Handler) ListAgentCommands(
	_ context.Context,
	req *connect.Request[acphostv1.ListAgentCommandsRequest],
) (*connect.Response[acphostv1.ListAgentCommandsResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())

	h.sessMu.Lock()
	sess := h.sessions[convID]
	h.sessMu.Unlock()
	if sess != nil && !sess.isClosed() && (rtID == "" || sess.runtimeID == rtID) {
		sess.mu.Lock()
		live, has := slices.Clone(sess.agentCommands), sess.hasAgentCommands
		sess.mu.Unlock()
		if has {
			return connect.NewResponse(&acphostv1.ListAgentCommandsResponse{Commands: toProtoCommands(live), Source: "live"}), nil
		}
		if rtID == "" {
			rtID = sess.runtimeID
		}
	}
	if rtID != "" && h.commandsStore != nil {
		st, _ := h.commandsStore.Get()
		if cached, ok := st.CommandsByRuntime[rtID]; ok {
			return connect.NewResponse(&acphostv1.ListAgentCommandsResponse{Commands: toProtoCommands(cached), Source: "cached"}), nil
		}
	}
	// The agent never reported (a new agent's first conversation): the commands Vantaloom gives every agent
	// (docs/agent-toolsets.md §4.3) are offered already, so /plan is there before the agent starts. The agent's own
	// list replaces this as soon as it reports (it carries the marked /plan, or its own unmarked plan, sent as is).
	return connect.NewResponse(&acphostv1.ListAgentCommandsResponse{Commands: toProtoCommands(vantaloomProvidedCommands()), Source: "none"}), nil
}

// vantaloomProvidedCommands are the commands Vantaloom adds to every agent's own: the plan turn.
func vantaloomProvidedCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{acp.PlanTurnCommand()}
}

func toProtoCommands(commands []acp.AvailableCommand) []*acphostv1.AgentCommand {
	out := make([]*acphostv1.AgentCommand, 0, len(commands))
	for _, c := range commands {
		out = append(out, &acphostv1.AgentCommand{Name: c.Name, Description: c.Description, InputHint: commandHint(c)})
	}
	return out
}
