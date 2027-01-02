package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func (h *Handler) StartTurn(
	ctx context.Context,
	req *connect.Request[acphostv1.StartTurnRequest],
) (started *connect.Response[acphostv1.StartTurnResponse], startErr error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	if strings.TrimSpace(req.Msg.GetPromptText()) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("prompt_text is required"))
	}
	// Serialize turn start against any in-flight RollbackContext on this conversation.
	// Once markTurnStarting runs, conversationBusy(convID) is true so RollbackContext rejects cleanly.
	lk := h.convMutationLock(convID)
	lk.Lock()
	if h.dataDir != "" {
		if pending, err := h.readCoordinator(convID, true); err != nil || pending != nil {
			lk.Unlock()
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("请先恢复中断的回退操作"))
		}
	}
	// A conversation closed for deletion starts nothing by itself; the user writing there opens it again
	// (conversation_close.go).
	if isHostStartedTurn(ctx) {
		if h.conversationClosed(convID) {
			lk.Unlock()
			return nil, connect.NewError(connect.CodeFailedPrecondition, errConversationClosed)
		}
	} else {
		h.reopenConversation(convID)
	}
	// Busy for the inbox from here until runTurn registers the turn, and stoppable (inbox.go markTurnStarting): until
	// then a stop finds no active turn to cancel.
	starting, registered := h.markTurnStarting(convID)
	lk.Unlock()
	releaseOnReturn := true
	defer func() {
		if !releaseOnReturn {
			return
		}
		registered()
		if starting.stopped() && startErr != nil {
			h.turnStoppedInStart(convID)
			startErr = connect.NewError(connect.CodeCanceled, context.Canceled)
		}
		starting.stop()
	}()
	ctx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	defer context.AfterFunc(starting.ctx, cancelStart)()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	contract, prefixHash := h.fetchHarnessContractAndHash(ctx, convID)

	turnReq := req.Msg
	wokenTurn := isHostStartedTurn(ctx)
	if h.convClient != nil && !strings.HasPrefix(convID, "_probe_models_") {
		gCtx, gCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		convRes, gErr := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: convID,
		}))
		gCancel()
		if gErr == nil && convRes.Msg.GetConversation() != nil {
			convItem := convRes.Msg.GetConversation()
			cloned := turnReq.CloneVT()
			if strings.TrimSpace(cloned.GetLaunchConfigJson()) == "" && strings.TrimSpace(convItem.GetLaunchConfigJson()) != "" {
				cloned.LaunchConfigJson = strings.TrimSpace(convItem.GetLaunchConfigJson())
			}
			// The record has the conversation's folders: the workbench writes them there before it sends, and a folder the
			// agent was given may not have reached the window that sends.
			if wokenTurn || len(cloned.GetWorkspaceRoots()) == 0 || len(convItem.GetWorkspaceRoots()) > 0 {
				cloned.WorkspaceRoots = slices.Clone(convItem.GetWorkspaceRoots())
			}
			// Always treat `builtin.conversations` as the single authoritative source of remote machine grants & mounts
			// (Workbench sends frozen `LaunchConfigJson` with empty `AccessibleMachineIds`/`RemoteWorkspaces`, and mid-session
			// machine revocation must take effect immediately on the very next turn!).
			cloned.AccessibleMachineIds = slices.Clone(convItem.GetAccessibleMachineIds())
			cloned.RemoteWorkspaces = cloneMachinePathSlice(convItem.GetRemoteWorkspaces())
			turnReq = cloned
		}
	}

	var retry *turnRetry
	if !wokenTurn && !isInternalProbeConvID(convID) {
		var err error
		if retry, err = h.failedAttempt(ctx, convID, strings.TrimSpace(turnReq.GetRoundId())); err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
		if retry != nil {
			turnReq = turnReq.CloneVT()
			turnReq.PromptText = retry.promptText(turnReq.GetPromptText())
			ctx = withTurnRetry(ctx, retry)
		}
	}

	if starting.stopped() {
		return nil, context.Canceled // before the inbox is handed to a turn that will not be
	}
	// The settings this turn starts with are the request's (a host-started turn had the composer's picks laid over
	// it already): the stored picks are spent (next_turn_settings.go).
	if err := h.nextTurn.clear(convID); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("spend the next turn's settings: %w", err))
	}
	turnReq = h.inboxForUserTurn(ctx, turnReq)

	// Partition workspace roots so "machine://<nodeId>/<path>" entries NEVER enter local filepath.Clean or cwd!
	selfNodeID := h.env.EffectiveNodeID()
	localUserRoots, remoteMounts, remoteNodes := node.PartitionWorkspaces(turnReq.GetWorkspaceRoots(), turnReq.GetRemoteWorkspaces(), selfNodeID)
	explicitMachines := normalizeExplicitMachineIDs(turnReq.GetAccessibleMachineIds(), selfNodeID)
	accessibleMachines := mergeRemoteMachineIDs(explicitMachines, remoteNodes, selfNodeID)

	// The conversation's scratchpad joins its local roots for every turn (after the user's local folders).
	scratchpad, err := h.scratchpadFor(ctx, convID)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	roots := withScratchpadRoot(localUserRoots, scratchpad)
	turnReq = turnReq.CloneVT()
	turnReq.WorkspaceRoots = roots
	turnReq.RemoteWorkspaces = remoteMounts
	turnReq.AccessibleMachineIds = explicitMachines
	turnReq.ModeId = turnPermissionMode(turnReq.GetModeId())
	h.setConvRemoteScopeWithExplicit(convID, explicitMachines, accessibleMachines, remoteMounts)
	ovState, _ := h.overridesStore.Get()
	ovEffective, hasOv, turnBaseRtID := resolveEffectiveOverrideForTurn(turnReq, ovState)
	var currentAlias string
	if hasOv {
		currentAlias = strings.TrimSpace(ovEffective.LaunchAlias)
	}
	reqTrack := h.resolveEffectiveTrackForTurn(ctx, turnReq.GetTrackMode(), ovEffective, hasOv, turnBaseRtID)
	if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		currentAlias = "" // prepareLaunchPlan does not use a subscription alias for direct endpoints.
	}
	wantSettings := computeLaunchSettingsSnapshotWithTrack(turnReq, ovState, reqTrack)
	// An external agent's sub-agent models live in its environment, and an adapter may have written the conversation's
	// model list into its config: a change restarts it before this turn (E6).
	convLaunch, subErr := h.conversationLaunchFor(ctx, turnReq, ovState)
	if subErr != nil {
		h.setConversationRunning(convID, false, false)
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("conversation models: %w", subErr))
	}
	wantSettings.subagentModels = convLaunch.key
	wantSettings.conversationModels = convLaunch.models.key
	wantSettings.startModel = launchModelKey(turnReq.GetModelId())
	wantSettings.officialSkills = convLaunch.skillsKey

	if turnReq.GetCustomCommand() == nil && !isInternalProbeConvID(convID) {
		reqModel := strings.TrimSpace(turnReq.GetModelId())
		if reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY ||
			reqTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
			if reqModel == "" || strings.EqualFold(reqModel, "default") {
				h.setConversationRunning(convID, false, false)
				return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("未选择模型：请先选择模型后再发送"))
			}
		}
		if convLaunch.models.restricted {
			if reqModel == "" || !slices.ContainsFunc(convLaunch.models.ids, func(id string) bool {
				return strings.EqualFold(id, reqModel)
			}) {
				h.setConversationRunning(convID, false, false)
				return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("模型 %q 未在当前会话的可用模型中启用", reqModel))
			}
		}
	}

	// From here on the retry is under way; what goes wrong now is a failure of its own. (Running first: the workbench
	// loads the round anew when an event goes.)
	if retry != nil {
		h.setConversationRunning(convID, true, false)
		for _, id := range retry.errors {
			h.removeConvEvent(convID, id)
		}
	}

	// Installed MCP servers: what this conversation sees from this user turn until the next (mcp_aggregator.go).
	// Listing may first start servers, so the conversation shows as running meanwhile.
	if h.agentMCP != nil && !skipsMountedTools(convID) {
		h.setConversationRunning(convID, true, false)
	}
	exclSource := h.officialExcludedSource(ctx, turnBaseRtID, reqTrack, ovState)
	toolView, viewErr := h.refreshMCPView(ctx, convID, reqTrack, exclSource)
	if starting.stopped() {
		return nil, context.Canceled
	}
	if viewErr != nil {
		h.setConversationRunning(convID, false, false)
		h.appendStructuredTurnError(convID, turnReq.GetRoundId(), "", turnReq.GetRuntimeId(),
			fmt.Sprintf("err-tools-%s-%d", sanitizePathToken(convID), time.Now().UnixMilli()), viewErr, "")
		return nil, connect.NewError(connect.CodeFailedPrecondition, viewErr)
	}

	h.sessMu.Lock()
	sess := h.sessions[convID]
	var sessionRoots []string
	var foldersInPlace bool
	if sess != nil {
		sessionRoots, foldersInPlace = sess.foldersInPlace(roots)
	}
	if sess != nil && !sess.modelsBaked {
		wantSettings.conversationModels = "" // the agent reads its models per turn: nothing to restart for
	}
	if sess != nil && !sess.restartOnModelChange {
		wantSettings.startModel = "" // the agent switches models within the session
	}
	if sess != nil && (sess.isClosed() || retry.needsFreshAgent() ||
		(turnReq.GetRuntimeId() != "" && sess.runtimeID != turnReq.GetRuntimeId()) ||
		(reqTrack != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED && sess.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED && sess.trackMode != reqTrack) ||
		sess.launchAlias != currentAlias ||
		!foldersInPlace ||
		sess.launchSettings != wantSettings ||
		sess.needsRespawnForTools(toolView) ||
		sess.needsRespawnForEffort(turnReq)) {
		old := sess
		old.superseded.Store(true)
		h.retireLocked(old)
		sess = nil
		go h.closeForRestart(old, restartForLaunch)
	}
	if sess != nil {
		roots = sessionRoots
	}
	if len(roots) > 0 {
		h.convRoots[convID] = roots
	} else {
		delete(h.convRoots, convID)
	}
	h.sessMu.Unlock()
	if sess != nil {
		sess.setFolders(roots)
		sess.updateRemoteScopeWithExplicit(explicitMachines, accessibleMachines, remoteMounts)
		sess.scheduleToolReload(toolView) // agents that re-list in place: flagged on this turn's prompt
	}

	if sess == nil {
		// Mark running upfront and track in-flight cold-start spawn so `CancelTurn` can abort cold-start immediately!
		h.setConversationRunning(convID, true, false)

		launchCtx, launchCancel := context.WithCancel(ctx)
		token := &inflightLaunch{cancel: launchCancel}
		h.sessMu.Lock()
		if h.closedConvs[convID] {
			// Closed for deletion since this turn started: no agent is launched into it.
			h.sessMu.Unlock()
			launchCancel()
			h.setConversationRunning(convID, false, false)
			return nil, connect.NewError(connect.CodeCanceled, errConversationClosed)
		}
		if prev := h.launchCancels[convID]; prev != nil {
			prev.cancel()
		}
		h.launchCancels[convID] = token
		h.sessMu.Unlock()

		spawned, err := h.spawnManagedSession(launchCtx, turnReq, contract, prefixHash, true)

		h.sessMu.Lock()
		// Whether the launch was stopped (the user's stop, the request going away) is read before launchCancel below,
		// which cancels launchCtx in every case: read after it, every failed launch looked stopped and its error was
		// neither recorded nor reported as a failure.
		launchStopped := launchCtx.Err() != nil
		wasAbortedByCancelTurn := h.launchCancels[convID] != token && launchStopped
		if h.launchCancels[convID] == token {
			delete(h.launchCancels, convID)
		}
		h.sessMu.Unlock()
		launchCancel()

		if err != nil {
			if errors.Is(err, context.Canceled) || starting.stopped() || wasAbortedByCancelTurn || launchStopped {
				h.setConversationRunning(convID, false, false)
				return nil, connect.NewError(connect.CodeCanceled, err)
			}
			h.appendStructuredTurnError(
				convID,
				turnReq.GetRoundId(),
				"",
				turnReq.GetRuntimeId(),
				fmt.Sprintf("err-launch-%s-%d", sanitizePathToken(convID), time.Now().UnixMilli()),
				err,
				"",
			)
			h.setConversationRunning(convID, false, false)
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		if wasAbortedByCancelTurn || starting.stopped() {
			spawned.closeNow()
			h.setConversationRunning(convID, false, false)
			return nil, connect.NewError(connect.CodeCanceled, context.Canceled)
		}

		h.sessMu.Lock()
		if h.closedConvs[convID] {
			h.sessMu.Unlock()
			spawned.closeNow()
			h.setConversationRunning(convID, false, false)
			return nil, connect.NewError(connect.CodeCanceled, errConversationClosed)
		}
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
	// A sub-agent working again (first turn, resume, wake) is running; any wait being watched is over.
	h.subagentTurnStarted(convID)

	if turnReq.GetWaitUntilComplete() {
		stopReason, err := sess.runTurn(ctx, turnReq, registered)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		return connect.NewResponse(&acphostv1.StartTurnResponse{
			ConversationId: convID,
			AcpSessionId:   sess.acpSessionID,
			StopReason:     stopReason,
			PrefixSha256:   prefixHash,
		}), nil
	}

	// Synchronously mark the conversation running on warm session reuse before returning `{StopReason: "running"}`
	// so immediate `GetConversation` / `ListRounds` callers never observe a stale `running == false` race window!
	h.setConversationRunning(convID, true, false)

	h.turnWG.Add(1)
	releaseOnReturn = false // runTurn releases it once the turn is registered
	go func() {
		defer h.turnWG.Done()
		defer starting.stop()
		_, _ = sess.runTurn(withTurnRetry(withTurnOrigin(starting.ctx, ctx), retry), turnReq, registered)
	}()

	return connect.NewResponse(&acphostv1.StartTurnResponse{
		ConversationId: convID,
		AcpSessionId:   sess.acpSessionID,
		StopReason:     "running",
		PrefixSha256:   prefixHash,
	}), nil
}

func (h *Handler) CancelTurn(
	_ context.Context,
	req *connect.Request[acphostv1.CancelTurnRequest],
) (*connect.Response[acphostv1.CancelTurnResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	h.sessMu.Lock()
	sess := h.sessions[convID]
	inflight := h.launchCancels[convID]
	delete(h.launchCancels, convID)
	h.sessMu.Unlock()

	h.noteUserStop(convID)
	cancelled := h.stopStartingTurns(convID)
	if inflight != nil {
		inflight.cancel()
		cancelled = true
	}
	if sess != nil && sess.cancelActiveTurn() {
		cancelled = true
	}
	// A compaction is not a turn, but the stop button stops it too (compaction_stop.go).
	if sess != nil && sess.stopCompaction() {
		cancelled = true
	}
	// An end-of-turn task-mode reflection is also stopped by the stop button (task_mode_continue.go).
	if sess != nil && sess.stopTaskModeEval() {
		cancelled = true
	}
	if cancelled {
		h.stopForegroundCommands(convID)
		h.setConversationRunning(convID, false, false)
	}
	return connect.NewResponse(&acphostv1.CancelTurnResponse{
		Cancelled: cancelled,
	}), nil
}

func (h *Handler) SteerTurn(
	ctx context.Context,
	req *connect.Request[acphostv1.SteerTurnRequest],
) (*connect.Response[acphostv1.SteerTurnResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	promptText := strings.TrimSpace(req.Msg.GetPromptText())
	if promptText == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("prompt_text is required"))
	}

	h.sessMu.Lock()
	sess := h.sessions[convID]
	h.sessMu.Unlock()

	if sess != nil && !sess.isClosed() {
		sess.mu.Lock()
		ts := sess.activeTurn
		sess.mu.Unlock()

		if ts != nil {
			if sess.trySteerInFlight(ctx, ts, req.Msg) {
				if req.Msg.GetWaitUntilComplete() {
					select {
					case <-ts.doneCh:
					case <-ctx.Done():
						return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
					}
				}
				return connect.NewResponse(&acphostv1.SteerTurnResponse{
					ConversationId: convID,
					AcpSessionId:   sess.acpSessionID,
					DeliveryMode:   "steered_in_flight",
				}), nil
			}
			// Agent does not support live `session/steer` (e.g. Claude Code / Antigravity) or turn just ended:
			// interrupt current turn on the SAME live session, wait for clean wire cancellation flush, and immediately start the steered turn!
			sess.cancelActiveTurn()
			select {
			case <-ts.doneCh:
			case <-time.After(4 * time.Second):
			}
		}
	}

	remoteScope := h.authoritativeRemoteScope(ctx, convID)
	startRes, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		Meta:                 req.Msg.GetMeta(),
		ConversationId:       convID,
		RoundId:              req.Msg.GetRoundId(),
		RuntimeId:            req.Msg.GetRuntimeId(),
		PromptText:           promptText,
		WorkspaceRoots:       req.Msg.GetWorkspaceRoots(),
		ModelId:              req.Msg.GetModelId(),
		ModeId:               req.Msg.GetModeId(),
		Effort:               req.Msg.GetEffort(),
		TrackMode:            req.Msg.GetTrackMode(),
		WaitUntilComplete:    req.Msg.GetWaitUntilComplete(),
		LaunchConfigJson:     req.Msg.GetLaunchConfigJson(),
		AccessibleMachineIds: slices.Clone(remoteScope.explicitMachines),
		RemoteWorkspaces:     cloneMachinePathSlice(remoteScope.remoteMounts),
	}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&acphostv1.SteerTurnResponse{
		ConversationId: convID,
		AcpSessionId:   startRes.Msg.GetAcpSessionId(),
		DeliveryMode:   "restarted_turn",
	}), nil
}

func (h *Handler) CloseSession(
	_ context.Context,
	req *connect.Request[acphostv1.CloseSessionRequest],
) (*connect.Response[acphostv1.CloseSessionResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	// Closing = the conversation is being deleted: everything of it stops and has ended before this returns
	// (conversation_close.go); what did not stop fails the close, so its folders are not deleted.
	closed, err := h.closeConversation(convID, time.Now().Add(closeTimeout))
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("close conversation %s: %w", convID, err))
	}
	if err := h.nextTurn.clear(convID); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("drop the next turn's settings of %s: %w", convID, err))
	}
	if err := h.forgetImportsOf(convID); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("drop the import record of %s: %w", convID, err))
	}
	return connect.NewResponse(&acphostv1.CloseSessionResponse{Closed: closed}), nil
}
