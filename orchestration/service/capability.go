// Package service is core.orchestration: Vantaloom's cross-session orchestration tools, contributed to the one
// "vantaloom" MCP mount every agent gets (core.harness capability bus).
package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const pluginID = "core.orchestration"

// Handler implements HarnessCapabilityService for the orchestration tools.
type Handler struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler

	selfID  string
	store   conversationStore
	waker   inboxWaker
	loom    loomNetClient
	gate    folderGate
	settle  *settleWatch
	waiters *inboxWaiters
	limits  *sendLimiter
	now     func() time.Time

	folderMu sync.Mutex // one change of a session's folders at a time
}

// NewHandler wires the tools to the conversation store and the host's wake entry.
func NewHandler(store conversationStore, waker inboxWaker, dataDir string, keepAlive func(on bool)) (*Handler, error) {
	settle, err := newSettleWatch(dataDir, store, waker, keepAlive)
	if err != nil {
		return nil, err
	}
	return &Handler{
		selfID:  node.LocalID,
		store:   store,
		waker:   waker,
		settle:  settle,
		waiters: newInboxWaiters(),
		limits:  newSendLimiter(),
		now:     time.Now,
	}, nil
}

// OnDirectoryDelta takes one delta of the local conversation directory stream.
func (h *Handler) OnDirectoryDelta(msg *conversationsv1.WatchConversationsResponse) {
	h.onNodeDirectoryDelta(h.selfNodeID(), msg, true)
}

func (h *Handler) onNodeDirectoryDelta(sourceNode string, msg *conversationsv1.WatchConversationsResponse, isLocalStream bool) {
	nID := strings.TrimSpace(msg.GetNodeId())
	if nID == "" || isLocalStream {
		nID = sourceNode
	}
	switch msg.GetKind() {
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT:
		if c := msg.GetConversation(); c != nil {
			h.settle.observeOnNode(nID, c)
		}
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE:
		h.settle.removedOnNode(nID, msg.GetConversationId())
	case conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_QUEUE_UPDATED:
		if isLocalStream {
			h.waiters.onQueue(msg.GetConversationId(), msg.GetQueued())
		}
	}
}

// Run settles what a restart cut off, manages remote settle streams, and checks watched sessions periodically until ctx ends.
func (h *Handler) Run(ctx context.Context) {
	h.settle.bindRootContext(ctx, func(remoteNode string, msg *conversationsv1.WatchConversationsResponse) {
		h.onNodeDirectoryDelta(remoteNode, msg, false)
	})
	h.settle.resumeAfterStart(ctx)
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			h.settle.stopRemoteWatches()
			return
		case <-t.C:
			h.settle.reconcile(ctx)
		}
	}
}

type toolSpec struct {
	name, title, description, schema string
	risk                             harnessv1.CapabilityRiskLevel
}

const schemaMachineField = `"machine":{"type":"string","description":"Optional target machine id or display name from accessible_machines (omit for this machine)"}`

