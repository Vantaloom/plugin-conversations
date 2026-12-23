package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

func subagentUpdate(t *testing.T, update map[string]any) acp.NormalizedUpdate {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"sessionId": "s1", "update": update})
	if err != nil {
		t.Fatal(err)
	}
	u, err := acp.ParseSessionUpdate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func childOf(store *fullRelayConvStore, parentID string) *conversationsv1.ConversationItem {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, c := range store.convs {
		if c.GetParentConversationId() == parentID {
			return c.CloneVT()
		}
	}
	return nil
}

func eventKinds(store *fullRelayConvStore, convID string) []string {
	store.mu.Lock()
	defer store.mu.Unlock()
	var out []string
	for _, ev := range store.events[convID] {
		out = append(out, ev.GetKind()+":"+ev.GetTitle())
	}
	return out
}

// Claude Code's Agent tool: the sub-agent's own messages and tool calls (tagged with the dispatching tool call)
// land in a read-only child conversation linked to the dispatch row, never in the caller's flow; the child stops
// running when the dispatch returns.
func TestSubagentUpdatesMirrorIntoReadOnlyChild(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	store.convs["parent"] = &conversationsv1.ConversationItem{Id: "parent", Runtime: "claude-code", RuntimeName: "Claude Code", ActiveModelId: "inherited", WorkspaceRoots: []string{"root"}}
	ccProfile := ToolProfileFromDescriptor(&acphostv1.AgentRuntimeDescriptor{
		ToolAssimilationRules: []*acphostv1.NativeToolAssimilationRule{{
			NativeNames:      []string{"Agent"},
			FlowKind:         "subagent",
			ActionLabel:      "子代理",
			AcpKind:          "think",
			SubagentDispatch: acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_CALL_BOUND,
		}},
	})
	s := &managedACPSession{host: h, conversationID: "parent", runtimeID: "claude-code", toolProfile: ccProfile}
	s.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}

	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "toolu_A", "title": "Agent", "kind": "think", "status": "in_progress",
		"rawInput": map[string]any{"description": "Explore the repo", "prompt": "List the Go modules.", "subagent_type": "Explore"},
		"_meta":    map[string]any{"toolName": "Agent"},
	}))
	sub := func(update map[string]any) {
		meta, _ := update["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
		}
		meta[acp.MetaParentToolCallID] = "toolu_A"
		update["_meta"] = meta
		s.handleSessionUpdate(subagentUpdate(t, update))
	}
	sub(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Looking around."}})
	sub(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "toolu_B", "title": "Glob", "kind": "search", "status": "in_progress",
		"rawInput": map[string]any{"pattern": "**/go.mod"}, "_meta": map[string]any{"toolName": "Glob"}})
	sub(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "toolu_B", "status": "completed", "rawOutput": "a/go.mod\nb/go.mod",
		"_meta": map[string]any{"toolName": "Glob"}})
	sub(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Two modules."}})

	parentKinds := eventKinds(store, "parent")
	if len(parentKinds) != 1 || !strings.HasPrefix(parentKinds[0], "subagent:") {
		t.Fatalf("the caller's flow keeps only the dispatch row, got %v", parentKinds)
	}
	child := childOf(store, "parent")
	if child == nil {
		t.Fatal("no mirror conversation was opened")
	}
	if child.GetActiveModelId() != "inherited" || strings.Join(child.GetWorkspaceRoots(), ",") != "root" {
		t.Fatal("child lost inherited model or workspace")
	}
	if !child.GetReadOnly() || child.GetTitle() != "Explore the repo" || child.GetRuntime() != "claude-code" {
		t.Fatalf("mirror record: readOnly=%v title=%q runtime=%q", child.GetReadOnly(), child.GetTitle(), child.GetRuntime())
	}
	store.mu.Lock()
	dispatchEventID := store.events["parent"][0].GetId()
	store.mu.Unlock()
	if child.GetParentEventId() != dispatchEventID {
		t.Fatalf("mirror links to %q, dispatch row is %q", child.GetParentEventId(), dispatchEventID)
	}
	got := strings.Join(eventKinds(store, child.GetId()), " | ")
	want := "user:List the Go modules. | assistant:Looking around. | search:"
	if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "assistant:Two modules.") {
		t.Fatalf("mirror events = %s", got)
	}
	if !store.isRunning(child.GetId()) {
		t.Fatal("the mirror runs while the sub-agent works")
	}

	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "toolu_A", "status": "completed", "rawOutput": "Two modules.",
		"_meta": map[string]any{"toolName": "Agent"},
	}))
	if store.isRunning(child.GetId()) {
		t.Fatal("the mirror stops when the dispatch returns")
	}
}

