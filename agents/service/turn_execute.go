package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

type turnState struct {
	fileSnapshot turnFileSnapshot
	seq          uint64
	segmentSeq   uint64
	runID        string
	roundID      string
	modeID       string
	startedAt    time.Time
	promptCtx    context.Context
	cancelPrompt context.CancelFunc
	doneCh       chan struct{}
	reqSnap      *acphostv1.StartTurnRequest

	thoughtEventID      string
	thoughtBuf          strings.Builder
	thoughtSignature    string
	thoughtRedactedData string
	thoughtItemID       string
	thoughtDirty        bool
	thoughtFlushed      bool

	replyEventID    string
	replyBuf        strings.Builder
	replyDirty      bool
	replyFlushed    bool
	hadAnyReply     bool
	lastReplyAt     time.Time // last nonempty ACP text chunk, under s.mu
	replyIsError    bool      // the reply ends with the agent's report of an error (errorReplyMarker)
	lastReply       string    // text of the latest reply segment (what a sub-agent hands back)
	resolvedModelID string
	sawUsageUpdate  bool
	sawOutput       bool // the agent showed or did something

	openTools map[string]*trackedToolEvent // toolCallId -> trackedToolEvent

	// planSeq numbers the plan snapshots this turn published: every publish is its own event, so each plan
	// tool call keeps the plan as it was right after that call and the latest one is the current plan.
	planSeq uint32

	// inboxClosed: the agent returned a take it could not deliver (inbox_return.go); nothing more is handed to this
	// turn — it all goes with the next one.
	inboxClosed bool

	// agent: set on a turn the agent started by itself (agent_turn.go); nil on a prompted turn.
	agent *agentTurn
}

