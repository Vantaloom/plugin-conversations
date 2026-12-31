package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/node"
)

const subagentChildTitleRunes = 36

func (h *Handler) clientCapabilitiesFor(ctx context.Context, convID string) (*acp.ClientCapabilities, error) {
	caps := acp.DefaultV1ClientCapabilities()
	if h.convClient == nil || !inboxEligible(convID) {
		return caps, nil
	}
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeNotFound, connect.CodeUnimplemented:
			return caps, nil
		}
		return nil, fmt.Errorf("read conversation %s: %w", convID, err)
	}
	if strings.TrimSpace(res.Msg.GetConversation().GetParentConversationId()) == "" {
		caps.Meta[acp.ClientMetaSubagents] = true
	} else if h.ensureSubagentRec(ctx, convID) != nil {
		caps.Meta[acp.ClientMetaSubagentOf] = true
	}
	return caps, nil
}

func (s *managedACPSession) handleSubagentRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.SubagentRunParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	prompt := strings.TrimSpace(p.Prompt)
	if prompt == "" {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "prompt is required"}
	}
	s.mu.Lock()
	var parentEventID string
	var template *acphostv1.StartTurnRequest
	if ts := s.activeTurn; ts != nil {
		if tc := ts.openTools[strings.TrimSpace(p.ToolCallID)]; tc != nil {
			parentEventID = tc.eventID
		}
		template = ts.reqSnap
	}
	roots := slices.Clone(s.workspaceRoots)
	s.mu.Unlock()
	if parentEventID == "" || template == nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: fmt.Sprintf("tool call %q is not running in this conversation", p.ToolCallID)}
	}
	res, err := s.host.runSubagent(ctx, subagentSpec{
		parentID:      s.conversationID,
		parentEventID: parentEventID,
		template:      template,
		roots:         roots,
		title:         subagentTitle(p.Description, prompt),
		prompt:        prompt,
		background:    p.Background,
		model:         strings.TrimSpace(p.Model),
		effort:        strings.TrimSpace(p.Effort),
		machine:       strings.TrimSpace(p.Machine),
		folders:       slices.Clone(p.Folders),
	})
	if err != nil {
		var refused *subagentModelRefusal
		if errors.As(err, &refused) {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: refused.Error()}
		}
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	return res, nil
}

type subagentModelRefusal struct{ err error }

func (r *subagentModelRefusal) Error() string { return r.err.Error() }

type subagentSpec struct {
	parentID      string
	parentEventID string
	template      *acphostv1.StartTurnRequest
	roots         []string
	title         string
	prompt        string
	background    bool
	model         string
	effort        string
	machine       string
	folders       []string
}

func (h *Handler) remoteHostFor(targetNode string) acp_hostv1connect.AcpHostServiceClient {
	if h.remoteHostFn != nil {
		return h.remoteHostFn(targetNode)
	}
	return h.remoteHostClient
}