func TestSubagentRunRefusesUnknownToolCallAndSubagentCallers(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	s := &managedACPSession{host: h, conversationID: "parent", runtimeID: "vantaloom"}
	raw, _ := json.Marshal(acp.SubagentRunParams{SessionID: "s1", ToolCallID: "call_1", Prompt: "do it"})
	if _, err := s.handleSubagentRun(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("no running dispatch row: want an error, got %v", err)
	}

	store.convs["child"] = &conversationsv1.ConversationItem{Id: "child", Runtime: "vantaloom", ParentConversationId: "parent"}
	_, err := h.runSubagent(context.Background(), subagentSpec{
		parentID: "child", parentEventID: "tc-1", template: &acphostv1.StartTurnRequest{}, title: "x", prompt: "y",
	})
	if err == nil || !strings.Contains(err.Error(), "cannot dispatch") {
		t.Fatalf("a sub-agent dispatching a sub-agent: want refusal, got %v", err)
	}
}

func TestClientCapabilitiesOfferSubagentsOnlyToTopLevelConversations(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	store.convs["top"] = &conversationsv1.ConversationItem{Id: "top"}
	store.convs["sub"] = &conversationsv1.ConversationItem{Id: "sub", ParentConversationId: "top"}
	for id, want := range map[string]bool{"top": true, "sub": false, "missing": false, "_probe_models_x": false} {
		caps, err := h.clientCapabilitiesFor(context.Background(), id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got := acp.ClientSupportsSubagents(caps); got != want {
			t.Fatalf("%s: subagents offered = %v, want %v", id, got, want)
		}
	}
}

func TestSubagentHelpers(t *testing.T) {
	if got := subagentTitle("", "Find every TODO in the repo and group them by package, then report back"); !strings.HasSuffix(got, "…") || len([]rune(got)) != subagentChildTitleRunes+1 {
		t.Fatalf("long prompt title = %q", got)
	}
	if got := subagentTitle("  Review  ", "x"); got != "Review" {
		t.Fatalf("description title = %q", got)
	}
	d := parseSubagentDispatch(`{"description":"d","prompt":"p","run_in_background":true}`)
	if d.Description != "d" || d.Prompt != "p" || !d.Background {
		t.Fatalf("dispatch = %+v", d)
	}
	// G9 + B2: Antigravity's invoke_subagent is declared by its adapter descriptor as a detached dispatch.
	agyProfile := ToolProfileFromDescriptor(&acphostv1.AgentRuntimeDescriptor{
		ToolAssimilationRules: []*acphostv1.NativeToolAssimilationRule{{
			NativeNames:      []string{"invoke_subagent"},
			FlowKind:         "subagent",
			ActionLabel:      "子代理",
			AcpKind:          "think",
			SubagentDispatch: acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_DETACHED,
		}},
	})
	if d := parseSubagentDispatch(`{"Role":"Echo Helper","Prompt":"run echo","TypeName":"echoer"}`); d.Description != "Echo Helper" || d.Prompt != "run echo" ||
		!agyProfile.IsSubagentDispatch("invoke_subagent") || !agyProfile.IsDetachedSubagentDispatch("invoke_subagent") {
		t.Fatalf("agy dispatch = %+v", d)
	}
	h := &Handler{sessions: map[string]*managedACPSession{
		"child": {lastTurnReply: turnReply{roundID: "r1", text: "final"}},
	}}
	if got := h.finishedTurnReply("child", "r1"); got != "final" {
		t.Fatalf("last reply = %q", got)
	}
	if got := h.finishedTurnReply("child", "r0"); got != "" {
		t.Fatalf("another round's reply must not be handed back, got %q", got)
	}
}

// E1 M24: a background sub-agent (Claude Code Agent with run_in_background) launches, its call returns at once and
// the caller's turn ends; its messages come afterwards. Its mirror still opens on the dispatch row, does not end with
// the turn, and ends with the sub-agent's own end notice (MetaSubagentEnded).
func TestBackgroundSubagentMirrorOutlivesTheTurn(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	store.convs["parent"] = &conversationsv1.ConversationItem{Id: "parent", Runtime: "claude-code", RuntimeName: "Claude Code"}
	ccProfile := ToolProfileFromDescriptor(&acphostv1.AgentRuntimeDescriptor{
		ToolAssimilationRules: []*acphostv1.NativeToolAssimilationRule{{
			NativeNames:      []string{"Agent"},
			FlowKind:         "subagent",
			ActionLabel:      "子代理",
			AcpKind:          "think",
			SubagentDispatch: acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_CALL_BOUND,
		}},
	})
	s := &managedACPSession{host: h, conversationID: "parent", runtimeID: "claude-code", toolProfile: ccProfile}
	s.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}

	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "toolu_BG", "title": "Agent", "kind": "think", "status": "in_progress",
		"rawInput": map[string]any{"description": "后台镜像", "prompt": "sleep then answer", "run_in_background": true},
		"_meta":    map[string]any{"toolName": "Agent"},
	}))
	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "toolu_BG", "status": "completed", "rawOutput": "Async agent launched",
		"_meta": map[string]any{"toolName": "Agent"},
	}))
	// The caller's turn ends before the sub-agent says anything.
	s.finishSubagentMirrors()
	s.activeTurn = nil

	bg := func(update map[string]any) {
		meta, _ := update["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
		}
		meta[acp.MetaParentToolCallID] = "toolu_BG"
		update["_meta"] = meta
		s.handleSessionUpdate(subagentUpdate(t, update))
	}
	bg(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "好"}})
	child := childOf(store, "parent")
	if child == nil {
		t.Fatal("a background sub-agent speaking after the turn must still get its mirror")
	}
	if child.GetTitle() != "后台镜像" || !store.isRunning(child.GetId()) {
		t.Fatalf("mirror: title=%q running=%v", child.GetTitle(), store.isRunning(child.GetId()))
	}
	s.finishSubagentMirrors() // another turn of the caller ends: the background sub-agent keeps running
	if !store.isRunning(child.GetId()) {
		t.Fatal("a background mirror must not end with the caller's turn")
	}
	bg(map[string]any{"sessionUpdate": "agent_message_chunk", "_meta": map[string]any{acp.MetaSubagentEnded: "completed"}})
	if store.isRunning(child.GetId()) {
		t.Fatal("the end notice ends the mirror")
	}
}

