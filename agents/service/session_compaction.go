package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
)

func (s *managedACPSession) handleCompactionUpdate(u acp.NormalizedUpdate) {
	if isInternalProbeConvID(s.conversationID) {
		return
	}
	s.compactEventMu.Lock()
	defer s.compactEventMu.Unlock()
	s.mu.Lock()
	var roundID, runID string
	var seq uint64
	if s.activeTurn != nil {
		roundID = s.activeTurn.roundID
		runID = s.activeTurn.runID
		seq = s.activeTurn.seq
	} else {
		roundID = s.compactRoundID
	}
	evID := s.activeCompactEventID
	st := mapACPStatusToFlow(u.Status)
	if st == "running" || evID == "" {
		if evID == "" {
			if st != "running" && s.lastCompactEventID != "" && time.Since(s.lastCompactAt) < 10*time.Second {
				evID = s.lastCompactEventID
			} else if u.ToolCallID != "" {
				evID = fmt.Sprintf("cmp-%s-%s", sanitizePathToken(s.conversationID), sanitizePathToken(u.ToolCallID))
			} else {
				evID = fmt.Sprintf("cmp-%s-%d-%d", sanitizePathToken(s.conversationID), seq, time.Now().UnixMilli())
			}
			s.activeCompactEventID = evID
			s.activeCompactStartedAt = time.Now()
		}
	}
	var durationMs uint64
	if st == "done" || st == "failed" {
		if !s.activeCompactStartedAt.IsZero() {
			durationMs = uint64(time.Since(s.activeCompactStartedAt).Milliseconds())
		}
		s.lastCompactEventID = evID
		s.lastCompactAt = time.Now()
		if st == "done" {
			s.guardianCompactedAt = s.lastCompactAt.UnixMilli()
			s.guardianReminder = ""
		}
		s.activeCompactEventID = ""
		s.activeCompactStartedAt = time.Time{}
	}
	s.mu.Unlock()

	title := strings.TrimSpace(u.Title)
	if title == "" {
		switch st {
		case "running":
			title = "正在压缩上下文…"
		case "failed":
			title = "上下文压缩失败"
		default:
			title = "上下文已压缩"
		}
	}
	detail := strings.TrimSpace(u.Detail)
	if detail == "" && u.Content != nil {
		detail = strings.TrimSpace(u.Content.Text)
	}
	s.host.upsertCompactionEvent(s.conversationID, roundID, runID, s.runtimeID, evID, title, detail, st, durationMs, compactionPayload(u.Meta))
	if st == "done" {
		s.clearInjectedTurnContext()
		if metaUint(u.Meta, "postTokens") == 0 {
			s.forgetMeasuredContextUsage()
		}
	}
}

// compactionPayload keeps what the agent reported about a compaction (trigger, token counts it measured, the summary
// left in the context) for the trace; "" when it reported nothing.
func compactionPayload(meta map[string]any) string {
	info := map[string]any{}
	for _, k := range []string{"trigger", "preTokens", "postTokens", "summary", "earlierSummaries"} {
		if v, ok := meta[k]; ok && v != nil && v != "" {
			info[k] = v
		}
	}
	if len(info) == 0 {
		return ""
	}
	b, err := json.Marshal(map[string]any{"compaction": info})
	if err != nil {
		return ""
	}
	return string(b)
}

func (h *Handler) upsertCompactionEvent(convID, roundID, runID, runtimeID, evID, title, detail, status string, durationMs uint64, payloadJSON string) {
	if h.convClient == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if status == "" {
		status = "done"
	}
	isStreaming := status == "running"
	patchReq := &conversationsv1.PatchConversationEventRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		EventId:        evID,
		Title:          &title,
		Status:         &status,
		IsStreaming:    &isStreaming,
		FinalFlush:     !isStreaming,
	}
	if detail != "" {
		patchReq.Detail = &detail
	}
	if durationMs > 0 {
		patchReq.DurationMs = &durationMs
	}
	if payloadJSON != "" {
		patchReq.PayloadJson = &payloadJSON
	}
	if _, err := h.convClient.PatchConversationEvent(ctx, connect.NewRequest(patchReq)); err != nil {
		h.appendConvEvent(convID, &conversationsv1.ConversationEventItem{
			Id:              evID,
			RoundId:         roundID,
			RunId:           runID,
			Kind:            "compression",
			Title:           title,
			Detail:          detail,
			Status:          status,
			ModelLabel:      runtimeID,
			IsStreaming:     isStreaming,
			DurationMs:      durationMs,
			PayloadJson:     payloadJSON,
			CreatedAtUnixMs: time.Now().UnixMilli(),
		}, detail)
	}
}

