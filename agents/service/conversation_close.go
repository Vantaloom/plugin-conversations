package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/sdk/go/node"
)

// Closing a conversation that is being deleted (CloseSession; the workbench deletes the conversation and its folders
// only once this succeeded). Spec: docs/research/v3-roadmap-2026-12/acceptance/safety-fixes-should.md §3.
//
// Everything of the conversation stops, and the close returns only once it has really ended:
//   - its sub-agents, each closed the same way first (their commands may run in this conversation's scratchpad);
//   - the current turn and its pending approvals: the agent session closes and the agent's process tree is gone;
//   - the shells acp-host runs for the agent, and every command the agent started through the terminal plugin
//     (vantaloom_exec, foreground and background), whole process trees.
//
// A command still running at the bound fails the close and is named, so the folders are not deleted under it.
// From the close on nothing wakes the conversation: WakeConversation drops what is addressed to it (logged) and the
// host starts no turn there by itself (inbox, scheduled sends, sub-agents). A turn the user starts opens it again —
// the conversation is still there when its delete failed, and the user may go on in it.

// closeTimeout bounds the wait for a closed conversation's commands to exit.
var closeTimeout = 10 * time.Second

// closePollInterval is how often the terminal plugin is asked again while killed commands are still exiting.
var closePollInterval = 100 * time.Millisecond

var errConversationClosed = errors.New("the conversation was closed for deletion")

type hostStartedTurnKey struct{}

// hostStartedTurn marks a turn the host starts by itself (inbox wake, scheduled send, sub-agent): refused in a closed
// conversation. A turn without the mark comes from the user and opens a closed conversation again.
func hostStartedTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, hostStartedTurnKey{}, true)
}

func isHostStartedTurn(ctx context.Context) bool {
	v, _ := ctx.Value(hostStartedTurnKey{}).(bool)
	return v
}

// withTurnOrigin carries who started a turn (the host, a task-mode continuation) over to the context it runs in: it
// outlives the call that started it.
func withTurnOrigin(ctx, started context.Context) context.Context {
	if isHostStartedTurn(started) {
		ctx = hostStartedTurn(ctx)
	}
	if isAutoContinuedTurn(started) {
		ctx = autoContinuedTurn(ctx)
	}
	return ctx
}

func (h *Handler) conversationClosed(convID string) bool {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	return h.closedConvs[convID]
}

func (h *Handler) reopenConversation(convID string) {
	h.sessMu.Lock()
	delete(h.closedConvs, convID)
	h.sessMu.Unlock()
}

// closeConversation stops everything of a conversation and waits for it (see top of file). Reports whether an agent
// session or launch was there to close.
func (h *Handler) closeConversation(convID string, deadline time.Time) (bool, error) {
	remoteScope := h.remoteScopeForConversation(convID)
	selfID := h.env.EffectiveNodeID()

	h.sessMu.Lock()
	if h.closedConvs == nil {
		h.closedConvs = map[string]bool{}
	}
	h.closedConvs[convID] = true
	sess := h.sessions[convID]
	inflight := h.launchCancels[convID]
	delete(h.sessions, convID)
	delete(h.launchCancels, convID)
	delete(h.convRoots, convID)
	delete(h.convRemote, convID)
	delete(h.launchedSubagents, convID)
	h.sessMu.Unlock()
	h.forgetInboxSchedule(convID)

	var errs []error
	for _, child := range h.subagents.children(convID) {
		// Nobody is left to report to: its end is not mailed (a waiting spawn call still gets it).
		h.subagents.mu.Lock()
		child.stoppedByCaller = true
		childNode := child.childNode
		watchCancel := child.remoteWatchCancel
		child.remoteWatchCancel = nil
		h.subagents.mu.Unlock()
		if watchCancel != nil {
			watchCancel()
		}
		if childNode != "" && !node.IsLocal(childNode, selfID) {
			h.closeRemoteChildSubagentBestEffort(childNode, child.childID, deadline)
			continue
		}
		if _, err := h.closeConversation(child.childID, deadline); err != nil {
			errs = append(errs, fmt.Errorf("sub-agent %q: %w", child.name, err))
		}
	}
	h.subagentConversationClosing(convID)

	if inflight != nil {
		inflight.cancel()
	}
	if sess != nil {
		// Nothing follows its last turn: no inbox hand-over, no sub-agent judging.
		sess.superseded.Store(true)
		sess.closeNow()
	}
	if h.procSup != nil {
		h.procSup.KillConversationShells(convID)
	}
	if err := h.stopConversationCommands(convID, deadline); err != nil {
		errs = append(errs, err)
	}
	if err := h.closeConversationTerminals(convID, deadline); err != nil {
		errs = append(errs, err)
	}
	h.cleanupRemoteConversationResourcesBestEffort(convID, remoteScope.accessibleMachines, deadline)
	exitCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	if err := h.awaitRetired(exitCtx, convID); err != nil {
		errs = append(errs, fmt.Errorf("wait for the agent to exit: %w", err))
	}
	// Everything of it has stopped: its agent's runtime folder goes too (runtime_dirs.go). When something still runs
	// the delete fails anyway and the folder stays for the agent that may be started there again.
	if len(errs) == 0 {
		if err := removeRuntimeDir(h.runtimeDirOf(convID)); err != nil {
			errs = append(errs, err)
		}
	}
	opened := sess != nil || inflight != nil
	if opened {
		h.setConversationRunning(convID, false, false)
	}
	return opened, errors.Join(errs...)
}