// Codex multi-agent: spawn_agent returns at once and the caller's turn may end; the sub-agent's updates still open a
// read-only mirror (treated like a background Agent), its turn ending ends the mirror, and send_input waking it again
// reopens the same mirror.
func TestCodexSpawnedAgentMirror(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	store.convs["parent"] = &conversationsv1.ConversationItem{Id: "parent", Runtime: "codex", RuntimeName: "Codex"}
	cxProfile := ToolProfileFromDescriptor(&acphostv1.AgentRuntimeDescriptor{
		ToolAssimilationRules: []*acphostv1.NativeToolAssimilationRule{{
			NativeNames:      []string{"spawnAgent", "spawn_agent"},
			FlowKind:         "subagent",
			ActionLabel:      "子代理",
			AcpKind:          "think",
			SubagentDispatch: acphostv1.SubagentDispatchMode_SUBAGENT_DISPATCH_MODE_DETACHED,
		}},
	})
	s := &managedACPSession{host: h, conversationID: "parent", runtimeID: "codex", toolProfile: cxProfile}
	s.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}

	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "call_spawn", "title": "spawnAgent", "kind": "think", "status": "in_progress",
		"rawInput": map[string]any{"tool": "spawnAgent", "prompt": "List the Go modules."},
		"_meta":    map[string]any{"toolName": "spawnAgent"},
	}))
	s.handleSessionUpdate(subagentUpdate(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "call_spawn", "status": "completed",
		"_meta": map[string]any{"toolName": "spawnAgent"},
	}))
	sub := func(update map[string]any) {
		meta, _ := update["_meta"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
		}
		meta[acp.MetaParentToolCallID] = "call_spawn"
		update["_meta"] = meta
		s.handleSessionUpdate(subagentUpdate(t, update))
	}
	sub(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Two modules."}})
	child := childOf(store, "parent")
	if child == nil || !store.isRunning(child.GetId()) {
		t.Fatal("the spawned agent gets a running mirror")
	}
	if child.GetContextUsedTokens() != 0 || child.GetContextWindowTokens() != 0 {
		t.Fatalf("a usage nobody reported: %d of %d", child.GetContextUsedTokens(), child.GetContextWindowTokens())
	}
	s.finishSubagentMirrors() // the caller's turn ends
	s.activeTurn = nil
	if !store.isRunning(child.GetId()) {
		t.Fatal("a spawned agent's mirror outlives the caller's turn")
	}

	// Its request is tried again: one row that counts, on its own conversation.
	for attempt := 1; attempt <= 2; attempt++ {
		sub(map[string]any{"sessionUpdate": "api_retry", "content": map[string]any{"type": "text", "text": "HTTP 503 overloaded"},
			"_meta": map[string]any{"attempt": attempt, "maxRetries": 2, "httpStatus": 503}})
	}
	var retries []*conversationsv1.ConversationEventItem
	for _, ev := range store.events[child.GetId()] {
		if ev.GetStatus() == "retried" {
			retries = append(retries, ev)
		}
	}
	if len(retries) != 1 || retries[0].GetKind() != "error" || retries[0].GetDetail() != "HTTP 503 overloaded" || !strings.Contains(retries[0].GetPayloadJson(), `"retryAttempt":2`) {
		t.Fatalf("retries: %+v", retries)
	}
	if len(store.events["parent"]) != 1 {
		t.Fatalf("the caller's flow got it: %v", eventKinds(store, "parent"))
	}

	usage := func(used, size int) {
		u := map[string]any{"sessionUpdate": "usage_update", "used": used}
		if size > 0 {
			u["size"] = size
		}
		sub(u)
	}
	measured := func() [2]uint64 {
		c := childOf(store, "parent")
		return [2]uint64{c.GetContextUsedTokens(), c.GetContextWindowTokens()}
	}
	usage(12000, 272000)
	if got := measured(); got != [2]uint64{12000, 272000} {
		t.Fatalf("usage %v", got)
	}
	sub(map[string]any{"sessionUpdate": "agent_message_chunk", "_meta": map[string]any{acp.MetaSubagentEnded: "completed"}})
	if store.isRunning(child.GetId()) {
		t.Fatal("its turn ending ends the mirror")
	}
	usage(15000, 0) // the last count of a turn may come after its end
	if got := measured(); got != [2]uint64{15000, 272000} || store.isRunning(child.GetId()) {
		t.Fatalf("usage %v, running again: %v", got, store.isRunning(child.GetId()))
	}
	if p := store.convs["parent"]; p.GetContextUsedTokens() != 0 {
		t.Fatalf("the caller's own context was given the sub-agent's usage: %d", p.GetContextUsedTokens())
	}
	sub(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "More."}})
	if !store.isRunning(child.GetId()) {
		t.Fatal("send_input waking it reopens the mirror")
	}
	if again := childOf(store, "parent"); again.GetId() != child.GetId() {
		t.Fatal("…the same mirror, not a new one")
	}
}

