package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// Turns the agent starts by itself (L81, acp.MethodVantaloomAgentTurnStarted / Ended): Codex working on toward a goal,
// Claude Code waking for /loop, a cron job or a Monitor event. Without them the host only ever had turns it prompted, and
// dropped everything such a turn did. An agent that declared acp.AgentMetaAgentInitiatedTurns gets, for each such turn, a
// turn here like a prompted one — but no prompt: a system note leads its round (who woke it: 目标 / 定时 / 监视 / 唤醒),
// its updates are recorded, the conversation is running (the user's messages go in as interjections through the inbox),
// the stop button cancels it, and when it ends it settles like any turn (what still waits in the inbox goes next). The
// host only reads the trigger, never which agent it is — the host's own task mode (L82) can start turns the same way.

// agentTurn: the part of a turnState that only a turn the agent started has.
type agentTurn struct {
	id      string        // the agent's id for the turn
	ended   chan struct{} // closed once the agent's end notification settled the turn
	endOnce sync.Once
}

func (a *agentTurn) markEnded() {
	a.endOnce.Do(func() { close(a.ended) })
}

// agentTurnLabel is the verb of the system note leading an agent's own turn.
func agentTurnLabel(trigger string) string {
	switch trigger {
	case acp.AgentTurnTriggerGoal:
		return "目标"
	case acp.AgentTurnTriggerSchedule:
		return "定时"
	case acp.AgentTurnTriggerMonitor:
		return "监视"
	default:
		return "唤醒"
	}
}

// handleAgentTurnStarted opens a turn for one the agent started (a notification: dispatched in wire order, so this turn
// is in place before its first update arrives).
func (s *managedACPSession) handleAgentTurnStarted(_ context.Context, raw json.RawMessage) {
	var p acp.AgentTurnStartedParams
	if err := json.Unmarshal(raw, &p); err != nil {
		log.Printf("[acp-host] %s: bad %s: %v", s.conversationID, acp.MethodVantaloomAgentTurnStarted, err)
		return
	}
	if !acp.AgentStartsTurns(s.agentCaps) {
		log.Printf("[acp-host] %s: %s from an agent that did not declare %s: ignored", s.conversationID, acp.MethodVantaloomAgentTurnStarted, acp.AgentMetaAgentInitiatedTurns)
		return
	}
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil && ts.agent == nil && !s.closed && !s.compacting && !s.handingOverHistory {
		// The agent went on right after a prompted turn whose answer has not reached us yet (the answer and this
		// notification travel separately): the agent's turn opens as soon as that turn has settled (finalizeTurn);
		// until then its updates go to the prompted turn — recorded, never dropped.
		s.pendingAgentTurn = &p
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.openAgentTurn(p, s.agentTurnTemplate())
}

// openAgentTurn opens the agent's own turn unless a turn is running already. Reports whether it opened one.
func (s *managedACPSession) openAgentTurn(p acp.AgentTurnStartedParams, template *acphostv1.StartTurnRequest) bool {
	s.mu.Lock()
	if s.closed || s.activeTurn != nil || s.compacting || s.handingOverHistory {
		// A turn of ours is running (its updates already go to it), or the agent is not taking turns now.
		s.mu.Unlock()
		return false
	}
	seq := s.host.globalTurnSeq.Add(1)
	noteID := fmt.Sprintf("agent-turn-%s-%d", sanitizePathToken(s.conversationID), seq)
	promptCtx, cancelPrompt := context.WithCancel(context.Background())
	ts := &turnState{
		seq:          seq,
		runID:        fmt.Sprintf("run-%s-%d", sanitizePathToken(noteID), seq),
		roundID:      noteID,
		promptCtx:    promptCtx,
		cancelPrompt: cancelPrompt,
		doneCh:       make(chan struct{}),
		reqSnap:      template,
		openTools:    make(map[string]*trackedToolEvent),
		agent:        &agentTurn{id: adapterkit.FirstNonEmpty(strings.TrimSpace(p.TurnID), noteID), ended: make(chan struct{})},
	}
	ts.modeID = turnPermissionMode(template.GetModeId())
	s.activeTurn = ts
	s.lastTurnMode = ts.modeID
	if s.turnsStarted > 0 {
		s.stderrTurnFrom = s.stderrTail.Len()
	}
	s.turnsStarted++
	s.lastTurnDone = ts.doneCh
	s.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{"source": "agent-turn", "trigger": p.Trigger, "noteKind": "bg-wake"})
	s.host.appendConvEvent(s.conversationID, &conversationsv1.ConversationEventItem{
		Id:              noteID,
		RoundId:         noteID,
		RunId:           ts.runID,
		Kind:            "system-note",
		ActionLabel:     agentTurnLabel(p.Trigger),
		Title:           truncateInline(strings.TrimSpace(p.Title), 512),
		Detail:          truncateInline(strings.TrimSpace(p.Detail), 2048),
		Status:          "done",
		WakeAnchor:      true,
		ModelLabel:      s.runtimeID,
		CreatedAtUnixMs: time.Now().UnixMilli(),
		PayloadJson:     string(payload),
	}, strings.TrimSpace(p.Detail))
	s.host.setConversationRunning(s.conversationID, true, false)
	s.startFileSnapshot(ts)
	s.host.subagentTurnStarted(s.conversationID)

	s.host.turnWG.Add(1)
	go s.runAgentTurn(ts)
	return true
}

