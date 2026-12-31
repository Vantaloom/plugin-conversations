package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
)

func (h *Handler) pendingWakeSources(convID string) []string {
	var out []string
	if h.procClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		res, err := h.procClient.ListAgentProcesses(ctx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, ConversationId: convID,
		}))
		cancel()
		if err == nil {
			for _, p := range res.Msg.GetProcesses() {
				if p.GetRunning() && p.GetBackground() {
					out = append(out, fmt.Sprintf("background command %s (%s)", p.GetShellId(), firstNonBlank(p.GetPurpose(), p.GetCommand())))
				}
			}
		}
		out = append(out, h.remotePendingProcessWakeSources(convID)...)
	}
	h.inbox.mu.Lock()
	armed := len(h.inbox.timers[convID]) + len(h.inbox.matchers[convID])
	h.inbox.mu.Unlock()
	if armed > 0 {
		out = append(out, fmt.Sprintf("%d scheduled message(s) waiting for their condition", armed))
	}
	return out
}

func extractXMLSection(text, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(text, openTag)
	end := strings.Index(text, closeTag)
	if start < 0 || end <= start {
		return ""
	}
	return strings.TrimSpace(text[start+len(openTag) : end])
}

func (h *Handler) consumeForegroundRemoteSubagentReport(parentID, sourceLabel, text string) bool {
	if !strings.Contains(text, "<subagent-notification>") {
		return false
	}
	name := extractXMLSection(text, "name")
	if name == "" {
		name = sourceLabel
	}
	status := extractXMLSection(text, "status")
	if !subagentEnded(status) {
		return false
	}
	out := subagentOutcome{
		status: status,
		report: extractXMLSection(text, "report"),
		note:   extractXMLSection(text, "note"),
	}
	for _, rec := range h.subagents.children(parentID) {
		h.subagents.mu.Lock()
		matches := strings.EqualFold(strings.TrimSpace(rec.name), strings.TrimSpace(name)) && rec.waiter != nil
		var waiter chan subagentOutcome
		var watchCancel context.CancelFunc
		if matches {
			waiter = rec.waiter
			rec.waiter = nil
			rec.status = status
			watchCancel = rec.remoteWatchCancel
			rec.remoteWatchCancel = nil
		}
		h.subagents.mu.Unlock()
		if matches {
			if watchCancel != nil {
				watchCancel()
			}
			waiter <- out
			return true
		}
	}
	return false
}

// watchRemoteSubagent monitors a remote child conversation and settles `rec` if the remote child terminates without
// pushing a direct WakeConversation report (or in standalone unit tests).
func (h *Handler) watchRemoteSubagent(ctx context.Context, targetNode string, rec *subagentRec) {
	if h.convClient == nil {
		return
	}
	checkChild := func(c *conversationsv1.ConversationItem) bool {
		if c == nil {
			return false
		}
		st := strings.TrimSpace(c.GetSubagentStatus())
		if !subagentEnded(st) {
			return false
		}
		h.subagents.mu.Lock()
		alreadyEnded := subagentEnded(rec.status)
		waiter := rec.waiter
		h.subagents.mu.Unlock()
		if alreadyEnded {
			return true
		}
		report, note := h.readRemoteChildFinalReply(ctx, targetNode, rec.childID, st)
		if waiter != nil {
			h.endSubagent(rec, subagentOutcome{status: st, report: report, note: note})
		} else {
			// Give a brief grace window so any direct push from targetNode with exact finish_subagent text wins first.
			select {
			case <-ctx.Done():
				return true
			case <-time.After(250 * time.Millisecond):
			}
			h.subagents.mu.Lock()
			stillOpen := !subagentEnded(rec.status)
			h.subagents.mu.Unlock()
			if stillOpen {
				h.endSubagent(rec, subagentOutcome{status: st, report: report, note: note})
			}
		}
		return true
	}

	rCtx := node.WithTargetNode(ctx, targetNode)
	if stream, err := h.convClient.WatchConversations(rCtx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{
		Target:        &commonv1.NodeTarget{NodeId: targetNode},
		DirectoryOnly: true,
	})); err == nil {
		defer stream.Close()
		for stream.Receive() {
			msg := stream.Msg()
			if msg.GetConversationId() == rec.childID && msg.GetConversation() != nil {
				if checkChild(msg.GetConversation()) {
					return
				}
			}
		}
	}

	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			gCtx, cancel := context.WithTimeout(node.WithTargetNode(ctx, targetNode), 3*time.Second)
			res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
				Target:         &commonv1.NodeTarget{NodeId: targetNode},
				ConversationId: rec.childID,
			}))
			cancel()
			if err == nil && checkChild(res.Msg.GetConversation()) {
				return
			}
		}
	}
}