// runTurn runs one prompt turn. registered (may be nil) is called once the turn is the session's active turn, or when
// runTurn gives up before that.
func (s *managedACPSession) runTurn(ctx context.Context, req *acphostv1.StartTurnRequest, registered func()) (string, error) {
	if registered == nil {
		registered = func() {}
	}
	defer registered()
	stoppedInStart := func() (string, error) {
		registered()
		s.host.turnStoppedInStart(s.conversationID)
		return "cancelled", ctx.Err()
	}
	releaseLease := s.host.env.AcquireLease("acp.turn:" + s.conversationID)
	defer releaseLease()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("acp session is closed")
	}
	if prev := s.activeTurn; prev != nil && prev.cancelPrompt != nil {
		prev.cancelPrompt()
	}
	prevDone := s.lastTurnDone
	s.mu.Unlock()

	if prevDone != nil {
		select {
		case <-prevDone:
		case <-ctx.Done():
			return stoppedInStart()
		case <-time.After(4 * time.Second):
		}
	}

	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return stoppedInStart()
	}
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("acp session is closed")
	}
	var supersededTools []*trackedToolEvent
	if prev := s.activeTurn; prev != nil {
		if prev.cancelPrompt != nil {
			prev.cancelPrompt()
		}
		for _, tc := range prev.openTools {
			if tc.status == "running" || tc.status == "pending" {
				supersededTools = append(supersededTools, tc)
			}
		}
		clear(prev.openTools)
	}
	seq := s.host.globalTurnSeq.Add(1)
	roundTag := sanitizePathToken(adapterkit.FirstNonEmpty(req.GetRoundId(), s.conversationID))
	runID := fmt.Sprintf("run-%s-%d", roundTag, seq)
	promptCtx, cancelPrompt := context.WithCancel(ctx)
	ts := &turnState{
		seq:          seq,
		runID:        runID,
		roundID:      req.GetRoundId(),
		modeID:       turnPermissionMode(req.GetModeId()),
		startedAt:    time.Now(),
		promptCtx:    promptCtx,
		cancelPrompt: cancelPrompt,
		doneCh:       make(chan struct{}),
		reqSnap:      req.CloneVT(),
		openTools:    make(map[string]*trackedToolEvent),
	}
	defer close(ts.doneCh)
	s.activeTurn = ts
	s.lastTurnMode = ts.modeID
	if s.turnsStarted > 0 {
		s.stderrTurnFrom = s.stderrTail.Len()
	}
	s.turnsStarted++
	s.lastTurnDone = ts.doneCh
	s.mu.Unlock()
	registered()

	if len(supersededTools) > 0 {
		failedStatus := "failed"
		for _, tc := range supersededTools {
			durMs := uint64(time.Since(tc.startedAt).Milliseconds())
			s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
				ConversationId: s.conversationID,
				EventId:        tc.eventID,
				Status:         &failedStatus,
				DurationMs:     &durMs,
				FinalFlush:     true,
			})
		}
	}

	s.pendingMu.Lock()
	s.mu.Lock()
	current := s.activeTurn == ts && !s.closed && promptCtx.Err() == nil
	s.mu.Unlock()
	if current {
		s.host.setConversationRunning(s.conversationID, true, false)
	}
	s.pendingMu.Unlock()

	// Coalesce high-frequency streaming deltas (`35ms` tick) so 10k chunks/sec never thrash IPC or disk!
	flushDone := make(chan struct{})
	stopFlusher := make(chan struct{})
	go func() {
		defer close(flushDone)
		ticker := time.NewTicker(35 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.flushStreamingBuffers(seq, false)
			case <-stopFlusher:
				return
			}
		}
	}()

	abortWithConfigErr := func(op string, cfgErr error) (string, error) {
		close(stopFlusher)
		<-flushDone
		wrapped := fmt.Errorf("acp %s failed: %w", op, cfgErr)
		s.finalizeTurn(seq, wrapped)
		var rpcErr *acp.RPCError
		if errors.Is(cfgErr, context.Canceled) || (errors.As(cfgErr, &rpcErr) && rpcErr.Code == acp.CodeRequestCancelled) {
			return "cancelled", nil
		}
		return "error", wrapped
	}

	// L75: a turn that goes through builtin.auto-approval warms what it will call (the JEV connection) before the first
	// command needs it.
	if s.turnNeedsGate(req.GetModeId()) {
		s.host.warmGate(s.conversationID, req.GetModeId())
	}
	if reqMode := strings.TrimSpace(req.GetModeId()); reqMode != "" && !s.isV2 {
		wireMode, skipWire := s.resolveWireModeID(reqMode)
		if !skipWire {
			if err := s.peer.Call(promptCtx, acp.MethodSessionSetMode, acp.SessionSetModeParams{
				SessionID: s.acpSessionID,
				ModeID:    wireMode,
			}, nil); err != nil {
				var rpcErr *acp.RPCError
				if !(isHostPermissionPolicyMode(reqMode) && errors.As(err, &rpcErr) && (rpcErr.Code == acp.CodeMethodNotFound || rpcErr.Code == acp.CodeInvalidParams)) {
					return abortWithConfigErr("session/set_mode", err)
				}
			}
		}
	}
	turnModelID := strings.TrimSpace(req.GetModelId())
	if modelID := turnModelID; modelID != "" && modelID != "default" {
		if s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
			if idx := strings.Index(modelID, "::"); idx >= 0 && idx+2 < len(modelID) {
				modelID = modelID[idx+2:]
			}
		}
		turnModelID = modelID
		useLegacySetModel := len(s.configOptionIDs) > 0 && !slices.Contains(s.configOptionIDs, "model") && s.hasLegacyModels
		if useLegacySetModel {
			if err := s.peer.Call(promptCtx, "session/set_model", map[string]any{
				"sessionId": s.acpSessionID,
				"modelId":   modelID,
			}, nil); err != nil {
				return abortWithConfigErr("session/set_model", err)
			}
		} else {
			// The reply is the agent's full config state after the switch (L87: the new model's thinking levels).
			var setRes json.RawMessage
			if err := s.peer.Call(promptCtx, acp.MethodSessionSetConfig, acp.SessionSetConfigOptionParams{
				SessionID: s.acpSessionID,
				ConfigID:  s.modelConfigID(),
				Value:     modelID,
			}, &setRes); err != nil {
				var rpcErr *acp.RPCError
				if s.hasLegacyModels && errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeMethodNotFound {
					if legacyErr := s.peer.Call(promptCtx, "session/set_model", map[string]any{
						"sessionId": s.acpSessionID,
						"modelId":   modelID,
					}, nil); legacyErr != nil {
						return abortWithConfigErr("session/set_model", legacyErr)
					}
				} else {
					return abortWithConfigErr("session/set_config_option(model)", err)
				}
			} else {
				s.adoptConfigOptions(configOptionsReply(setRes))
			}
		}
		s.noteTurnModelApplied(turnModelID)
	}
	appliedEff, effortDeferred, effErr := s.applyTurnEffort(promptCtx, turnModelID, req.GetEffort())
	if effErr != nil {
		return abortWithConfigErr("session/set_config_option(effort)", effErr)
	}

	// The agent has this turn's mode / model / effort now: record what actually took effect onto the conversation.
	recordedReq := req
	if effortDeferred {
		cloned := req.CloneVT()
		cloned.Effort = appliedEff
		recordedReq = cloned
		_ = s.host.nextTurn.set(s.conversationID, turnSettings{
			modelID: strings.TrimSpace(req.GetModelId()),
			modeID:  strings.TrimSpace(req.GetModeId()),
			effort:  normalizeTurnEffort(req.GetEffort()),
		})
	}
	s.host.recordTurnSettings(s.conversationID, recordedReq)

	// "/plan <task>" (a turn-mode command the agent announced) runs this turn in that mode (turn_mode.go).
	wirePrompt, promptMeta, modeErr := s.splitTurnMode(req.GetPromptText(), len(req.GetAttachments()) > 0)
	if modeErr != nil {
		close(stopFlusher)
		<-flushDone
		s.finalizeTurn(seq, modeErr)
		return "error", modeErr
	}
	// The user's skill marks go to the agent as "skill:name" (their text comes with the turn context, turn_context.go).
	wirePrompt = skillMarksForAgent(wirePrompt)
	// A restarted agent gets the history with this first message — never in front of a command (history_handoff.go).
	withHistory, handoffErr := s.withHandoff(promptCtx, wirePrompt)
	if handoffErr != nil {
		close(stopFlusher)
		<-flushDone
		s.finalizeTurn(seq, handoffErr)
		var rpcErr *acp.RPCError
		if errors.Is(handoffErr, context.Canceled) || (errors.As(handoffErr, &rpcErr) && rpcErr.Code == acp.CodeRequestCancelled) {
			return "cancelled", nil
		}
		return "error", handoffErr
	}
	history := strings.TrimSpace(strings.TrimSuffix(withHistory, wirePrompt))
	wirePrompt = withHistory
	attachText, attachImages := s.promptAttachments(req.GetAttachments())
	wirePrompt += attachText
	// @文件 / @文件夹 / @会话 references in the user's text (prompt_references.go).
	_, folders := s.folders()
	wirePrompt += s.host.promptReferences(ctx, s.conversationID, req.GetPromptText(), folders, s.host.scratchpadOf(s.conversationID))
	told := s.toldContext()
	// Skills / memory / task-mode that changed since this agent process was last told (turn_context.go).
	ctxText, ctxErr := s.turnContextText(ctx, req.GetPromptText())
	if ctxErr != nil {
		close(stopFlusher)
		<-flushDone
		if history != "" {
			s.mu.Lock()
			s.pendingHandoffPreamble = history
			s.mu.Unlock()
		}
		s.finalizeTurn(seq, ctxErr)
		return "error", ctxErr
	}
	retry := turnRetryOf(ctx)
	wirePrompt += retry.note() + ctxText
	s.startFileSnapshot(ts)
	defer s.finishFileSnapshot(ts)
	s.notifyTaskModeTurnStarted(ctx, ts.roundID, isAutoContinuedTurn(ctx))
	if s.takeToolReload() {
		if promptMeta == nil {
			promptMeta = map[string]any{}
		}
		promptMeta[acp.MetaReloadTools] = true
	}
	if strings.TrimSpace(ts.roundID) != "" {
		if promptMeta == nil {
			promptMeta = map[string]any{}
		}
		promptMeta["roundId"] = s.notePrompt(ts.roundID, history, retry != nil && retry.resumes, told)
	}
	if s.gatewayRetriesHTTP(promptCtx, turnModelID) {
		if promptMeta == nil {
			promptMeta = map[string]any{}
		}
		promptMeta[acp.MetaGatewayRetries] = true
	}
	promptBlocks := append([]acp.ContentBlock{acp.TextBlock(wirePrompt)}, attachImages...)

	wireCallCtx, cancelWireCall := context.WithCancel(ctx)
	defer cancelWireCall()
	promptCallDone := make(chan struct{})
	go func() {
		select {
		case <-promptCtx.Done():
			if s.acpSessionID != "" {
				_ = s.peer.Notify(acp.MethodSessionCancel, acp.SessionCancelParams{SessionID: s.acpSessionID})
			}
			// Allow the ACP agent up to 3.5s to return its clean {"stopReason":"cancelled"} response
			// before abandoning the JSON-RPC call on the wire.
			timer := time.NewTimer(3500 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-promptCallDone:
			case <-timer.C:
				cancelWireCall()
			}
		case <-promptCallDone:
		}
	}()

	var promptRes acp.SessionPromptResult
	var promptErr error
	s.host.timings.record("conversation=%s round=%s turn=%d stage=prompt_started elapsed_ms=%d",
		timingID(s.conversationID), timingID(req.GetRoundId()), ts.seq, time.Since(ts.startedAt).Milliseconds())
	promptStarted := time.Now()
	for attempt := 0; attempt < 10; attempt++ {
		promptErr = s.peer.Call(wireCallCtx, acp.MethodSessionPrompt, acp.SessionPromptParams{
			SessionID: s.acpSessionID,
			Prompt:    promptBlocks,
			Meta:      promptMeta,
		}, &promptRes)
		if promptErr == nil || promptCtx.Err() != nil {
			break
		}
		var rpcErr *acp.RPCError
		if errors.As(promptErr, &rpcErr) && strings.Contains(strings.ToLower(rpcErr.Message), "running prompt is being cancelled") {
			select {
			case <-promptCtx.Done():
				promptErr = promptCtx.Err()
			case <-time.After(150 * time.Millisecond):
				continue
			}
		}
		break
	}
	close(promptCallDone)
	promptReturned := time.Now()
	s.mu.Lock()
	lastReplyAt := ts.lastReplyAt
	round := ts.roundID
	s.mu.Unlock()
	if promptCtx.Err() != nil && promptErr == nil {
		promptErr = context.Canceled
	}

	close(stopFlusher)
	<-flushDone
	flushWait := time.Since(promptReturned)
	gap := int64(-1)
	if !lastReplyAt.IsZero() {
		gap = promptReturned.Sub(lastReplyAt).Milliseconds()
	}
	s.host.timings.record("conversation=%s round=%s turn=%d stage=prompt_returned returned_ms=%d elapsed_ms=%d last_reply_gap_ms=%d flush_wait_ms=%d failed=%t",
		timingID(s.conversationID), timingID(round), ts.seq, promptReturned.UnixMilli(), promptReturned.Sub(promptStarted).Milliseconds(),
		gap, flushWait.Milliseconds(), promptErr != nil)
	if promptErr != nil || promptRes.StopReason == "cancelled" {
		s.host.env.ReportError("acp.prompt", promptErr)
		s.settlePrompt(ts, history)
	}

	s.mu.Lock()
	sawLiveUsage := ts.sawUsageUpdate
	s.mu.Unlock()
	if promptErr == nil && !sawLiveUsage && promptRes.Usage != nil {
		uTok := promptRes.Usage.TotalTokens
		if uTok == 0 {
			uTok = promptRes.Usage.InputTokens + promptRes.Usage.OutputTokens
		}
		if uTok > 0 {
			s.recordMeasuredContextUsage(uTok, 0, nil)
		}
	}

	s.mu.Lock()
	sawOutput := ts.sawOutput
	s.mu.Unlock()
	if promptErr == nil && promptRes.StopReason != "cancelled" && !sawOutput && expectsReply(ctx, req.GetPromptText()) {
		promptErr = errEmptyReply
	}

	// Final deterministic flush + Turn Fence (W-12) + Dangling Tool Convergence (W-09)
	s.finalizeTurn(seq, promptErr)
	s.checkLazyNativeDirs()

	if promptErr != nil {
		var rpcErr *acp.RPCError
		if errors.Is(promptErr, context.Canceled) || (errors.As(promptErr, &rpcErr) && rpcErr.Code == acp.CodeRequestCancelled) {
			return "cancelled", nil
		}
		return "error", promptErr
	}
	return adapterkit.FirstNonEmpty(promptRes.StopReason, "end_turn"), nil
}