// openPendingAgentTurn opens the agent's turn that arrived while the prompted turn template was settling (see
// handleAgentTurnStarted). Reports whether it opened one.
func (s *managedACPSession) openPendingAgentTurn(template *acphostv1.StartTurnRequest) bool {
	s.mu.Lock()
	p := s.pendingAgentTurn
	s.pendingAgentTurn = nil
	s.mu.Unlock()
	if p == nil {
		return false
	}
	if template == nil {
		template = s.agentTurnTemplate()
	}
	return s.openAgentTurn(*p, template)
}

// dropPendingAgentTurn forgets an agent's turn that never opened (the user stopped the prompted turn before it).
func (s *managedACPSession) dropPendingAgentTurn() {
	s.mu.Lock()
	s.pendingAgentTurn = nil
	s.mu.Unlock()
}

// agentTurnTemplate is the request an agent's own turn stands in for (its mode governs permissions; it is the template
// for what the inbox starts after it): the last turn's, else the conversation's record; nil when neither is known.
func (s *managedACPSession) agentTurnTemplate() *acphostv1.StartTurnRequest {
	h := s.host
	if h.inbox != nil {
		h.inbox.mu.Lock()
		last := h.inbox.lastReq[s.conversationID]
		h.inbox.mu.Unlock()
		if last != nil {
			return last.CloneVT()
		}
	}
	if h.convClient == nil {
		return nil
	}
	tmpl, err := h.turnTemplate(s.conversationID)
	if err != nil {
		log.Printf("[acp-host] %s: the agent's own turn has no template: %v", s.conversationID, err)
		return nil
	}
	return tmpl
}

// runAgentTurn keeps an agent's own turn: flushes its streamed text like a prompted turn does, until the agent ends it
// (handleAgentTurnEnded settles it), it is stopped (the stop button, a prompt replacing it, the session closing — the
// agent is told with session/cancel) or the agent goes away.
func (s *managedACPSession) runAgentTurn(ts *turnState) {
	defer s.host.turnWG.Done()
	defer close(ts.doneCh)
	var peerDone <-chan struct{}
	if s.peer != nil {
		peerDone = s.peer.Done()
	}
	ticker := time.NewTicker(35 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.flushStreamingBuffers(ts.seq, false)
		case <-ts.agent.ended:
			return
		case <-ts.promptCtx.Done():
			s.mu.Lock()
			sid := s.acpSessionID
			s.mu.Unlock()
			if sid != "" && s.peer != nil {
				_ = s.peer.Notify(acp.MethodSessionCancel, acp.SessionCancelParams{SessionID: sid})
			}
			s.finalizeTurn(ts.seq, context.Canceled)
			return
		case <-peerDone:
			s.finalizeTurn(ts.seq, errors.New("the agent process exited during a turn it started"))
			return
		}
	}
}

// handleAgentTurnEnded settles the agent's own turn the way a prompted turn settles when its prompt returns.
func (s *managedACPSession) handleAgentTurnEnded(_ context.Context, raw json.RawMessage) {
	var p acp.AgentTurnEndedParams
	if err := json.Unmarshal(raw, &p); err != nil {
		log.Printf("[acp-host] %s: bad %s: %v", s.conversationID, acp.MethodVantaloomAgentTurnEnded, err)
		return
	}
	s.mu.Lock()
	if pending := s.pendingAgentTurn; pending != nil && (strings.TrimSpace(p.TurnID) == "" || strings.TrimSpace(p.TurnID) == strings.TrimSpace(pending.TurnID)) {
		// It ended before the prompted turn ahead of it settled: its updates went to that turn; nothing opens.
		s.pendingAgentTurn = nil
	}
	ts := s.activeTurn
	if ts == nil || ts.agent == nil || (strings.TrimSpace(p.TurnID) != "" && strings.TrimSpace(p.TurnID) != ts.agent.id) {
		// Already settled (stopped by the user, replaced by a prompt), or not a turn the agent started.
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	var turnErr error
	switch {
	case p.StopReason == "cancelled":
		turnErr = context.Canceled
	case p.StopReason == "error" || strings.TrimSpace(p.Error) != "":
		turnErr = errors.New(adapterkit.FirstNonEmpty(strings.TrimSpace(p.Error), "the agent's turn failed"))
	}
	s.finalizeTurn(ts.seq, turnErr)
	ts.agent.markEnded()
}