// forgetInboxSchedule disarms a closed conversation's scheduled sends.
func (h *Handler) forgetInboxSchedule(convID string) {
	if h.inbox == nil {
		return
	}
	h.inbox.mu.Lock()
	for _, tm := range h.inbox.timers[convID] {
		tm.Stop()
	}
	delete(h.inbox.timers, convID)
	delete(h.inbox.matchers, convID)
	delete(h.inbox.fired, convID)
	h.inbox.mu.Unlock()
	h.syncTimerLease()
}

// stopConversationCommands kills every command of the conversation in the terminal plugin (foreground and
// background) and asks again until none is running; what still runs at the deadline is named in the error. A
// switched-off terminal plugin has no commands (they end with its process).
func (h *Handler) stopConversationCommands(convID string, deadline time.Time) error {
	if h.procClient == nil {
		return nil
	}
	meta := &commonv1.CommandMeta{TargetNodeId: "local"}
	killErrs := map[string]error{}
	for {
		lCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := h.procClient.ListAgentProcesses(lCtx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{Meta: meta, ConversationId: convID}))
		cancel()
		if err != nil {
			if providerAbsent(err) {
				return nil
			}
			return fmt.Errorf("list the conversation's commands: %w", err)
		}
		var running []*agentprocessesv1.AgentProcess
		for _, p := range res.Msg.GetProcesses() {
			if p.GetRunning() {
				running = append(running, p)
			}
		}
		if len(running) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return commandsStillRunning(running, killErrs)
		}
		for _, p := range running {
			kCtx, cancel := context.WithDeadline(context.Background(), deadline)
			_, err := h.procClient.KillAgentProcess(kCtx, connect.NewRequest(&agentprocessesv1.KillAgentProcessRequest{
				Meta: meta, ConversationId: convID, ShellId: p.GetShellId(),
			}))
			cancel()
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				killErrs[p.GetShellId()] = err
			} else {
				delete(killErrs, p.GetShellId())
			}
		}
		time.Sleep(max(0, min(closePollInterval, time.Until(deadline))))
	}
}

func commandsStillRunning(running []*agentprocessesv1.AgentProcess, killErrs map[string]error) error {
	names := make([]string, 0, len(running))
	for _, p := range running {
		name := fmt.Sprintf("%s `%s`", p.GetShellId(), p.GetCommand())
		if purpose := strings.TrimSpace(p.GetPurpose()); purpose != "" {
			name += " (" + purpose + ")"
		}
		if err := killErrs[p.GetShellId()]; err != nil {
			name += ": " + err.Error()
		}
		names = append(names, name)
	}
	return fmt.Errorf("%d command(s) still running %s after they were stopped: %s",
		len(running), closeTimeout, strings.Join(names, "; "))
}

// dropWakeOfClosed logs a wake addressed to a closed conversation and says why it was refused.
func dropWakeOfClosed(convID, source string) error {
	log.Printf("[acp-host] wake of closed conversation %s dropped (source %q)", convID, source)
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("wake %s: %w", convID, errConversationClosed))
}