// errEmptyReply: the turn ended as if all was well, and nothing came of it. Left unsaid, the conversation just stops.
var errEmptyReply = errors.New("模型没有返回内容")

// expectsReply: an agent may carry out one of its commands without a word, and have nothing to say to a notice.
func expectsReply(ctx context.Context, promptText string) bool {
	return !isHostStartedTurn(ctx) && !strings.HasPrefix(strings.TrimSpace(promptText), "/")
}

func (s *managedACPSession) cancelActiveTurn() bool {
	s.mu.Lock()
	ts := s.activeTurn
	acpSID := s.acpSessionID
	var seq uint64
	if ts != nil {
		seq = ts.seq
	}
	s.mu.Unlock()
	if ts == nil {
		return false
	}
	if acpSID != "" {
		_ = s.peer.Notify(acp.MethodSessionCancel, acp.SessionCancelParams{SessionID: acpSID})
	}
	if ts.cancelPrompt != nil {
		ts.cancelPrompt()
	}
	// Deterministically converge W-09 dangling tool calls / orphan approvals before `CancelTurn` marks running=false!
	s.finalizeTurn(seq, context.Canceled)
	return true
}

// lastTurnReplyText is the finished turn's last reply segment (finalizeTurn records it).
func (s *managedACPSession) lastTurnReplyText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTurnReply.text
}

