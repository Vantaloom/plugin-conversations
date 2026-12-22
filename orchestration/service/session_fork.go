package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

type crossMachineRoundReplayer interface {
	SendMessage(context.Context, *connect.Request[conversationsv1.SendMessageRequest]) (*connect.Response[conversationsv1.SendMessageResponse], error)
	AppendConversationEvent(context.Context, *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error)
	StopConversationRun(context.Context, *connect.Request[conversationsv1.StopConversationRunRequest]) (*connect.Response[conversationsv1.StopConversationRunResponse], error)
}

const sessionForkDescription = "Fork a Vantaloom session: a new session with a copy of its finished rounds and the " +
	"same agent, folders and settings (on the same machine, or on an authorized `target_machine` via cross-machine fork handoff). " +
	"Nothing runs in the fork until someone sends it a message (vantaloom_session_send) or its user opens it. Omit `session_id` " +
	"to fork yourself. If the session is working (always so when you fork yourself), the round in progress is not copied — only " +
	"the finished ones. `title`: the fork's title (default: \"Fork · \" + the original title). Use it when your user asks to fork, " +
	"branch or copy a session; your user approves it first."

type forkSelection struct {
	upToRoundID string
	totalDone   uint32
	startRound  uint32 // 1-based inclusive
	endRound    uint32 // 1-based inclusive
	selectedCnt uint32
	lastRoundID string
	localNote   string
	rounds      []*conversationsv1.RoundSummary
}

