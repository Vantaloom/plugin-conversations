package service

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/sdk/go/node"
)

const machinesContextKey = "machines"

func (h *Handler) remoteScopeForConversation(convID string) convRemoteScope {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return convRemoteScope{}
	}
	h.sessMu.Lock()
	scope, ok := h.convRemote[convID]
	h.sessMu.Unlock()
	if ok && scope.loaded {
		return scope
	}
	if h.convClient == nil {
		return scope
	}
	selfID := h.env.EffectiveNodeID()
	gCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := h.convClient.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if err != nil || res.Msg.GetConversation() == nil {
		return scope
	}
	c := res.Msg.GetConversation()
	_, mounts, mountNodes := node.PartitionWorkspaces(c.GetWorkspaceRoots(), c.GetRemoteWorkspaces(), selfID)
	explicit := normalizeExplicitMachineIDs(c.GetAccessibleMachineIds(), selfID)
	machines := mergeRemoteMachineIDs(explicit, mountNodes, selfID)
	h.setConvRemoteScopeWithExplicit(convID, explicit, machines, mounts)
	return convRemoteScope{loaded: true, explicitMachines: explicit, accessibleMachines: machines, remoteMounts: mounts}
}

func shellHintForOS(osName string) string {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "windows", "win32":
		return "pwsh / cmd (Windows paths)"
	case "darwin", "macos", "mac":
		return "zsh / bash (POSIX paths)"
	case "linux", "android", "freebsd":
		return "bash / sh (POSIX paths)"
	default:
		return "target OS default shell"
	}
}

func crossMachineToolHintForScope(scope mountScope) string {
	var tools []string
	if scope.offersCanonicalWorkTool("vantaloom_read_file") {
		tools = append(tools, "`vantaloom_read_file`")
	} else {
		tools = append(tools, "`vantaloom_remote_read`")
	}
	if scope.offersCanonicalWorkTool("vantaloom_write_file") {
		tools = append(tools, "`vantaloom_write_file`")
	} else {
		tools = append(tools, "`vantaloom_remote_write`")
	}
	if scope.offersCanonicalWorkTool("vantaloom_edit_file") {
		tools = append(tools, "`vantaloom_edit_file`")
	} else {
		tools = append(tools, "`vantaloom_remote_edit`")
	}
	if scope.offersCanonicalWorkTool("vantaloom_glob") && scope.offersCanonicalWorkTool("vantaloom_grep") {
		tools = append(tools, "`vantaloom_glob`", "`vantaloom_grep`")
	} else {
		tools = append(tools, "`vantaloom_remote_search`")
	}
	tools = append(tools, "`vantaloom_transfer_file`")
	if scope.offersCanonicalWorkTool("vantaloom_exec") {
		tools = append(tools, "`vantaloom_exec`", "`vantaloom_process_output`", "`vantaloom_process_input`", "`vantaloom_process_kill`")
	} else {
		tools = append(tools, "`vantaloom_remote_exec`", "`vantaloom_remote_process_output`", "`vantaloom_remote_process_input`", "`vantaloom_remote_process_kill`")
	}
	tools = append(tools, "`vantaloom_session_*`", "`vantaloom_terminal_*`", "`vantaloom_browser_*`", "`vantaloom_deliver_artifact`")
	if scope.official || scope.noHostSubagents {
		tools = append(tools, "`vantaloom_remote_subagent`")
	} else {
		tools = append(tools, "`spawn_subagent`")
	}
	return strings.Join(tools, ", ")
}

func (h *Handler) renderAuthorizedMachinesRoster(
	ctx context.Context,
	rawMachines []string,
	mounts []*commonv1.MachinePath,
	scope mountScope,
	wrapXML bool,
) string {
	selfID := h.env.EffectiveNodeID()
	var remoteIDs []string
	addRemote := func(id string) {
		clean := node.NormalizeID(id)
		if clean == "" || node.IsLocal(clean, selfID) {
			return
		}
		if !slices.Contains(remoteIDs, clean) {
			remoteIDs = append(remoteIDs, clean)
		}
	}
	for _, id := range rawMachines {
		addRemote(id)
	}
	for _, m := range mounts {
		addRemote(m.GetNodeId())
	}
	if len(remoteIDs) == 0 {
		return ""
	}
	slices.Sort(remoteIDs)

	fleetByID := map[string]*loomnetv1.LoomMachineNode{}
	if h.loomNetClient != nil {
		lCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		res, err := h.loomNetClient.GetFleetSnapshot(lCtx, connect.NewRequest(&loomnetv1.GetFleetSnapshotRequest{}))
		cancel()
		if err == nil {
			fleetByID = node.IndexFleetByID(res.Msg.GetSnapshot().GetMachines(), selfID)
		}
	}

	var b strings.Builder
	if wrapXML {
		b.WriteString("<vantaloom_machines>\n")
	}
	fmt.Fprintf(&b, "This session runs on machine %q (os=%s) and is authorized to access %d remote machine(s):\n",
		selfID, runtime.GOOS, len(remoteIDs))

	for _, id := range remoteIDs {
		name := id
		osName := "unknown"
		status := "unknown"
		if mn := fleetByID[id]; mn != nil {
			if n := strings.TrimSpace(mn.GetName()); n != "" {
				name = n
			}
			if o := strings.TrimSpace(mn.GetOs()); o != "" {
				osName = o
			}
			if mn.GetOnline() {
				status = "online"
			} else {
				status = "offline"
			}
		}

		var mountParts []string
		for _, m := range mounts {
			if node.NormalizeID(m.GetNodeId()) != id || strings.TrimSpace(m.GetPath()) == "" {
				continue
			}
			mode := "read-write"
			if m.GetReadOnly() {
				mode = "read-only"
			}
			mountParts = append(mountParts, fmt.Sprintf("%s (%s)", strings.TrimSpace(m.GetPath()), mode))
		}
		slices.Sort(mountParts)
		mountDesc := "none (unbound scratchpad)"
		if len(mountParts) > 0 {
			mountDesc = strings.Join(mountParts, "; ")
		}
		fmt.Fprintf(&b, "- id=%q name=%q os=%s shell=%q status=%s mounts=[%s]\n",
			id, name, osName, shellHintForOS(osName), status, mountDesc)
	}

	fmt.Fprintf(&b, "Cross-machine usage:\n"+
		"- MCP tools: pass `\"machine\": \"<id>\"` to Vantaloom tools (%s). Use the target machine's native OS path & shell syntax.\n"+
		"- Binary / recursive file copy: call `vantaloom_transfer_file` (`source_machine`, `source_path`, `target_machine`, `target_path`, `recursive`) or `vtl fs cp [-r] <srcMachine>:<src> <dstMachine>:<dst>`.\n"+
		"- `vtl` CLI (available in your local shell `PATH`): `vtl exec -m <id> [-C <cwd>] -- <cmd>`, `vtl fs read|write|edit|ls|glob|grep|stat|cp -m <id> ...`, `vtl proc output|input|kill -m <id> ...`, `vtl machine list`, `vtl session ...`.\n"+
		"- Stateful handles (`<machine_id>::<shell_id|terminal_id|page_id>`) automatically route follow-up calls to that machine.",
		crossMachineToolHintForScope(scope))
	if wrapXML {
		b.WriteString("\n</vantaloom_machines>")
	}
	return b.String()
}