var tools = []toolSpec{
	{
		name: "vantaloom_whoami", title: "Who Am I", description: whoamiDescription,
		schema: `{"type":"object","properties":{}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
	},
	{
		name: "vantaloom_session_list", title: "List Sessions", description: sessionListDescription,
		schema: `{"type":"object","properties":{"machine":{"type":"string","description":"Optional target machine id/name, or \"*\" to list across this machine and all accessible_machines"},"query":{"type":"string","description":"Words that must all appear in the title, agent or id"},"status":{"type":"string","enum":["working","waiting","idle"]},"parent_session_id":{"type":"string","description":"Only the sub-agents of this session"},"include_archived":{"type":"boolean"},"limit":{"type":"integer","description":"Lines per page (default 20, max 100)"},"cursor":{"type":"string","description":"From a previous result, for the next page"}}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
	},
	{
		name: "vantaloom_session_send", title: "Message Another Session", description: sessionSendDescription,
		schema: `{"type":"object","properties":{"session_id":{"type":"string","description":"The other session's id (conv-…)"},` + schemaMachineField + `,"message":{"type":"string","description":"The message, self-contained; Markdown is fine. Omit for a pure notify_on_response subscription"},"notify_on_response":{"type":"boolean","description":"Be notified once when that session next settles"}},"required":["session_id"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
	{
		name: "vantaloom_session_events", title: "Read Session Events", description: sessionEventsDescription,
		schema: `{"type":"object","properties":{"session_id":{"type":"string","description":"The session to read (default: your own)"},` + schemaMachineField + `,"action":{"type":"string","enum":["overview","round","event","search"]},"tail_rounds":{"type":"integer","description":"For action overview: reverse TOC of the latest N rounds (default 20, max 50)"},"order":{"type":"string","enum":["asc","desc"],"description":"For action overview: round order (` + "`desc`" + ` newest first when tail_rounds is set)"},"offset":{"type":"integer","description":"For overview: rounds to skip from the end; for event: byte offset into output"},"round_id":{"type":"string","description":"For action round or event: a round id from an overview"},"from_round":{"type":"integer","description":"For action round: 1-based start round number (max 5 rounds per call)"},"to_round":{"type":"integer","description":"For action round: 1-based end round number (inclusive, max 5 rounds per call)"},"event_id":{"type":"string","description":"For action event: event_id from a folded tool line to read full input and paginated output"},"query":{"type":"string","description":"For action search: words that must all appear (optional when kinds is given)"},"kinds":{"type":"array","items":{"type":"string","enum":["user","assistant","tool","error"]},"description":"For action search: filter by event categories"},"limit":{"type":"integer","description":"Rounds to cover (overview default 10 max 50; search default 30 max 100) or byte limit for action event (default 8000 max 32000)"},"before_round":{"type":"string","description":"From an earlier result, for older rounds"},"max_content_length":{"type":"integer","description":"For action round: characters per message event (default 4000, max 12000; tool outputs >2KB fold automatically)"}}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
	},
	{
		name: "vantaloom_wait", title: "Wait", description: waitDescription,
		schema: `{"type":"object","properties":{"seconds":{"type":"number","description":"At most 600"},"reason":{"type":"string","description":"Why, in at most 10 words"}},"required":["seconds","reason"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
	},
	{
		name: "vantaloom_session_fork", title: "Fork Session", description: sessionForkDescription,
		schema: `{"type":"object","properties":{"session_id":{"type":"string","description":"The session to fork (default: your own)"},` + schemaMachineField + `,"target_machine":{"type":"string","description":"Optional authorized destination machine id/name for the forked session (default: same machine as source)"},"title":{"type":"string","description":"The fork's title (default: \"Fork · \" + the original's)"},"keep_last_n_rounds":{"type":"integer","description":"Optional: keep only the latest N finished rounds instead of all rounds"}}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	},
	{
		name: "vantaloom_session_create", title: "Create Session", description: sessionCreateDescription,
		schema: `{"type":"object","properties":{"title":{"type":"string","description":"Its title, one line"},` + schemaMachineField + `,"agent":{"type":"string","description":"Optional agent runtime id override"},"model":{"type":"string","description":"Optional active model id override"},"accessible_machines":{"type":"array","items":{"type":"string"},"description":"Optional subset of your accessible_machines granted to the new session"},"message":{"type":"string","description":"Its first message, self-contained; omit to leave it idle for your user"},"folders":{"type":"array","items":{"type":"string"},"description":"Absolute paths of folders it works in (default: yours)"},"same_agent_as":{"type":"string","description":"A session id: use that session's agent and launch settings instead of yours"},"notify_on_response":{"type":"boolean","description":"With a message: be notified once when it settles"}}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	},
	{
		name: addFolderTool, title: "Add Folder", description: addFolderDescription,
		schema: `{"type":"object","properties":{"path":{"type":"string","description":"Absolute path of an existing folder"},` + schemaMachineField + `,"reason":{"type":"string","description":"What your user asked for that needs it, one sentence"}},"required":["path","reason"]}`,
		// Not a command: harness decides on the folder itself, which it only knows once the path is resolved.
		risk: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
	{
		name: "vantaloom_session_rename", title: "Rename Session", description: sessionRenameDescription,
		schema: `{"type":"object","properties":{"session_id":{"type":"string","description":"The session to rename (default: your own)"},` + schemaMachineField + `,"title":{"type":"string","description":"The new title, one line"}},"required":["title"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	},
	{
		name: "vantaloom_session_archive", title: "Archive Session", description: sessionArchiveDescription,
		schema: `{"type":"object","properties":{"session_id":{"type":"string","description":"The session to archive or bring back, with its sub-agent sessions"},` + schemaMachineField + `,"archived":{"type":"boolean","description":"true = archive, false = bring back"}},"required":["session_id","archived"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
	},
}

func (h *Handler) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	out := make([]*harnessv1.CapabilityToolDescriptor, 0, len(tools))
	for _, t := range tools {
		readOnly := t.risk == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
		out = append(out, &harnessv1.CapabilityToolDescriptor{
			Name:            t.name,
			Title:           t.title,
			Description:     t.description,
			InputSchemaJson: t.schema,
			RiskLevel:       t.risk,
			ReadOnly:        readOnly,
			ParallelSafe:    readOnly,
			OwnerPluginId:   pluginID,
			CrossAgent:      true,
			AlwaysLoad:      true,
		})
	}
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{PluginId: pluginID, PluginVersion: "3.0.0", Tools: out}), nil
}

func (h *Handler) InvokeCapabilityTool(ctx context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	msg := req.Msg
	caller := strings.TrimSpace(msg.GetConversationId())
	raw := []byte(strings.TrimSpace(msg.GetArgumentsJson()))
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	call := &toolCall{InvokeCapabilityToolRequest: msg}
	var text string
	var err error
	if caller == "" {
		err = errNoSession
	} else {
		switch msg.GetToolName() {
		case "vantaloom_whoami":
			text, err = h.runWhoami(ctx, caller)
		case "vantaloom_session_list":
			text, err = h.runSessionList(ctx, caller, raw)
		case "vantaloom_session_send":
			text, err = h.runSessionSend(ctx, caller, raw)
		case "vantaloom_session_events":
			text, err = h.runSessionEvents(ctx, caller, raw)
		case "vantaloom_wait":
			text, err = h.runWait(ctx, caller, raw)
		case "vantaloom_session_fork":
			text, err = h.runSessionFork(ctx, caller, raw)
		case "vantaloom_session_create":
			text, err = h.runSessionCreate(ctx, call, raw)
		case addFolderTool:
			text, err = h.runAddFolder(ctx, call, raw)
		case "vantaloom_session_rename":
			text, err = h.runSessionRename(ctx, caller, raw)
		case "vantaloom_session_archive":
			text, err = h.runSessionArchive(ctx, caller, raw)
		default:
			err = errUnknownTool(msg.GetToolName())
		}
	}
	out := &harnessv1.InvokeCapabilityToolResponse{ContentText: text}
	if err != nil {
		out.ContentText, out.IsError = err.Error(), true
	}
	res := connect.NewResponse(out)
	if call.trail != "" {
		res.Header().Set(approvalTrailHeader, call.trail)
	}
	return res, nil
}