func (s *managedACPSession) trySteerInFlight(ctx context.Context, ts *turnState, req *acphostv1.SteerTurnRequest) bool {
	if s.isClosed() || ts == nil {
		return false
	}
	// Seal any pre-steer thought/reply chunks onto the old round before pivoting to the steered user round!
	s.flushStreamingBuffers(ts.seq, true)

	s.mu.Lock()
	if s.closed || s.activeTurn != ts {
		s.mu.Unlock()
		return false
	}
	prevRoundID := ts.roundID
	prevReplyAt := ts.lastReplyAt
	prevModeID := ts.modeID
	ts.thoughtEventID = ""
	ts.thoughtBuf.Reset()
	ts.thoughtSignature = ""
	ts.thoughtRedactedData = ""
	ts.thoughtItemID = ""
	ts.thoughtDirty = false
	ts.thoughtFlushed = false
	ts.replyEventID = ""
	ts.replyBuf.Reset()
	ts.lastReplyAt = time.Time{}
	ts.replyDirty = false
	ts.replyFlushed = false
	ts.replyIsError = false
	ts.segmentSeq++
	if newRound := strings.TrimSpace(req.GetRoundId()); newRound != "" {
		ts.roundID = newRound
	}
	if newMode := strings.TrimSpace(req.GetModeId()); newMode != "" {
		ts.modeID = turnPermissionMode(newMode)
		s.lastTurnMode = ts.modeID
	}
	acpSID := s.acpSessionID
	s.mu.Unlock()

	sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var steerRes acp.SessionSteerResult
	err := s.peer.Call(sCtx, acp.MethodSessionSteer, acp.SessionSteerParams{
		SessionID: acpSID,
		Prompt:    []acp.ContentBlock{acp.TextBlock(req.GetPromptText())},
	}, &steerRes)
	if err == nil && steerRes.Steered {
		s.mu.Lock()
		if ts.roundID != prevRoundID {
			// The agent files it under the prompt it interrupted: it does not know this round by its id.
			steered := sentPrompt{roundID: ts.roundID, wireID: ts.roundID}
			if n := len(s.prompts); n > 0 {
				steered.told = s.prompts[n-1].told
			}
			s.prompts = append(s.prompts, steered)
		}
		if ts.reqSnap != nil {
			ts.reqSnap.ModeId = ts.modeID // what this turn starts from here on (sub-agents, the inbox) runs in the new mode
		}
		s.mu.Unlock()
		return true
	}

	s.mu.Lock()
	if s.activeTurn == ts {
		ts.roundID = prevRoundID
		if ts.lastReplyAt.IsZero() {
			ts.lastReplyAt = prevReplyAt
		}
		ts.modeID = prevModeID
		s.lastTurnMode = prevModeID
	}
	s.mu.Unlock()
	return false
}
