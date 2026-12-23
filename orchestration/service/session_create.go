package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/conversations/workfolder"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

const sessionCreateDescription = "Create a new Vantaloom session — ONLY when your user explicitly asks you to start a new session; " +
	"never on your own initiative (to hand work off, use your sub-agent tools, or vantaloom_session_send to an existing session). " +
	"The new session is a top-level session with your agent and launch settings (connection mode, model, allowed models) — or " +
	"those of `same_agent_as`, or optional `agent` / `model` overrides — on this machine or an authorized `machine` from your " +
	"`accessible_machines`. You may grant it a subset of your `accessible_machines`. `folders`: absolute paths of folders on the " +
	"target machine (or `machine://<nodeId>/<path>` URIs); omit to inherit your folders on that machine; ones you cannot use " +
	"yourself are decided on like in vantaloom_add_folder. `title`: its title. " +
	"`message`: its first message, delivered as a message from you like vantaloom_session_send; with `notify_on_response: true` " +
	"you are notified once when it settles. Omit `message` to leave the session idle for your user. Your user approves the creation first."

type createArgs struct {
	Title              string   `json:"title"`
	Machine            string   `json:"machine"`
	Agent              string   `json:"agent"`
	Model              string   `json:"model"`
	AccessibleMachines []string `json:"accessible_machines"`
	Message            string   `json:"message"`
	Folders            []string `json:"folders"`
	SameAgentAs        string   `json:"same_agent_as"`
	Notify             bool     `json:"notify_on_response"`
}