func (h *Handler) runSubagent(ctx context.Context, spec subagentSpec) (*acp.SubagentRunResult, error) {
	if h.convClient == nil {
		return nil, errors.New("conversations service unavailable")
	}
	if h.conversationClosed(spec.parentID) {
		return nil, errConversationClosed
	}
	selfID := h.env.EffectiveNodeID()
	pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
	parentRes, err := h.convClient.GetConversation(pCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: spec.parentID,
	}))
	pCancel()
	if err != nil {
		return nil, fmt.Errorf("read the calling conversation: %w", err)
	}
	parent := parentRes.Msg.GetConversation()
	if strings.TrimSpace(parent.GetParentConversationId()) != "" {
		return nil, errors.New("a sub-agent cannot dispatch sub-agents")
	}
	childModel, childEffort, err := h.subagentModelFor(ctx, parent, spec)
	if err != nil {
		return nil, err
	}
	targetNode, childRoots, childAccessible, err := h.authorizeSubagentMachineAndFolders(ctx, parent, spec)
	if err != nil {
		return nil, err
	}
	isRemote := !node.IsLocal(targetNode, selfID)

	meta := &commonv1.CommandMeta{TargetNodeId: "local"}
	targetCallCtx := ctx
	childNodeID := parent.GetNodeId()
	parentNodeID := ""
	childRuntime := parent.GetRuntime()
	childConnPoolKey := parent.GetConnectionPoolKey()
	childLaunchJSON := parent.GetLaunchConfigJson()
	childRemoteWorkspaces := buildSubagentRemoteWorkspaces(parent, targetNode, selfID)
	childAllowedModels := slices.Clone(parent.GetAllowedModelIds())
	if isRemote {
		meta = &commonv1.CommandMeta{TargetNodeId: targetNode}
		targetCallCtx = node.WithTargetNode(ctx, targetNode)
		childNodeID = targetNode
		parentNodeID = selfID
		childConnPoolKey = ""
		childRuntime, childLaunchJSON = h.sanitizeLaunchForRemote(ctx, targetNode, childRuntime, childLaunchJSON)
		if h.isManaged(spec.parentID) && childRuntime != parent.GetRuntime() {
			return nil, errors.New("the target machine lacks the configured managed agent")
		}
		if remapped := h.resolveRemoteSubagentModel(ctx, targetNode, childModel); remapped != "" && remapped != childModel {
			childModel = remapped
			if !slices.Contains(childAllowedModels, remapped) {
				childAllowedModels = append(childAllowedModels, remapped)
			}
		}
	}

	cCtx, cCancel := context.WithTimeout(targetCallCtx, 5*time.Second)
	created, err := h.convClient.CreateConversation(cCtx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		Meta:                     meta,
		Title:                    spec.title,
		NodeId:                   childNodeID,
		Runtime:                  childRuntime,
		RuntimeName:              parent.GetRuntimeName(),
		Preset:                   parent.GetPreset(),
		ProjectId:                parent.GetProjectId(),
		ProjectTitle:             parent.GetProjectTitle(),
		ParentConversationId:     spec.parentID,
		ParentEventId:            spec.parentEventID,
		ParentNodeId:             parentNodeID,
		WorkspaceRoots:           childRoots,
		RemoteWorkspaces:         childRemoteWorkspaces,
		AccessibleMachineIds:     childAccessible,
		TrackMode:                parent.GetTrackMode(),
		ConnectionPoolKey:        childConnPoolKey,
		AllowedModelIds:          childAllowedModels,
		AllowedModelsInitialized: parent.GetAllowedModelsInitialized(),
		SubagentModelIds:         parent.GetSubagentModelIds(),
		SubagentInheritDisabled:  parent.GetSubagentInheritDisabled(),
		ActiveModelId:            childModel,
		ActiveEffort:             childEffort,
		LaunchConfigJson:         childLaunchJSON,
	}))
	cCancel()
	if err != nil {
		return nil, fmt.Errorf("open the sub-agent conversation: %w", err)
	}
	childID := created.Msg.GetConversation().GetId()

	sCtx, sCancel := context.WithTimeout(targetCallCtx, 5*time.Second)
	sent, err := h.convClient.SendMessage(sCtx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		Meta:           meta,
		ConversationId: childID,
		Text:           spec.prompt,
		Source:         "subagent",
	}))
	sCancel()
	if err != nil {
		return nil, fmt.Errorf("hand the prompt to the sub-agent: %w", err)
	}
	roundID := sent.Msg.GetRound().GetRoundId()

	req := spec.template.CloneVT()
	req.Meta = &commonv1.CommandMeta{TargetNodeId: meta.GetTargetNodeId(), Qos: commonv1.QosTier_QOS_TIER_P0_INTERACTIVE}
	req.ConversationId = childID
	req.RuntimeId = childRuntime
	req.LaunchConfigJson = childLaunchJSON
	if isRemote {
		req.CustomCommand = nil
	}
	req.ModelId = childModel
	req.Effort = childEffort
	req.RoundId = roundID
	req.PromptText = spec.prompt
	req.Attachments = nil
	req.WorkspaceRoots = childRoots
	req.RemoteWorkspaces = childRemoteWorkspaces
	req.AccessibleMachineIds = childAccessible
	req.WaitUntilComplete = false

	rec := &subagentRec{
		childID:       childID,
		childNode:     targetNode,
		parentID:      spec.parentID,
		parentNode:    selfID,
		parentEventID: spec.parentEventID,
		name:          spec.title,
		status:        subagentRunning,
	}
	var waiter chan subagentOutcome
	if !spec.background {
		waiter = make(chan subagentOutcome, 1)
		rec.waiter = waiter
	}
	h.subagents.put(rec)
	if err := h.rememberChild(rec); err != nil {
		h.endSubagent(rec, subagentOutcome{status: subagentFailed, note: "Could not record the child task."})
		return nil, err
	}
	h.setSubagentStatusOnNode(targetNode, childID, subagentRunning)
	out := &acp.SubagentRunResult{ConversationID: childID, Name: spec.title, Machine: targetNode}

	if h.conversationClosed(spec.parentID) {
		err = errConversationClosed
	} else if isRemote {
		rHost := h.remoteHostFor(targetNode)
		if rHost == nil {
			err = fmt.Errorf("remote acp-host client unavailable for machine %q", targetNode)
		} else {
			_, err = rHost.StartTurn(node.WithTargetNode(ctx, targetNode), connect.NewRequest(req))
			if err == nil && !h.isManaged(spec.parentID) {
				h.attachRemoteSubagentWatch(targetNode, rec)
			}
		}
	} else {
		_, err = h.StartTurn(hostStartedTurn(context.Background()), connect.NewRequest(req))
	}
	if isRemote && spec.background && h.isManaged(spec.parentID) && err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeCanceled, connect.CodeDeadlineExceeded, connect.CodeUnknown, connect.CodeUnavailable:
			h.subagents.mu.Lock()
			if subagentEnded(rec.status) {
				out.Status, out.Report = rec.status, rec.lastOutcome.report
				h.subagents.mu.Unlock()
				return out, nil
			}
			rec.status = "unknown"
			h.subagents.mu.Unlock()
			out.Status, out.Note = "unknown", "Start unconfirmed. Do not resend."
			return out, h.rememberChild(rec)
		}
	}
	if connect.CodeOf(err) == connect.CodeCanceled {
		// Stopped while it was starting, by its user or with its caller: it ends like any stopped turn.
		h.subagentTurnEnded(childID, nil, true, "")
		if spec.background {
			out.Status, out.Note = subagentStopped, "It was stopped before it started."
			return out, nil
		}
	} else if err != nil {
		h.endSubagent(rec, subagentOutcome{status: subagentFailed, note: "It could not start: " + err.Error()})
		if spec.background {
			out.Status, out.Note = subagentFailed, "It could not start: "+err.Error()
			return out, nil
		}
	}
	if spec.background {
		out.Status = subagentRunning
		return out, nil
	}

	select {
	case end := <-waiter:
		out.Status, out.Report, out.Note = end.status, end.report, end.note
		return out, nil
	case <-ctx.Done():
		h.subagents.mu.Lock()
		rec.waiter = nil
		h.subagents.mu.Unlock()
		_ = h.stopSubagent(rec, "Its caller was stopped.")
		out.Status, out.Note = subagentStopped, "Its caller was stopped."
		return out, nil
	}
}

