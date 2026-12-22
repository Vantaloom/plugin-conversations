package service

import (
	"context"
	"log"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	"vantaloom.dev/sdk/go/node"
)

// When the user stops a turn, the conversation's foreground commands (vantaloom_exec without background) end right
// away, so the call returns what the command printed so far, marked interrupted (ledger L1 B-03, R12). Relying on the
// call's cancellation alone lost that output: every layer between the agent and the terminal plugin gave up at once
// and the row showed only "context canceled". The agent keeps waiting a moment for calls in flight when its turn is
// cancelled (acp-vantaloom), so their real results still arrive. Background commands keep running, as before.

// foregroundStopBound bounds listing and ending the foreground commands on a stop.
const foregroundStopBound = 3 * time.Second

func (h *Handler) stopForegroundCommands(convID string) {
	if h.procClient == nil {
		return
	}
	targets := []string{"local"}
	for _, m := range h.remoteScopeForConversation(convID).accessibleMachines {
		if !node.IsLocal(m, h.env.EffectiveNodeID()) {
			targets = append(targets, m)
		}
	}
	var wg sync.WaitGroup
	for _, targetNode := range targets {
		wg.Add(1)
		go func(tNode string) {
			defer wg.Done()
			h.stopForegroundCommandsOnNode(convID, tNode)
		}(targetNode)
	}
	wg.Wait()
}

func (h *Handler) stopForegroundCommandsOnNode(convID, targetNode string) {
	ctx, cancel := context.WithTimeout(context.Background(), foregroundStopBound)
	defer cancel()
	if targetNode != "local" {
		ctx = node.WithTargetNode(ctx, targetNode)
	}
	meta := &commonv1.CommandMeta{TargetNodeId: targetNode}
	res, err := h.procClient.ListAgentProcesses(ctx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{Meta: meta, ConversationId: convID}))
	if err != nil {
		if !providerAbsent(err) {
			log.Printf("acp-host: stop %s on %s: list its commands: %v", convID, targetNode, err)
		}
		return
	}
	for _, p := range res.Msg.GetProcesses() {
		if !p.GetRunning() || p.GetBackground() {
			continue
		}
		if _, err := h.procClient.KillAgentProcess(ctx, connect.NewRequest(&agentprocessesv1.KillAgentProcessRequest{
			Meta: meta, ConversationId: convID, ShellId: p.GetShellId(),
		})); err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			log.Printf("acp-host: stop %s on %s: end foreground command %s: %v", convID, targetNode, p.GetShellId(), err)
		}
	}
}

// commandToolName is Vantaloom's command tool, the one whose foreground processes a stop ends (above).
const commandToolName = "vantaloom_exec"

// commandStopGrace: after the user's stop a command call may still take this long — its process is being ended by
// stopForegroundCommands and the call then returns the output so far. Any other tool is cut at the stop itself.
const commandStopGrace = 5 * time.Second

// commandCallContext is mergeTurnContext for a command call: the turn's end cancels it only after the grace.
func commandCallContext(reqCtx, turnCtx context.Context) (context.Context, context.CancelFunc) {
	if turnCtx == nil {
		return context.WithCancel(reqCtx)
	}
	callCtx, cancel := context.WithCancel(reqCtx)
	stop := context.AfterFunc(turnCtx, func() {
		t := time.NewTimer(commandStopGrace)
		defer t.Stop()
		select {
		case <-t.C:
			cancel()
		case <-callCtx.Done():
		}
	})
	return callCtx, func() {
		stop()
		cancel()
	}
}