func (h *Handler) runSessionCreate(ctx context.Context, call *harnessv1.InvokeCapabilityToolRequest, raw []byte) (string, error) {
	caller := strings.TrimSpace(call.GetConversationId())
	var p createArgs
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	title, err := oneLineTitle(p.Title, false)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(p.Message)
	if n := utf8.RuneCountInString(text); n > maxMessageLength {
		return "", fmt.Errorf("message too large: %d characters, the limit is %d. Put bulk content in a file and send its path", n, maxMessageLength)
	}
	if p.Notify && text == "" {
		return "", errors.New("notify_on_response needs a message: without one the new session stays idle and there is nothing to hear back about")
	}

	selfID := h.selfNodeID()
	targetNode, me, err := h.authorizeMachineTarget(ctx, caller, p.Machine)
	if err != nil {
		return "", err
	}
	if !node.IsLocal(targetNode, selfID) && !h.callerCanHostSessionOnRemote(me, targetNode) {
		return "", fmt.Errorf("access denied: machine %q is only mounted read-only for this session; creating a session on it is denied", p.Machine)
	}
	callerAllowedRemotes := h.callerAuthorizedRemoteMachines(me)

	var childAccessible []string
	for _, rawM := range p.AccessibleMachines {
		resM, mErr := h.resolveMachineID(ctx, rawM)
		if mErr != nil {
			return "", mErr
		}
		if !node.IsLocal(resM, selfID) && !slices.Contains(callerAllowedRemotes, resM) {
			return "", fmt.Errorf("access denied: cannot grant machine %q because it is not in your accessible_machine_ids", rawM)
		}
		if !node.IsLocal(resM, selfID) && !h.callerCanHostSessionOnRemote(me, resM) {
			return "", fmt.Errorf("access denied: cannot grant machine %q because it is only mounted read-only for this session", rawM)
		}
		if !node.IsLocal(resM, selfID) && !h.callerHasExplicitMachineGrant(me, resM) {
			return "", fmt.Errorf("access denied: cannot grant whole-machine access to %q because your session only has folder-scoped workspace mount(s) on it", rawM)
		}
		if !node.IsLocal(resM, targetNode) && !slices.Contains(childAccessible, resM) {
			childAccessible = append(childAccessible, resM)
		}
	}

	tmpl := me
	if other := strings.TrimSpace(p.SameAgentAs); other != "" && other != caller {
		_, _, _, tConv, lErr := h.resolveSessionTarget(ctx, caller, other, "", true)
		if lErr != nil {
			return "", lErr
		}
		if tConv.GetReadOnly() {
			return "", fmt.Errorf("%s %q is a read-only transcript (an external agent's own sub-agent): it has no agent a new session could use", other, titleOf(tConv))
		}
		tmpl = tConv
	}
	runtimeID := strings.TrimSpace(p.Agent)
	runtimeName := tmpl.GetRuntimeName()
	if runtimeID != "" {
		if runtimeID != tmpl.GetRuntime() {
			runtimeName = runtimeID
		}
	} else {
		runtimeID = strings.TrimSpace(tmpl.GetRuntime())
	}
	if runtimeID == "" {
		return "", fmt.Errorf("%s %q has no agent a new session could use", tmpl.GetId(), titleOf(tmpl))
	}
	activeModel := strings.TrimSpace(p.Model)
	if activeModel == "" {
		activeModel = tmpl.GetActiveModelId()
	}

	folders, remoteMounts, outside, inherited, err := h.createSessionWorkspaces(ctx, call, p.Folders, me, targetNode, callerAllowedRemotes)
	if err != nil {
		return "", err
	}
	if err := checkTargetRootsDoNotEncloseReadOnlySubmounts(me, selfID, targetNode, selfID, folders); err != nil {
		return "", err
	}
	remoteMounts = preserveReadOnlyRemoteSubmounts(me, selfID, targetNode, selfID, childAccessible, remoteMounts)
	var notes []string
	for _, r := range outside {
		note, err := h.requestFolders(ctx, call, newSessionFoldersTitle(title), *r)
		if err != nil {
			return "", fmt.Errorf("the session was not created; it was to use %s, outside your own folders: %w", strings.Join(r.Folders, "; "), err)
		}
		if note != "" {
			notes = append(notes, note)
		}
	}

	tmplNode := tmpl.GetNodeId()
	if strings.TrimSpace(tmplNode) == "" {
		tmplNode = selfID
	}
	effRuntime, effRuntimeName, effPoolKey, effLaunchJSON := h.sanitizeLaunchForTargetNode(
		ctx,
		tmplNode,
		targetNode,
		runtimeID,
		runtimeName,
		tmpl.GetConnectionPoolKey(),
		tmpl.GetLaunchConfigJson(),
	)
	if strings.TrimSpace(p.Agent) != "" && strings.TrimSpace(p.Agent) != tmpl.GetRuntime() {
		// Explicit `agent` override differs from template: drop template's frozen launch snapshot & pool key.
		effPoolKey = ""
		effLaunchJSON = ""
	}

	req := &conversationsv1.CreateConversationRequest{
		Meta:                     metaForNode(targetNode, selfID),
		Title:                    title,
		NodeId:                   targetNode,
		Runtime:                  effRuntime,
		RuntimeName:              effRuntimeName,
		Preset:                   tmpl.GetPreset(),
		TrackMode:                tmpl.GetTrackMode(),
		ConnectionPoolKey:        effPoolKey,
		LaunchConfigJson:         effLaunchJSON,
		AllowedModelIds:          tmpl.GetAllowedModelIds(),
		AllowedModelsInitialized: tmpl.GetAllowedModelsInitialized(),
		SubagentModelIds:         tmpl.GetSubagentModelIds(),
		SubagentInheritDisabled:  tmpl.GetSubagentInheritDisabled(),
		SubagentModelSlots:       tmpl.GetSubagentModelSlots(),
		ActiveModelId:            activeModel,
		ActiveEffort:             tmpl.GetActiveEffort(),
		WorkspaceRoots:           folders,
		RemoteWorkspaces:         remoteMounts,
		AccessibleMachineIds:     childAccessible,
	}
	if node.IsLocal(targetNode, selfID) {
		req.FolderId = me.GetFolderId()
		if inherited {
			req.ProjectId, req.ProjectTitle = me.GetProjectId(), me.GetProjectTitle()
		}
	}

	res, err := h.store.CreateConversation(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(req))
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	created := res.Msg.GetConversation()
	if created == nil {
		return "", errors.New("create session: the store returned no session")
	}

	var b strings.Builder
	if !node.IsLocal(targetNode, selfID) {
		fmt.Fprintf(&b, "created: %s %q (%s on machine %s)\n", created.GetId(), titleOf(created), agentName(created), targetNode)
	} else {
		fmt.Fprintf(&b, "created: %s %q (%s)\n", created.GetId(), titleOf(created), agentName(created))
	}
	fmt.Fprintf(&b, "link: %s\n", sessionLinkOnNode(targetNode, created.GetId(), selfID))
	if len(folders) > 0 {
		fmt.Fprintf(&b, "folders: %s\n", strings.Join(folders, "; "))
	} else {
		b.WriteString("folders: none (it works in its scratchpad)\n")
	}
	if text == "" {
		b.WriteString("It is idle: nothing runs there until its user — or you, with vantaloom_session_send — sends it a message.")
	} else {
		b.WriteString(h.startCreated(ctx, me, targetNode, created, text, p.Notify))
	}
	return harness.AppendApprovalNote(b.String(), strings.Join(notes, "\n")), nil
}