func (h *Handler) attachRemoteSubagentWatch(targetNode string, rec *subagentRec) {
	wCtx, wCancel := context.WithCancel(context.Background())
	h.subagents.mu.Lock()
	alreadySettled := subagentEnded(rec.status)
	if !alreadySettled {
		rec.remoteWatchCancel = wCancel
	}
	h.subagents.mu.Unlock()
	if alreadySettled {
		wCancel()
		return
	}
	go func() {
		defer wCancel()
		h.watchRemoteSubagent(wCtx, targetNode, rec)
	}()
}

func (h *Handler) finishedTurnReply(convID, roundID string) string {
	h.sessMu.Lock()
	sess := h.sessions[convID]
	h.sessMu.Unlock()
	if sess == nil {
		return ""
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.lastTurnReply.roundID != roundID {
		return ""
	}
	return sess.lastTurnReply.text
}

func subagentTitle(description, prompt string) string {
	if d := strings.TrimSpace(description); d != "" {
		return d
	}
	line := strings.TrimSpace(strings.SplitN(prompt, "\n", 2)[0])
	if utf8.RuneCountInString(line) > subagentChildTitleRunes {
		line = string([]rune(line)[:subagentChildTitleRunes]) + "…"
	}
	return line
}

func (h *Handler) subagentModelFor(ctx context.Context, parent *conversationsv1.ConversationItem, spec subagentSpec) (string, string, error) {
	callerModel := firstNonBlank(spec.template.GetModelId(), parent.GetActiveModelId())
	callerEffort := firstNonBlank(spec.template.GetEffort(), parent.GetActiveEffort())
	plainInherit := (spec.model == "" || strings.EqualFold(spec.model, "inherit") || strings.EqualFold(spec.model, callerModel)) &&
		spec.effort == "" && !parent.GetSubagentInheritDisabled()
	if plainInherit {
		return callerModel, callerEffort, nil
	}
	sc, err := h.subagentModelScopeFor(ctx, parent, parent.GetRuntime())
	if err != nil {
		return "", "", fmt.Errorf("sub-agent models: %w", err)
	}
	model, effort, err := resolveSubagentModel(sc, callerModel, callerEffort, spec.model, spec.effort)
	if err != nil {
		return "", "", &subagentModelRefusal{err: err}
	}
	return model, effort, nil
}