// recordCompactCommand records "/compact [focus]" the user typed as their message, opening the round the compaction
// lands in (so it is not tacked onto the previous answer), and returns that round and the focus text.
func (h *Handler) recordCompactCommand(ctx context.Context, convID, commandText string) (string, string, error) {
	text := strings.TrimSpace(commandText)
	if text == "" || h.convClient == nil {
		return "", "", nil
	}
	instructions := strings.TrimSpace(strings.TrimPrefix(text, "/compact"))
	res, err := h.convClient.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		Text:           text,
		Source:         "user",
	}))
	if err != nil {
		return "", "", err
	}
	roundID := res.Msg.GetRound().GetRoundId()
	if roundID == "" {
		roundID = res.Msg.GetUserEvent().GetRoundId()
	}
	return roundID, instructions, nil
}

// Like a prompt, a new compaction can contact the upstream. Retire an idle
// relay before reuse, never a turn or a compaction already in flight.
func (h *Handler) sessionForCompaction(launch *acphostv1.StartTurnRequest) (*managedACPSession, error) {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	sess := h.sessions[launch.ConversationId]
	if sess == nil || sess.isClosed() {
		return nil, nil
	}
	if sess.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT ||
		sess.launchSettings.directConnection == (directConnectionFingerprint{}) {
		return sess, nil
	}
	// A credential change may require a restart even when the conversation
	// store is unavailable. Use the same snapshot to compare and to relaunch.
	if launch.LaunchConfigJson == "" && (launch.RuntimeId == "" || launch.RuntimeId == sess.runtimeID) {
		launch.LaunchConfigJson = sess.launchConfigJSON
	}
	state, _ := h.overridesStore.Get()
	if sess.launchSettings.directConnection == directConnectionID(state.Overrides[sess.runtimeID]) &&
		sess.launchSettings.directOptions == frozenDirectOptions(sess.runtimeID, launch.LaunchConfigJson) {
		return sess, nil
	}
	sess.mu.Lock()
	busy := sess.activeTurn != nil || sess.compacting || sess.taskModeEvalCancel != nil
	sess.mu.Unlock()
	if busy {
		return nil, compactionBusyError()
	}
	sess.superseded.Store(true)
	h.retireLocked(sess)
	go h.closeForRestart(sess, restartForConfig)
	return nil, nil
}

func compactionBusyError() error {
	busy := connect.NewError(connect.CodeFailedPrecondition, errors.New("会话正在运行中，请等待本轮完成后再压缩上下文"))
	busy.Meta().Set("Vantaloom-Compaction-Reason", "session-busy")
	return busy
}