func (h *Handler) readRemoteChildFinalReply(ctx context.Context, targetNode, childID, status string) (report, note string) {
	lCtx, cancel := context.WithTimeout(node.WithTargetNode(ctx, targetNode), 3*time.Second)
	defer cancel()
	res, err := h.convClient.ListRounds(lCtx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         &commonv1.NodeTarget{NodeId: targetNode},
		ConversationId: childID,
		Page:           &commonv1.PageRequest{Limit: 1},
	}))
	if err != nil || len(res.Msg.GetRounds()) == 0 {
		return "", ""
	}
	last := res.Msg.GetRounds()[len(res.Msg.GetRounds())-1]
	if fr := last.GetFinalReply(); fr != nil {
		report = firstNonBlank(fr.GetTitle(), fr.GetDetail())
	}
	if status == subagentFailed && last.GetHasError() {
		note = "Remote sub-agent turn ended with an error."
	}
	return report, note
}

func (s *managedACPSession) handleSubagentFinish(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.SubagentFinishParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	rec := s.host.ensureSubagentRec(ctx, s.conversationID)
	if rec == nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "this session is not a sub-agent"}
	}
	result := strings.TrimSpace(p.Result)
	if result == "" {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "result is required"}
	}
	s.host.subagents.mu.Lock()
	rec.finishCalled, rec.finishResult = true, result
	s.host.subagents.mu.Unlock()
	return map[string]any{}, nil
}

func (s *managedACPSession) handleAgentMessage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.AgentMessageParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	to, text := strings.TrimSpace(p.To), strings.TrimSpace(p.Message)
	if to == "" || text == "" {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "to and message are required"}
	}
	h := s.host
	if self := h.ensureSubagentRec(ctx, s.conversationID); self != nil {
		if !strings.EqualFold(to, "parent") {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: `a sub-agent can only message its caller: to = "parent"`}
		}
		body := fmt.Sprintf("<message from=%q>\n%s\n</message>\nReply with send_message (to: %q) if it needs an answer.", self.name, text, self.name)
		if h.isManaged(self.childID) {
			body = fmt.Sprintf("<message from=%q>\n%s\n</message>\nIf a decision is needed, reply via the batch management tool to %q.", self.name, text, self.childID)
		}
		delivery, err := h.trackedMail(self.childID, self.parentNode, self.parentID, "subagent-mail", self.name, body)
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "deliver to the caller: " + err.Error()}
		}
		return acp.AgentMessageResult{Delivery: delivery}, nil
	}
	child, err := h.findChild(ctx, s.conversationID, to)
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	delivery, err := h.messageChild(child, text)
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	return acp.AgentMessageResult{Delivery: delivery}, nil
}

func (h *Handler) messageChild(child *subagentRec, text string) (string, error) {
	selfID := h.env.EffectiveNodeID()
	h.subagents.mu.Lock()
	ended := subagentEnded(child.status)
	childNode := child.childNode
	h.subagents.mu.Unlock()
	if ended && (childNode == "" || node.IsLocal(childNode, selfID)) {
		h.inbox.mu.Lock()
		delete(h.inbox.interrupted, child.childID)
		h.inbox.mu.Unlock()
	}
	body := fmt.Sprintf("<message from=\"parent\">\n%s\n</message>\nAnswer with send_message (to: \"parent\"); when your work is complete again, call finish_subagent.", text)
	if h.isManaged(child.parentID) {
		body = fmt.Sprintf("<message from=\"parent\">\n%s\n</message>\nUse the mounted report tool for blockers or the final result.", text)
	}
	return h.trackedMail(child.parentID, childNode, child.childID, "agent-mail", "主代理", body)
}