// closeConversationTerminals ends the interactive terminals of the conversation (its side panel's terminal tabs, L62)
// and waits until none is its any more: their shells run in the conversation's folder, which Windows will not delete
// while a process holds it. A terminal that also belongs to other conversations is not ended — it only leaves this one
// (the other conversations go on using it; the delete then keeps what it holds, DeleteConversation keep_files_in_use).
// Terminals the user moved out before the delete are no longer the conversation's and are left alone. No terminal
// plugin = nothing to close.
func (h *Handler) closeConversationTerminals(convID string, deadline time.Time) error {
	if h.termClient == nil {
		return nil
	}
	mine := func() ([]*ptyv1.TerminalSessionInfo, error) {
		lCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res, err := h.termClient.ListTerminalSessions(lCtx, connect.NewRequest(&ptyv1.ListTerminalSessionsRequest{
			Target: &commonv1.NodeTarget{NodeId: "local"},
		}))
		if err != nil {
			return nil, err
		}
		var out []*ptyv1.TerminalSessionInfo
		for _, s := range res.Msg.GetSessions() {
			if slices.Contains(s.GetConversationIds(), convID) {
				out = append(out, s)
			}
		}
		return out, nil
	}
	sessions, err := mine()
	if err != nil {
		if providerAbsent(err) {
			return nil
		}
		return fmt.Errorf("list the conversation's terminals: %w", err)
	}
	done := map[string]bool{}
	for {
		if len(sessions) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			names := make([]string, 0, len(sessions))
			for _, s := range sessions {
				names = append(names, terminalLabel(s))
			}
			return fmt.Errorf("the conversation's terminals did not close: %s", strings.Join(names, ", "))
		}
		for _, s := range sessions {
			if done[s.GetId()] {
				continue
			}
			cCtx, cancel := context.WithDeadline(context.Background(), deadline)
			meta := &commonv1.CommandMeta{TargetNodeId: "local"}
			if len(s.GetConversationIds()) > 1 {
				_, err = h.termClient.UpdateTerminalConversations(cCtx, connect.NewRequest(&ptyv1.UpdateTerminalConversationsRequest{
					Meta: meta, SessionId: s.GetId(), RemoveConversationIds: []string{convID},
				}))
			} else {
				_, err = h.termClient.CloseTerminalSession(cCtx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{
					Meta: meta, SessionId: s.GetId(),
				}))
			}
			cancel()
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				return fmt.Errorf("close the conversation's terminal %s: %w", terminalLabel(s), err)
			}
			done[s.GetId()] = true
		}
		time.Sleep(max(0, min(closePollInterval, time.Until(deadline))))
		if sessions, err = mine(); err != nil {
			return fmt.Errorf("list the conversation's terminals: %w", err)
		}
	}
}

func terminalLabel(s *ptyv1.TerminalSessionInfo) string {
	if name := strings.TrimSpace(s.GetName()); name != "" {
		return name
	}
	if name := strings.TrimSpace(s.GetAutoName()); name != "" {
		return name
	}
	return s.GetId()
}

const remoteCloseNodeTimeout = 3 * time.Second

func (h *Handler) closeRemoteChildSubagentBestEffort(childNode, childID string, deadline time.Time) {
	rHost := h.remoteHostFor(childNode)
	if rHost == nil {
		return
	}
	timeout := min(remoteCloseNodeTimeout, max(500*time.Millisecond, time.Until(deadline)))
	ctx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), childNode), timeout)
	defer cancel()
	if _, err := rHost.CloseSession(ctx, connect.NewRequest(&acphostv1.CloseSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: childNode},
		ConversationId: childID,
	})); err != nil && !providerAbsent(err) {
		log.Printf("[acp-host] best-effort remote sub-agent CloseSession %s on %s: %v", childID, childNode, err)
	}
}

func (h *Handler) cleanupRemoteConversationResourcesBestEffort(convID string, machines []string, deadline time.Time) {
	if len(machines) == 0 || (h.procClient == nil && h.termClient == nil) {
		return
	}
	selfID := h.env.EffectiveNodeID()
	var wg sync.WaitGroup
	for _, m := range machines {
		nid := node.NormalizeID(m)
		if nid == "" || node.IsLocal(nid, selfID) {
			continue
		}
		wg.Add(1)
		go func(targetNode string) {
			defer wg.Done()
			timeout := min(remoteCloseNodeTimeout, max(500*time.Millisecond, time.Until(deadline)))
			rCtx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), targetNode), timeout)
			defer cancel()
			meta := &commonv1.CommandMeta{TargetNodeId: targetNode}
			if h.procClient != nil {
				if res, err := h.procClient.ListAgentProcesses(rCtx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{
					Meta: meta, ConversationId: convID,
				})); err == nil {
					for _, p := range res.Msg.GetProcesses() {
						if p.GetRunning() {
							_, _ = h.procClient.KillAgentProcess(rCtx, connect.NewRequest(&agentprocessesv1.KillAgentProcessRequest{
								Meta: meta, ConversationId: convID, ShellId: p.GetShellId(),
							}))
						}
					}
				}
			}
			if h.termClient != nil {
				if res, err := h.termClient.ListTerminalSessions(rCtx, connect.NewRequest(&ptyv1.ListTerminalSessionsRequest{
					Target: &commonv1.NodeTarget{NodeId: targetNode},
				})); err == nil {
					for _, s := range res.Msg.GetSessions() {
						if !slices.Contains(s.GetConversationIds(), convID) {
							continue
						}
						if len(s.GetConversationIds()) > 1 {
							_, _ = h.termClient.UpdateTerminalConversations(rCtx, connect.NewRequest(&ptyv1.UpdateTerminalConversationsRequest{
								Meta: meta, SessionId: s.GetId(), RemoveConversationIds: []string{convID},
							}))
						} else {
							_, _ = h.termClient.CloseTerminalSession(rCtx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{
								Meta: meta, SessionId: s.GetId(),
							}))
						}
					}
				}
			}
		}(nid)
	}
	wg.Wait()
}