func newSessionFoldersTitle(title string) string {
	if title == "" {
		return "新会话使用文件夹"
	}
	return "新会话「" + title + "」使用文件夹"
}

// createSessionWorkspaces: outside are the given folders the calling session may not use itself, by machine.
func (h *Handler) createSessionWorkspaces(
	ctx context.Context,
	call *harnessv1.InvokeCapabilityToolRequest,
	given []string,
	me *conversationsv1.ConversationItem,
	targetNode string,
	callerAllowedRemotes []string,
) (folders []string, remoteMounts []*commonv1.MachinePath, outside []*folderRequest, inherited bool, err error) {
	selfID := h.selfNodeID()
	isTargetLocal := node.IsLocal(targetNode, selfID)

	if len(given) == 0 {
		if isTargetLocal {
			var clonedMounts []*commonv1.MachinePath
			for _, rm := range me.GetRemoteWorkspaces() {
				if rm == nil {
					continue
				}
				clonedMounts = append(clonedMounts, &commonv1.MachinePath{
					NodeId:   rm.GetNodeId(),
					Path:     rm.GetPath(),
					Label:    rm.GetLabel(),
					ReadOnly: rm.GetReadOnly(),
				})
			}
			return append([]string(nil), me.GetWorkspaceRoots()...), clonedMounts, nil, true, nil
		}
		_, mounts, _ := node.PartitionWorkspaces(me.GetWorkspaceRoots(), me.GetRemoteWorkspaces(), selfID)
		for _, m := range mounts {
			if m.GetNodeId() == targetNode && !m.GetReadOnly() && strings.TrimSpace(m.GetPath()) != "" {
				folders = append(folders, strings.TrimSpace(m.GetPath()))
			}
		}
		return folders, nil, nil, false, nil
	}

	fail := func(err error) ([]string, []*commonv1.MachinePath, []*folderRequest, bool, error) {
		return nil, nil, nil, false, err
	}
	ask := func(machine, dir string) {
		i := slices.IndexFunc(outside, func(r *folderRequest) bool { return r.Machine == machine })
		if i < 0 {
			i, outside = len(outside), append(outside, &folderRequest{Tool: "vantaloom_session_create", Machine: machine})
		}
		outside[i].Folders = append(outside[i].Folders, dir)
	}
	mine := h.callerFolders(call, me)
	for _, raw := range given {
		dir := strings.TrimSpace(raw)
		if dir == "" {
			continue
		}
		onNode := targetNode
		if strings.HasPrefix(strings.ToLower(dir), "machine://") {
			uriNode, uriPath, _ := node.ParseWorkspaceURI(dir, selfID)
			resNode, rErr := h.resolveMachineID(ctx, uriNode)
			if rErr != nil {
				return fail(rErr)
			}
			if !node.IsLocal(resNode, selfID) && !slices.Contains(callerAllowedRemotes, resNode) {
				return fail(fmt.Errorf("access denied: folder %q targets machine %q outside accessible_machine_ids", dir, resNode))
			}
			onNode, dir = resNode, uriPath
		}
		readOnly := false
		if node.IsLocal(onNode, selfID) {
			if dir, err = workfolder.Resolve(dir); err != nil {
				return fail(err)
			}
			if !workfolder.Within(mine, dir) {
				ask("", dir)
			}
		} else {
			var beyond bool
			if dir, readOnly, beyond, err = h.remoteFolder(me, onNode, dir); err != nil {
				return fail(err)
			}
			if beyond {
				ask(onNode, dir)
			}
		}
		switch {
		case !sameMachineNode(onNode, targetNode, selfID):
			remoteMounts = append(remoteMounts, &commonv1.MachinePath{NodeId: onNode, Path: dir, ReadOnly: readOnly})
		case readOnly:
			return fail(fmt.Errorf("access denied: folder %q is mounted read-only on machine %q", dir, onNode))
		case !slices.Contains(folders, dir):
			folders = append(folders, dir)
		}
	}
	if len(folders) == 0 && len(remoteMounts) == 0 {
		return fail(errors.New("folders has no folder in it; omit it to use your own folders"))
	}
	return folders, remoteMounts, outside, false, nil
}

