package service

import (
	"context"
	"strings"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Which of Vantaloom's tools (the one "vantaloom" MCP mount) a session is offered — one rule for every agent
// (docs/research/v3-roadmap-2026-12/L18-orchestration-mcp-should.md §3, E4-unified-skills-mcp-memory.md):
//
//   - official subscription (G6, user decision 2026-12-11): what a user could add to the agent as an MCP server
//     themselves — the cross-agent tools except memory and MCP install; the agent's prompt is never touched;
//   - an adapter that keeps its agent's own work tools (its launch plan sets cross_agent_tools_only — external agents
//     on a dedicated direct endpoint): only the cross-agent tools, the ones no agent has natively (memory, MCP install,
//     installed MCP servers, cross-session orchestration, wait);
//   - otherwise (the Vantaloom agent, external agents on the gateway): every tool;
//   - plus, on a cross-agent-only or official mount, the tools the launch plan lists in mount_extra_tools (Codex on a
//     direct endpoint with a model Codex does not know gets file tools: it has no apply_patch for it, H2; an agent
//     without a web reader gets the web search plugin's, H11);
//   - in every case minus the tools the launch plan lists in mount_omit_tools — the agent keeps its own tool for that
//     job (Antigravity on the gateway keeping its native tools), one tool per job (E5-tool-audit-should.md S1).
//
// A live session's mount scope comes from its launch plan (process_lifecycle.go → setMountScope, sess.mountScope).

// offersCanonicalWorkTool reports whether this mount already offers a canonical non-cross-agent work tool `name`
// (such as `vantaloom_read_file` or `vantaloom_exec`), so its `vantaloom_remote_*` backfill counterpart is skipped ("one tool per job").
func (s mountScope) offersCanonicalWorkTool(name string) bool {
	if s.none || s.omit[name] {
		return false
	}
	if s.official || s.crossAgentOnly {
		return s.extra[name]
	}
	return true
}

// needsRemoteBackfill reports whether this mount lacks one or more of Vantaloom's canonical work or sub-agent tools
// and therefore relies on `RemoteMachinesOnly` backfill tools (`vantaloom_remote_*`) plus dynamic
// `vantaloom_transfer_file` exposure when remote machines are authorized.
func (s mountScope) needsRemoteBackfill() bool {
	return s.official || s.crossAgentOnly || s.noHostSubagents ||
		s.omit["vantaloom_read_file"] || s.omit["vantaloom_write_file"] || s.omit["vantaloom_edit_file"] ||
		s.omit["vantaloom_glob"] || s.omit["vantaloom_grep"] || s.omit["vantaloom_exec"]
}

// offers: whether a harness tool is listed on a mount with this scope.
func (s mountScope) offers(td *harnessv1.CapabilityToolDescriptor) bool {
	name := td.GetName()
	if s.none || s.omit[name] {
		return false
	}
	if name == "vantaloom_compact_context" {
		return !s.official && s.contextGuardian
	}
	if td.GetRemoteMachinesOnly() {
		if s.official && officialExcludedTools[name] && !s.extra[name] {
			return false
		}
		if !s.hasRemoteMachines {
			return false
		}
		switch name {
		case "vantaloom_remote_read":
			return !s.offersCanonicalWorkTool("vantaloom_read_file")
		case "vantaloom_remote_write":
			return !s.offersCanonicalWorkTool("vantaloom_write_file")
		case "vantaloom_remote_edit":
			return !s.offersCanonicalWorkTool("vantaloom_edit_file")
		case "vantaloom_remote_search":
			return !s.offersCanonicalWorkTool("vantaloom_glob") || !s.offersCanonicalWorkTool("vantaloom_grep")
		case "vantaloom_remote_exec":
			return !s.offersCanonicalWorkTool("vantaloom_exec")
		case "vantaloom_remote_process_output":
			return !s.offersCanonicalWorkTool("vantaloom_process_output")
		case "vantaloom_remote_process_input":
			return !s.offersCanonicalWorkTool("vantaloom_process_input")
		case "vantaloom_remote_process_kill":
			return !s.offersCanonicalWorkTool("vantaloom_process_kill")
		case "vantaloom_remote_subagent":
			return s.batchPrefix == "" && (s.official || s.noHostSubagents)
		default:
			return s.needsRemoteBackfill()
		}
	}
	if name == "vantaloom_transfer_file" && (s.official || s.crossAgentOnly || s.omit["vantaloom_write_file"]) {
		return s.hasRemoteMachines
	}
	switch {
	case s.official:
		return (td.GetCrossAgent() && !officialExcludedTools[name]) || s.extra[name]
	case s.crossAgentOnly:
		return td.GetCrossAgent() || s.extra[name]
	default:
		return true
	}
}

// launchedSubagents is who ran the sub-agents of a conversation's last launch. Its record cannot tell: with some agents
// it depends on the launch plan (dispatchesHostSubagents).
type launchedSubagents struct {
	baseRtID string
	track    acphostv1.AgentTrackMode
	host     bool
}

func (h *Handler) noteLaunchedSubagents(convID string, l launchedSubagents) {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	if h.launchedSubagents == nil {
		h.launchedSubagents = map[string]launchedSubagents{}
	}
	h.launchedSubagents[convID] = l
}

// lastLaunchedHostSubagents: the plan of this conversation's last launch, for the same agent on the same track.
func (h *Handler) lastLaunchedHostSubagents(convID, baseRtID string, track acphostv1.AgentTrackMode) bool {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	l := h.launchedSubagents[convID]
	return l.host && l.baseRtID == baseRtID && (l.track == track || track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED)
}

// mountScopeOfRecord is what a conversation whose agent is not running would be offered, from its record: the
// adapters' launch rule (direct endpoint keeps the agent's own tools) applied to the launch snapshot.
func (h *Handler) mountScopeOfRecord(ctx context.Context, c *conversationsv1.ConversationItem) mountScope {
	base := ""
	if snap, ok := parseConversationLaunchSnapshot(c.GetLaunchConfigJson()); ok {
		base = strings.TrimSpace(snap.BaseRuntimeID)
	}
	if base == "" {
		base = h.resolveBaseRuntimeID(c.GetRuntime())
	}
	hasRemote := len(c.GetAccessibleMachineIds()) > 0 || len(c.GetRemoteWorkspaces()) > 0
	track := parseTrackModeString(c.GetTrackMode())
	noHostSub := !h.isBuiltinAgent(ctx, base) && !h.alwaysDispatchesHostSubagents(ctx, base) && !h.lastLaunchedHostSubagents(c.GetId(), base, track)
	guardian := h.acceptsContextGuardian(ctx, base)
	switch {
	case track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION:
		return mountScope{official: true, noHostSubagents: true, hasRemoteMachines: hasRemote}
	case track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT && !h.isBuiltinAgent(ctx, base):
		return mountScope{contextGuardian: guardian, crossAgentOnly: true, noHostSubagents: noHostSub, hasRemoteMachines: hasRemote}
	default:
		return mountScope{contextGuardian: guardian, noHostSubagents: noHostSub, hasRemoteMachines: hasRemote}
	}
}

// officialExcludedTools: cross-agent tools an official-subscription agent is not offered (memory lives in the prompt;
// L82 task mode never overlays official subscriptions, which use each agent's own native /goal or Goals).
var officialExcludedTools = map[string]bool{
	"vantaloom_update_memory":      true,
	"vantaloom_install_mcp_server": true,
	"vantaloom_task_mode":          true,
	"vantaloom_task_plan":          true,
	"vantaloom_task_should":        true,
}

// omitSet is the launch plan's mount_omit_tools as a lookup set (nil when there are none).
func omitSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			out[n] = true
		}
	}
	return out
}