func (s *managedACPSession) handleSubagentStop(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.SubagentStopParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	h := s.host
	child, err := h.findChild(ctx, s.conversationID, strings.TrimSpace(p.Name))
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	h.subagents.mu.Lock()
	status := child.status
	h.subagents.mu.Unlock()
	if subagentEnded(status) {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: fmt.Sprintf("sub-agent %q has already ended (%s)", child.name, status)}
	}
	if err := h.stopSubagent(child, "Stopped by its caller."); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "stop: " + err.Error()}
	}
	return map[string]any{}, nil
}

func (h *Handler) findChild(ctx context.Context, parentID, name string) (*subagentRec, error) {
	key := strings.TrimSpace(name)
	if key == "" {
		return nil, errors.New("name is required")
	}
	match := func(recs []*subagentRec) *subagentRec {
		for _, rec := range recs {
			if rec.childID == key || strings.EqualFold(strings.TrimSpace(rec.name), key) {
				return rec
			}
		}
		return nil
	}
	if rec := match(h.managedChildren(parentID)); rec != nil {
		return rec, nil
	}
	if h.convClient != nil {
		lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := h.convClient.ListConversations(lCtx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
			Target: &commonv1.NodeTarget{NodeId: "local"}, Page: &commonv1.PageRequest{Limit: 500}, IncludeArchived: true,
		}))
		if err == nil {
			for _, c := range res.Msg.GetItems() {
				if c.GetParentConversationId() == parentID && !c.GetReadOnly() &&
					(c.GetId() == key || strings.EqualFold(strings.TrimSpace(c.GetTitle()), key)) {
					if rec := h.ensureSubagentRec(ctx, c.GetId()); rec != nil {
						return rec, nil
					}
				}
			}
		}
	}
	var names []string
	for _, rec := range h.subagents.children(parentID) {
		names = append(names, strconv.Quote(rec.name))
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("no sub-agent named %q (you have dispatched none)", key)
	}
	return nil, fmt.Errorf("no sub-agent named %q; yours are %s", key, strings.Join(names, ", "))
}

func (s *managedACPSession) handleWaitExpect(_ context.Context, raw json.RawMessage) (any, error) {
	var p acp.WaitExpectParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	if strings.TrimSpace(p.Reason) == "" || p.Minutes < 1 {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "reason and minutes (>= 1) are required"}
	}
	s.host.expectWait(s.conversationID, strings.TrimSpace(p.Reason), time.Duration(p.Minutes)*time.Minute)
	return map[string]any{}, nil
}

const watchdogMaxNudges = 3

var testWatchdogLimit time.Duration

func watchdogLimit() time.Duration {
	if testWatchdogLimit > 0 {
		return testWatchdogLimit
	}
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("VTL_WAIT_WATCHDOG_MINUTES"))); err == nil && v > 0 {
		return time.Duration(v) * time.Minute
	}
	return 10 * time.Minute
}

type waitWatch struct {
	timer    *time.Timer
	nudges   int
	nudged   bool
	expected time.Duration
	reason   string
}

type watchdogState struct {
	mu    sync.Mutex
	watch map[string]*waitWatch
}

func (h *Handler) expectWait(convID, reason string, d time.Duration) {
	h.watchdog.mu.Lock()
	defer h.watchdog.mu.Unlock()
	if h.watchdog.watch == nil {
		h.watchdog.watch = map[string]*waitWatch{}
	}
	w := h.watchdog.watch[convID]
	if w == nil {
		w = &waitWatch{}
		h.watchdog.watch[convID] = w
	}
	w.expected, w.reason = d, reason
}