func (h *Handler) startCreated(ctx context.Context, me *conversationsv1.ConversationItem, targetNode string, created *conversationsv1.ConversationItem, text string, notify bool) string {
	selfID := h.selfNodeID()
	target := created.GetId()
	limitTarget := targetKey(targetNode, target, selfID)
	if err := h.limits.admit(me.GetId(), limitTarget); err != nil {
		return "Its first message was not sent: " + err.Error()
	}
	subscribe := notify && (h.settle.hasOnNode(me.GetId(), targetNode, target) || h.settle.count(me.GetId()) < maxSubscriptionsPerSession)
	if subscribe {
		h.settle.armOnNode(me.GetId(), targetNode, created)
	}
	fromMachine := ""
	if !node.IsLocal(targetNode, selfID) {
		fromMachine = selfID
	}
	res, err := h.waker.WakeConversation(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&acphostv1.WakeConversationRequest{
		Meta:           metaForNode(targetNode, selfID),
		ConversationId: target,
		Source:         sourceAgentMail,
		SourceLabel:    titleOf(me),
		Text:           mailEnvelopeFromMachine(me, fromMachine, text),
	}))
	if err != nil {
		if subscribe {
			h.settle.cancelOnNode(me.GetId(), targetNode, target)
		}
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return fmt.Sprintf("Its first message waits in its inbox (no turn could start: %v); it goes in with its user's first message. Do not resend.", err)
		}
		h.limits.release(me.GetId(), limitTarget)
		return fmt.Sprintf("Its first message could not be delivered: %v. The session exists and is idle.", err)
	}
	delivery := res.Msg.GetDelivery()
	if subscribe && delivery == "woke" {
		h.settle.markWokeOnNode(me.GetId(), targetNode, target)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "delivery: %s\n", delivery)
	b.WriteString("Your message is its first message: it works on it now and answers you with vantaloom_session_send.")
	switch {
	case notify && !subscribe:
		fmt.Fprintf(&b, "\nNot subscribed: you already wait to hear back from %d sessions; let some of them settle first.", maxSubscriptionsPerSession)
	case subscribe:
		b.WriteString("\nSubscribed: you will be notified once when it next settles. Do not poll or wait for it — end your turn if you have nothing else to do.")
	}
	return b.String()
}