func (h *Handler) runSessionFork(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		SessionID       string `json:"session_id"`
		Machine         string `json:"machine"`
		TargetMachine   string `json:"target_machine"`
		Title           string `json:"title"`
		KeepLastNRounds *int32 `json:"keep_last_n_rounds"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if p.KeepLastNRounds != nil && *p.KeepLastNRounds <= 0 {
		return "", errors.New("keep_last_n_rounds must be a positive integer")
	}
	title, err := oneLineTitle(p.Title, false)
	if err != nil {
		return "", err
	}

	selfID := h.selfNodeID()
	srcNode, id, me, src, err := h.resolveSessionTarget(ctx, caller, p.SessionID, p.Machine, false)
	if err != nil {
		return "", err
	}
	dstNode := srcNode
	if strings.TrimSpace(p.TargetMachine) != "" {
		dstNode, _, err = h.authorizeMachineTarget(ctx, caller, p.TargetMachine)
		if err != nil {
			return "", err
		}
	}
	if !node.IsLocal(dstNode, selfID) && !h.callerCanHostSessionOnRemote(me, dstNode) {
		return "", fmt.Errorf("access denied: machine %q is only mounted read-only for this session; forking a session onto it is denied", dstNode)
	}

	switch {
	case src.GetReadOnly():
		return "", fmt.Errorf("%s %q is a read-only transcript (an external agent's own sub-agent): it cannot be forked", id, titleOf(src))
	case src.GetForkStatus() != "":
		return "", fmt.Errorf("%s %q is itself a fork that is not ready (%s): fork it once it is", id, titleOf(src), src.GetForkStatus())
	}

	isCrossMachine := !sameMachineNode(srcNode, dstNode, selfID)
	sel, err := h.selectForkRoundsOnNode(ctx, srcNode, src, p.KeepLastNRounds, isCrossMachine)
	if err != nil {
		return "", err
	}

	var fork *conversationsv1.ConversationItem
	summaryNote := sel.localNote
	if !isCrossMachine {
		keep := true
		res, fErr := h.store.ForkConversation(ctxForNode(ctx, srcNode, selfID), connect.NewRequest(&conversationsv1.ForkConversationRequest{
			Meta:                 metaForNode(srcNode, selfID),
			SourceConversationId: id,
			UpToRoundId:          sel.upToRoundID,
			NewTitle:             title,
			RetainContext:        &keep,
			RetainAllowedModels:  &keep,
			KeepLastNRounds:      p.KeepLastNRounds,
			TargetNodeId:         dstNode,
		}))
		if fErr != nil {
			return "", fmt.Errorf("fork %s: %w", id, fErr)
		}
		fork = res.Msg.GetConversation()
	} else {
		var crossNote string
		fork, crossNote, err = h.crossMachineFork(ctx, me, srcNode, dstNode, src, title, sel)
		if err != nil {
			return "", err
		}
		summaryNote = crossNote
	}

	if fork == nil {
		return "", fmt.Errorf("fork %s: the store returned no session", id)
	}
	var b strings.Builder
	if !node.IsLocal(dstNode, selfID) {
		fmt.Fprintf(&b, "forked: %s %q (%s on machine %s)\n", fork.GetId(), titleOf(fork), agentName(fork), dstNode)
	} else {
		fmt.Fprintf(&b, "forked: %s %q (%s)\n", fork.GetId(), titleOf(fork), agentName(fork))
	}
	fmt.Fprintf(&b, "link: %s\n", sessionLinkOnNode(dstNode, fork.GetId(), selfID))
	fmt.Fprintf(&b, "from: %s %q — %s.\n", id, titleOf(src), summaryNote)
	b.WriteString("It is idle: nothing runs there until someone sends it a message (vantaloom_session_send) or its user opens it.")
	return b.String(), nil
}

func (h *Handler) crossMachineFork(
	ctx context.Context,
	callerConv *conversationsv1.ConversationItem,
	srcNode, dstNode string,
	src *conversationsv1.ConversationItem,
	newTitle string,
	sel forkSelection,
) (*conversationsv1.ConversationItem, string, error) {
	selfID := h.selfNodeID()
	forkTitle := newTitle
	if forkTitle == "" {
		forkTitle = "Fork · " + titleOf(src)
	}

	dstLocalRoots, dstRemoteMounts, dstAccessible := h.computeCrossMachineForkScope(callerConv, src, srcNode, dstNode)
	if err := checkTargetRootsDoNotEncloseReadOnlySubmounts(src, srcNode, dstNode, selfID, dstLocalRoots); err != nil {
		return nil, "", err
	}
	if callerConv != nil && callerConv.GetId() != src.GetId() {
		if err := checkTargetRootsDoNotEncloseReadOnlySubmounts(callerConv, selfID, dstNode, selfID, dstLocalRoots); err != nil {
			return nil, "", err
		}
	}

	effRuntime, effRuntimeName, effPoolKey, effLaunchJSON := h.sanitizeLaunchForTargetNode(
		ctx,
		srcNode,
		dstNode,
		src.GetRuntime(),
		src.GetRuntimeName(),
		src.GetConnectionPoolKey(),
		src.GetLaunchConfigJson(),
	)

	dstCtx := ctxForNode(ctx, dstNode, selfID)
	dstMeta := metaForNode(dstNode, selfID)
	res, err := h.store.CreateConversation(dstCtx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		Meta:                     dstMeta,
		Title:                    forkTitle,
		NodeId:                   dstNode,
		Runtime:                  effRuntime,
		RuntimeName:              effRuntimeName,
		Preset:                   src.GetPreset(),
		TrackMode:                src.GetTrackMode(),
		ConnectionPoolKey:        effPoolKey,
		LaunchConfigJson:         effLaunchJSON,
		AllowedModelIds:          src.GetAllowedModelIds(),
		AllowedModelsInitialized: src.GetAllowedModelsInitialized(),
		SubagentModelIds:         src.GetSubagentModelIds(),
		SubagentInheritDisabled:  src.GetSubagentInheritDisabled(),
		SubagentModelSlots:       src.GetSubagentModelSlots(),
		ActiveModelId:            src.GetActiveModelId(),
		ActiveEffort:             src.GetActiveEffort(),
		WorkspaceRoots:           dstLocalRoots,
		RemoteWorkspaces:         dstRemoteMounts,
		AccessibleMachineIds:     dstAccessible,
	}))
	if err != nil {
		return nil, "", fmt.Errorf("cross-machine fork %s to %s: %w", src.GetId(), dstNode, err)
	}
	fork := res.Msg.GetConversation()
	if fork == nil {
		return nil, "", fmt.Errorf("cross-machine fork %s to %s: store returned nil conversation", src.GetId(), dstNode)
	}

	replayed := h.tryReplayForkRounds(ctx, srcNode, dstNode, src.GetId(), fork.GetId(), sel.rounds)

	if sel.selectedCnt > 0 {
		handoffNote := buildCrossMachineForkHandoff(srcNode, dstNode, src.GetId(), sel)
		qCtx, qCancel := context.WithTimeout(dstCtx, 10*time.Second)
		_, qErr := h.store.AppendQueuedPrompt(qCtx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
			Meta:           dstMeta,
			ConversationId: fork.GetId(),
			Item: &conversationsv1.QueuedPromptItem{
				Kind:        "notice",
				Content:     handoffNote,
				Source:      sourceSessionNotice,
				SourceLabel: titleOf(src),
			},
		}))
		qCancel()
		if qErr != nil {
			return nil, "", fmt.Errorf("cross-machine fork %s to %s: queue context handoff failed: %w", src.GetId(), dstNode, qErr)
		}
	}

	rangeDesc := fmt.Sprintf("rounds #%d–#%d (%d round(s))", sel.startRound, sel.endRound, sel.selectedCnt)
	if replayed > 0 {
		return fork, fmt.Sprintf("copied %d round(s) (%s) to %s with cross-machine context handoff queued", replayed, rangeDesc, dstNode), nil
	}
	return fork, fmt.Sprintf("created cross-machine fork handoff session on %s (context handoff queued for %s)", dstNode, rangeDesc), nil
}

func (h *Handler) tryReplayForkRounds(
	ctx context.Context,
	srcNode, dstNode, srcConvID, dstConvID string,
	rounds []*conversationsv1.RoundSummary,
) int {
	replayer, ok := h.store.(crossMachineRoundReplayer)
	if !ok || len(rounds) == 0 {
		return 0
	}
	selfID := h.selfNodeID()
	dstCtx := ctxForNode(ctx, dstNode, selfID)
	dstMeta := metaForNode(dstNode, selfID)
	srcCtx := ctxForNode(ctx, srcNode, selfID)
	srcTarget := targetForNode(srcNode, selfID)

	copied := 0
	for _, r := range rounds {
		userText := strings.TrimSpace(firstNonEmpty(r.GetLeadEvent().GetDetail(), r.GetLeadEvent().GetTitle()))
		if userText == "" {
			userText = fmt.Sprintf("(forked round #%d)", r.GetRoundIndex()+1)
		}
		sCtx, sCancel := context.WithTimeout(dstCtx, 10*time.Second)
		sent, err := replayer.SendMessage(sCtx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			Meta:           dstMeta,
			ConversationId: dstConvID,
			Text:           userText,
			Source:         "fork",
		}))
		sCancel()
		if err != nil {
			break
		}
		newRoundID := sent.Msg.GetRound().GetRoundId()

		var events []*conversationsv1.ConversationEventItem
		eCtx, eCancel := context.WithTimeout(srcCtx, 10*time.Second)
		evRes, evErr := h.store.GetRoundEvents(eCtx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
			Target:         srcTarget,
			ConversationId: srcConvID,
			RoundId:        r.GetRoundId(),
		}))
		eCancel()
		if evErr == nil {
			events = evRes.Msg.GetEvents()
		}
		appendedReply := false
		for i, ev := range events {
			if ev == nil || ev.GetKind() == "user" {
				continue
			}
			cloned := ev.CloneVT()
			cloned.Id = fmt.Sprintf("fork-%s-%d", newRoundID, i)
			cloned.RoundId = newRoundID
			cloned.DetailBlob = nil
			cloned.RawInputBlob = nil
			cloned.RawOutputBlob = nil
			aCtx, aCancel := context.WithTimeout(dstCtx, 10*time.Second)
			_, aErr := replayer.AppendConversationEvent(aCtx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
				Meta:           dstMeta,
				ConversationId: dstConvID,
				Event:          cloned,
			}))
			aCancel()
			if aErr == nil && ev.GetKind() == "assistant" {
				appendedReply = true
			}
		}
		if !appendedReply && r.GetFinalReply() != nil {
			cloned := r.GetFinalReply().CloneVT()
			cloned.Id = fmt.Sprintf("fork-%s-final", newRoundID)
			cloned.RoundId = newRoundID
			cloned.DetailBlob = nil
			cloned.RawInputBlob = nil
			cloned.RawOutputBlob = nil
			if strings.TrimSpace(cloned.GetKind()) == "" {
				cloned.Kind = "assistant"
			}
			aCtx, aCancel := context.WithTimeout(dstCtx, 10*time.Second)
			_, _ = replayer.AppendConversationEvent(aCtx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
				Meta:           dstMeta,
				ConversationId: dstConvID,
				Event:          cloned,
			}))
			aCancel()
		}
		copied++
	}
	if copied > 0 {
		stopCtx, stopCancel := context.WithTimeout(dstCtx, 5*time.Second)
		_, _ = replayer.StopConversationRun(stopCtx, connect.NewRequest(&conversationsv1.StopConversationRunRequest{
			Meta:           dstMeta,
			ConversationId: dstConvID,
		}))
		stopCancel()
	}
	return copied
}

func buildCrossMachineForkHandoff(srcNode, dstNode, srcID string, sel forkSelection) string {
	var b strings.Builder
	b.WriteString("<vantaloom_fork_handoff>\n")
	fmt.Fprintf(&b, "Cross-machine fork from %s (session_id=%q on machine=%q, rounds #%d–#%d, count=%d, last_round_id=%q).\n",
		sessionLinkOnNode(srcNode, srcID, dstNode), srcID, srcNode, sel.startRound, sel.endRound, sel.selectedCnt, sel.lastRoundID)
	for _, r := range sel.rounds {
		u := truncateForkLine(firstNonEmpty(r.GetLeadEvent().GetTitle(), r.GetLeadEvent().GetDetail()), 240)
		a := truncateForkLine(firstNonEmpty(r.GetFinalReply().GetTitle(), r.GetFinalReply().GetDetail()), 320)
		if u != "" || a != "" {
			fmt.Fprintf(&b, "- Round #%d (%s): user=%q -> assistant=%q\n", r.GetRoundIndex()+1, r.GetRoundId(), u, a)
		}
	}
	fmt.Fprintf(&b, "Inspect prior history on demand via vantaloom_session_events: `{\"machine\":%q,\"session_id\":%q,\"action\":\"overview\",\"tail_rounds\":%d}`.\n",
		srcNode, srcID, max(uint32(5), sel.selectedCnt))
	b.WriteString("</vantaloom_fork_handoff>")
	return b.String()
}

func truncateForkLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

func (h *Handler) selectForkRoundsOnNode(
	ctx context.Context,
	srcNode string,
	c *conversationsv1.ConversationItem,
	keepLastN *int32,
	fetchSelected bool,
) (forkSelection, error) {
	limit := uint32(2)
	if fetchSelected {
		limit = 60
		if keepLastN != nil && *keepLastN > 0 {
			limit = uint32(*keepLastN) + 2
		}
	}
	res, err := h.listRounds(ctx, srcNode, c.GetId(), &commonv1.PageRequest{Limit: limit})
	if err != nil {
		return forkSelection{}, fmt.Errorf("read rounds of %s: %w", c.GetId(), err)
	}
	rounds := res.GetRounds()
	if len(rounds) == 0 {
		return forkSelection{}, fmt.Errorf("%s %q has no rounds yet: there is nothing to fork", c.GetId(), titleOf(c))
	}
	last := rounds[len(rounds)-1]
	finished := rounds
	upTo := ""
	inProgressSkipped := false
	if c.GetRunning() || last.GetLive() {
		if len(rounds) < 2 {
			return forkSelection{}, fmt.Errorf("%s %q is working on its first round and has no finished round yet: there is nothing to fork", c.GetId(), titleOf(c))
		}
		finished = rounds[:len(rounds)-1]
		upTo = finished[len(finished)-1].GetRoundId()
		inProgressSkipped = true
	}

	doneLast := finished[len(finished)-1]
	totalDone := doneLast.GetRoundIndex() + 1
	startRound := uint32(1)
	endRound := totalDone
	selected := finished
	if keepLastN != nil && uint32(*keepLastN) < totalDone {
		k := uint32(*keepLastN)
		startRound = totalDone - k + 1
		if uint32(len(selected)) > k {
			selected = selected[len(selected)-int(k):]
		}
	}
	selectedCnt := endRound - startRound + 1

	var localNote string
	switch {
	case keepLastN != nil && startRound > 1 && inProgressSkipped:
		localNote = fmt.Sprintf("rounds #%d–#%d copied (%d rounds); the round in progress (#%d) was not", startRound, endRound, selectedCnt, last.GetRoundIndex()+1)
	case keepLastN != nil && startRound > 1:
		localNote = fmt.Sprintf("last %d rounds (#%d–#%d) copied", selectedCnt, startRound, endRound)
	case inProgressSkipped:
		localNote = fmt.Sprintf("rounds #1–#%d copied; the round in progress (#%d) was not", totalDone, last.GetRoundIndex()+1)
	default:
		localNote = fmt.Sprintf("all %d rounds copied", totalDone)
	}

	return forkSelection{
		upToRoundID: upTo,
		totalDone:   totalDone,
		startRound:  startRound,
		endRound:    endRound,
		selectedCnt: selectedCnt,
		lastRoundID: doneLast.GetRoundId(),
		localNote:   localNote,
		rounds:      selected,
	}, nil
}

const maxTitleLength = 200

func oneLineTitle(raw string, required bool) (string, error) {
	title := strings.Join(strings.Fields(raw), " ")
	if title == "" && required {
		return "", errors.New("title is required (one line)")
	}
	if n := len([]rune(title)); n > maxTitleLength {
		return "", fmt.Errorf("title too long: %d characters, the limit is %d", n, maxTitleLength)
	}
	return title, nil
}