func (h *Handler) armWatchdog(convID string, pending []string) {
	if h.isManaged(convID) {
		return
	}
	h.watchdog.mu.Lock()
	defer h.watchdog.mu.Unlock()
	if h.watchdog.watch == nil {
		h.watchdog.watch = map[string]*waitWatch{}
	}
	w := h.watchdog.watch[convID]
	if w == nil {
		w = &waitWatch{}
		h.watchdog.watch[convID] = w
	}
	if !w.nudged {
		w.nudges = 0
	}
	w.nudged = false
	if w.timer != nil {
		w.timer.Stop()
	}
	if w.nudges >= watchdogMaxNudges {
		return
	}
	limit := watchdogLimit()
	if w.expected > 0 {
		limit = w.expected + 2*time.Minute
	}
	w.timer = time.AfterFunc(limit, func() { h.watchdogFire(convID, limit, pending) })
}

func (h *Handler) disarmWatchdog(convID string) {
	h.watchdog.mu.Lock()
	defer h.watchdog.mu.Unlock()
	if w := h.watchdog.watch[convID]; w != nil && w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

func (h *Handler) watchdogFire(convID string, waited time.Duration, pending []string) {
	h.watchdog.mu.Lock()
	w := h.watchdog.watch[convID]
	if w == nil {
		h.watchdog.mu.Unlock()
		return
	}
	w.timer = nil
	w.nudges++
	w.nudged = true
	w.expected = 0
	nudges := w.nudges
	h.watchdog.mu.Unlock()

	text := fmt.Sprintf("You have been waiting for %d minutes with nothing happening.", int(waited.Minutes()))
	if len(pending) > 0 {
		text += " Still pending: " + strings.Join(pending, "; ") + "."
	}
	text += " Check on what you are waiting for (vantaloom_process_output for a command, send_message for a sub-agent). " +
		"If the wait is normal, call expect_wait with how much longer it should take, then end your turn."
	if _, err := h.mailAgent(convID, "watchdog", "看门狗", text); err != nil {
		fmt.Fprintf(os.Stderr, "[acp-host] watchdog %s: %v\n", convID, err)
	}
	if nudges >= watchdogMaxNudges {
		if rec := h.subagents.get(convID); rec != nil {
			_, _ = h.mailAgentOnNode(rec.parentNode, rec.parentID, "watchdog", rec.name, fmt.Sprintf(
				"Sub-agent %q may be stuck: it has waited %d times without progress. Check on it with send_message (to: %q) or stop it with stop_subagent.",
				rec.name, nudges, rec.name))
		}
	}
}

func (h *Handler) StopSubagentsCutByRestart(ctx context.Context) error {
	if h.convClient == nil {
		return nil
	}
	selfID := h.env.EffectiveNodeID()
	res, err := h.convClient.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"}, Page: &commonv1.PageRequest{Limit: 500}, IncludeArchived: true,
	}))
	if err != nil {
		return err
	}
	for _, c := range res.Msg.GetItems() {
		st := c.GetSubagentStatus()
		if st != subagentRunning && st != subagentWaiting {
			continue
		}
		h.setSubagentStatus(c.GetId(), subagentStopped)
		if c.GetReadOnly() {
			continue
		}
		note := subagentNotification(c.GetTitle(), subagentOutcome{status: subagentStopped, note: "Interrupted by a restart of Vantaloom."})
		parentNode := strings.TrimSpace(c.GetParentNodeId())
		aCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		targetMeta := "local"
		if parentNode != "" && !node.IsLocal(parentNode, selfID) {
			targetMeta = node.NormalizeID(parentNode)
			aCtx = node.WithTargetNode(aCtx, targetMeta)
		}
		_, _ = h.convClient.AppendQueuedPrompt(aCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: targetMeta},
			ConversationId: c.GetParentConversationId(),
			Item:           &conversationsv1.QueuedPromptItem{Kind: inboxKindNotice, Content: note, Source: "subagent-report", SourceLabel: c.GetTitle()},
		}))
		cancel()
	}
	return nil
}