// CompactSession triggers native context compaction on the conversation's ACP agent (`session/compact`,
// or `/compact` via `session/prompt` on external ACP servers like `agy acp` that implement compaction as a slash command),
// projects the `CompressionRow` into the conversation timeline, and persists the reduced post-compaction token count.
func (h *Handler) CompactSession(
	ctx context.Context,
	req *connect.Request[acphostv1.CompactSessionRequest],
) (*connect.Response[acphostv1.CompactSessionResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}

	launchCfgJSON := strings.TrimSpace(req.Msg.GetLaunchConfigJson())
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	modelID := strings.TrimSpace(req.Msg.GetModelId())
	effort := strings.TrimSpace(req.Msg.GetEffort())
	workspaceRoots := req.Msg.GetWorkspaceRoots()
	trackMode := req.Msg.GetTrackMode()
	var machines []string
	var remoteWorkspaces []*commonv1.MachinePath
	var persistedPreUsed, persistedWin uint64

	if h.convClient != nil {
		gCtx, gCancel := context.WithTimeout(ctx, 2*time.Second)
		convRes, gErr := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			ConversationId: convID,
		}))
		gCancel()
		if gErr == nil && convRes.Msg.GetConversation() != nil {
			c := convRes.Msg.GetConversation()
			if launchCfgJSON == "" {
				launchCfgJSON = strings.TrimSpace(c.GetLaunchConfigJson())
			}
			if rtID == "" {
				rtID = strings.TrimSpace(c.GetRuntime())
			}
			if modelID == "" {
				modelID = strings.TrimSpace(c.GetActiveModelId())
			}
			if effort == "" {
				effort = strings.TrimSpace(c.GetActiveEffort())
			}
			if len(workspaceRoots) == 0 {
				workspaceRoots = c.GetWorkspaceRoots()
			}
			machines, remoteWorkspaces = c.GetAccessibleMachineIds(), c.GetRemoteWorkspaces()
			if trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
				trackMode = parseTrackModeString(c.GetTrackMode())
			}
			persistedPreUsed = c.GetContextUsedTokens()
			persistedWin = c.GetContextWindowTokens()
		}
	}

	synthReq := &acphostv1.StartTurnRequest{
		ConversationId:       convID,
		RuntimeId:            rtID,
		ModelId:              modelID,
		ModeId:               req.Msg.GetModeId(),
		Effort:               effort,
		TrackMode:            trackMode,
		LaunchConfigJson:     launchCfgJSON,
		AccessibleMachineIds: machines,
	}
	sess, err := h.sessionForCompaction(synthReq)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		if rtID == "" {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("当前会话尚未绑定智能体，无法压缩上下文"))
		}
		// The same folders the next turn starts with; other ones would restart the agent right after it compacted.
		scratchpad, err := h.scratchpadFor(ctx, convID)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		roots, remoteMounts, _ := node.PartitionWorkspaces(workspaceRoots, remoteWorkspaces, h.env.EffectiveNodeID())
		synthReq.WorkspaceRoots = withScratchpadRoot(roots, scratchpad)
		synthReq.RemoteWorkspaces = remoteMounts
		ovState, _ := h.overridesStore.Get()
		ovEffective, hasOv, turnBaseRtID := resolveEffectiveOverrideForTurn(synthReq, ovState)
		reqTrack := h.resolveEffectiveTrackForTurn(ctx, trackMode, ovEffective, hasOv, turnBaseRtID)
		if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY ||
			reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
			if modelID == "" || strings.EqualFold(modelID, "default") {
				return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("未选择模型：请先选择模型后再压缩上下文"))
			}
		}
		contract, prefixHash := h.fetchHarnessContractAndHash(ctx, convID)
		spawned, err := h.spawnManagedSession(ctx, synthReq, contract, prefixHash, true)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		if persistedPreUsed > 0 {
			spawned.mu.Lock()
			if spawned.lastContextUsed == 0 {
				spawned.lastContextUsed = persistedPreUsed
			}
			if spawned.lastContextWindow == 0 && persistedWin > 0 {
				spawned.lastContextWindow = persistedWin
			}
			spawned.mu.Unlock()
		}
		h.sessMu.Lock()
		if raced := h.sessions[convID]; raced != nil && !raced.isClosed() {
			h.sessMu.Unlock()
			spawned.closeNow()
			sess = raced
		} else {
			h.sessions[convID] = spawned
			h.sessMu.Unlock()
			sess = spawned
		}
	}

	// A runtime can finish its own compaction while the guardian waits for
	// the turn to end. Only automatic requests carry a measurement time.
	measured, _ := strconv.ParseInt(req.Header().Get("Vantaloom-Usage-Measured-At"), 10, 64)
	sess.mu.Lock()
	if measured > 0 && sess.guardianCompactedAt >= measured {
		sess.mu.Unlock()
		return connect.NewResponse(&acphostv1.CompactSessionResponse{ConversationId: convID, Compacted: true}), nil
	}
	if sess.activeTurn != nil || sess.compacting {
		sess.mu.Unlock()
		return nil, compactionBusyError()
	}
	// While it compacts the conversation counts as busy: wakes, interjections and scheduled sends wait in the inbox
	// and are handed over when it is done (inbox.go handOverWaiting).
	sess.compacting = true
	// The stop button cancels compactCtx (CancelTurn → stopCompaction, compaction_stop.go).
	compactCtx, stopCompact := context.WithCancel(ctx)
	sess.stopCompact = stopCompact
	preTokens := sess.lastContextUsed
	if preTokens == 0 {
		preTokens = persistedPreUsed
	}
	sess.mu.Unlock()
	defer func() {
		sess.mu.Lock()
		sess.compacting = false
		sess.stopCompact = nil
		sess.mu.Unlock()
		stopCompact()
		go h.handOverWaiting(convID)
	}()

	// An agent restarted with a handoff relay has not been given the earlier conversation yet (it goes in with the next
	// message), so it has nothing to compact; say so instead of letting the agent fail with "no messages".
	sess.mu.Lock()
	handoffPending := strings.TrimSpace(sess.pendingHandoffPreamble) != ""
	sess.mu.Unlock()
	if handoffPending {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("这个智能体刚重新启动，之前的对话会随下一条消息交给它，现在还没有可压缩的内容"))
	}

	roundID, instructions, err := h.recordCompactCommand(ctx, convID, req.Msg.GetCommandText())
	if err != nil {
		return nil, err
	}
	if roundID == "" {
		roundID = req.Msg.GetRoundId()
	}
	sess.mu.Lock()
	sess.compactRoundID = roundID
	sess.mu.Unlock()
	defer func() {
		sess.mu.Lock()
		sess.compactRoundID = ""
		sess.mu.Unlock()
	}()

	h.setConversationRunning(convID, true, false)
	defer h.setConversationRunning(convID, false, false)

	var compactRes acp.SessionCompactResult
	err = sess.peer.Call(compactCtx, acp.MethodSessionCompact, acp.SessionCompactParams{
		SessionID:    sess.acpSessionID,
		Instructions: instructions,
	}, &compactRes)
	if stoppedByUser(ctx, compactCtx) {
		return h.compactionStopped(sess, convID, "", preTokens), nil
	}
	if err != nil {
		var rpcErr *acp.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeMethodNotFound {
			return h.compactExternalACPSessionViaRotation(ctx, compactCtx, sess, convID, roundID, modelID, req.Msg.GetModeId(), effort, preTokens)
		}
		if errors.As(err, &rpcErr) && strings.Contains(strings.ToLower(rpcErr.Message), "nothing to compact (session too small)") {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("暂时没有足够的旧消息可压缩。上下文用量还包含工具和系统说明，可以继续对话，积累更多历史后再试。"))
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	if compactRes.Compacted {
		sess.clearInjectedTurnContext()
	}
	if compactRes.PostTokens > 0 {
		sess.recordMeasuredContextUsage(compactRes.PostTokens, compactRes.ContextWindowTokens, nil)
	}
	sess.mu.Lock()
	postTok := sess.lastContextUsed
	if compactRes.PostTokens > 0 {
		postTok = compactRes.PostTokens
	}
	winTok := sess.lastContextWindow
	if compactRes.ContextWindowTokens > 0 {
		winTok = compactRes.ContextWindowTokens
	}
	sess.mu.Unlock()

	return connect.NewResponse(&acphostv1.CompactSessionResponse{
		ConversationId:      convID,
		Compacted:           compactRes.Compacted,
		PreTokens:           max(preTokens, compactRes.PreTokens),
		PostTokens:          postTok,
		ContextWindowTokens: winTok,
		SummaryMessage:      compactRes.SummaryMessage,
	}), nil
}
