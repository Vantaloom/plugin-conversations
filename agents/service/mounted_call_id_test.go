package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

func reported(id, name, input, status string) acp.NormalizedUpdate {
	return acp.NormalizedUpdate{UpdateKind: "tool_call", ToolCallID: id, Title: name, Status: status, RawInput: json.RawMessage(input), Meta: map[string]any{"toolName": name}}
}

// A call that reaches the mount without the agent's id is the one the agent reports with the same tool and arguments;
// harness gets that id.
func TestACallOnTheMountFindsTheAgentsCall(t *testing.T) {
	s, gh := approvalModeSession(t, "c-id")
	s.host.mcpScopes = map[string]mountScope{"srv": {}}
	inv := &harnessMCPInvoker{host: s.host}
	const tool = "mcp__vantaloom__vantaloom_update_memory"
	s.handleSessionUpdate(reported("done", tool, `{"text":"a","action":"add"}`, "completed"))
	s.handleSessionUpdate(reported("other", tool, `{"text":"b","action":"add"}`, "in_progress"))
	s.handleSessionUpdate(reported("first", tool, `{"text":"a","action":"add"}`, "in_progress"))
	time.Sleep(2 * time.Millisecond)
	s.handleSessionUpdate(reported("second", tool, `{"text":"a","action":"add"}`, "in_progress"))
	call := func(id, text string) string {
		t.Helper()
		if _, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv", ConversationID: "c-id", ToolCallID: id}, "vantaloom_update_memory",
			json.RawMessage(`{"action": "add", "text": "`+text+`"}`)); err != nil {
			t.Fatal(err)
		}
		gh.mu.Lock()
		defer gh.mu.Unlock()
		return gh.lastCall.GetToolCallId()
	}
	for _, want := range []string{"first", "second"} { // equal calls each get their own
		if got := call("", "a"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if got := call("mine", "b"); got != "mine" {
		t.Fatalf("the id the mount carries was replaced by %q", got)
	}
	// The report may come after the call.
	go func() {
		time.Sleep(60 * time.Millisecond)
		s.handleSessionUpdate(reported("late", tool, `{"text":"c","action":"add"}`, "in_progress"))
	}()
	if got := call("", "c"); got != "late" {
		t.Fatalf("got %q for a call that was reported late", got)
	}
	if got := call("", "nobody reports this"); got != "" {
		t.Fatalf("got %q for a call the agent did not report", got)
	}
}

func TestACallOfASubAgentFindsItsID(t *testing.T) {
	s, _ := approvalModeSession(t, "c-sub")
	const input = `{"command":"go test"}`
	s.mirrors = map[string]*subagentMirror{
		"dispatch": {tools: map[string]*mirroredTool{
			"ended": {toolName: "mcp__vantaloom__vantaloom_exec", rawInput: input, ended: true},
			"open":  {toolName: "mcp__vantaloom__vantaloom_exec", rawInput: input, startedAt: time.Now()},
		}},
	}
	if got := s.mountedCallID(context.Background(), "vantaloom_exec", json.RawMessage(input)); got != "open" {
		t.Fatalf("got %q", got)
	}
	// Nothing runs any more: there is nothing to wait for.
	s.activeTurn, s.mirrors = nil, nil
	began := time.Now()
	if got := s.mountedCallID(context.Background(), "vantaloom_exec", json.RawMessage(input)); got != "" || time.Since(began) > callReportDelay/2 {
		t.Fatalf("got %q after %s", got, time.Since(began))
	}
}