func TestSubagentEndBeforeFirstOutput(t *testing.T) {
	for _, how := range []string{"stopped", "failed"} {
		t.Run(how, func(t *testing.T) {
			store := newFullRelayConvStore()
			h := relayHandler(t, store)
			store.convs["parent"] = &conversationsv1.ConversationItem{Id: "parent", Runtime: "antigravity"}
			s := &managedACPSession{host: h, conversationID: "parent", runtimeID: "antigravity",
				dispatches: map[string]subagentDispatchRow{"child": {eventID: "dispatch", toolName: "invoke_subagent", rawInput: `{"Prompt":"Read input.txt"}`}},
			}
			end := acp.NormalizedUpdate{Meta: map[string]any{acp.MetaSubagentEnded: how}}
			s.mirrorSubagentUpdate("unrelated", end)
			if childOf(store, "parent") != nil {
				t.Fatal("unrelated task created a child conversation")
			}
			s.mirrorSubagentUpdate("child", end)
			s.mirrorSubagentUpdate("child", end)
			child := childOf(store, "parent")
			if child == nil || child.GetParentEventId() != "dispatch" || !child.GetReadOnly() || store.isRunning(child.GetId()) {
				t.Fatalf("missing or running child after %s: %v", how, child)
			}
		})
	}
}