func (h *Handler) renderAuthorizedMachinesBrief(ctx context.Context, convID string, scope mountScope) string {
	var rawMachines []string
	var mounts []*commonv1.MachinePath
	if live := h.liveSession(convID); live != nil {
		live.mu.Lock()
		rawMachines = slices.Clone(live.accessibleMachines)
		mounts = cloneMachinePathSlice(live.remoteMounts)
		live.mu.Unlock()
	}
	h.sessMu.Lock()
	cached, hasCached := h.convRemote[convID]
	h.sessMu.Unlock()
	if hasCached && cached.loaded {
		rawMachines = slices.Clone(cached.accessibleMachines)
		mounts = cloneMachinePathSlice(cached.remoteMounts)
	} else if len(rawMachines) == 0 && len(mounts) == 0 {
		if sc := h.remoteScopeForConversation(convID); sc.loaded {
			rawMachines = slices.Clone(sc.accessibleMachines)
			mounts = cloneMachinePathSlice(sc.remoteMounts)
		}
	}
	return h.renderAuthorizedMachinesRoster(ctx, rawMachines, mounts, scope, false)
}

func (h *Handler) remotePendingProcessWakeSources(convID string) []string {
	if h.procClient == nil {
		return nil
	}
	selfID := h.env.EffectiveNodeID()
	sc := h.remoteScopeForConversation(convID)
	var out []string
	for _, rawID := range sc.accessibleMachines {
		mID := node.NormalizeID(rawID)
		if mID == "" || node.IsLocal(mID, selfID) {
			continue
		}
		rCtx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), mID), 1500*time.Millisecond)
		res, err := h.procClient.ListAgentProcesses(rCtx, connect.NewRequest(&agentprocessesv1.ListAgentProcessesRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: mID}, ConversationId: convID,
		}))
		cancel()
		if err != nil {
			continue
		}
		for _, p := range res.Msg.GetProcesses() {
			if p.GetRunning() && p.GetBackground() {
				out = append(out, fmt.Sprintf("remote background command %s::%s (%s)", mID, p.GetShellId(), firstNonBlank(p.GetPurpose(), p.GetCommand())))
			}
		}
	}
	return out
}

// machinesTurnContext renders the SHA-256 fingerprinted `<vantaloom_machines>` block ONLY when at least one remote
// machine is authorized for this conversation (zero tokens on single-machine chats).
func (s *managedACPSession) machinesTurnContext(ctx context.Context) (text string, fp string) {
	s.mu.Lock()
	rawMachines := slices.Clone(s.accessibleMachines)
	mounts := cloneMachinePathSlice(s.remoteMounts)
	scope := s.mountScope
	s.mu.Unlock()

	s.host.sessMu.Lock()
	cached, hasCached := s.host.convRemote[s.conversationID]
	s.host.sessMu.Unlock()
	if hasCached && cached.loaded {
		// Authoritative conversation remote scope replaces (never unions!) any prior session list so revocations take effect immediately.
		rawMachines = slices.Clone(cached.accessibleMachines)
		mounts = cloneMachinePathSlice(cached.remoteMounts)
	} else if len(rawMachines) == 0 && len(mounts) == 0 {
		if sc := s.host.remoteScopeForConversation(s.conversationID); sc.loaded {
			rawMachines = slices.Clone(sc.accessibleMachines)
			mounts = cloneMachinePathSlice(sc.remoteMounts)
		}
	}

	out := s.host.renderAuthorizedMachinesRoster(ctx, rawMachines, mounts, scope, true)
	if out == "" {
		return "", ""
	}
	return out, noticeFingerprint(out)
}
