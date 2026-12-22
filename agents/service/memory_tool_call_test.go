package service

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"vantaloom.dev/sdk/go/acp"
)

// H10: a Vantaloom tool call says which kind of agent calls (memory is per agent) and carries the folders the turn
// context points it at (readable by the file tools).
func TestToolCallsCarryTheAgentKindAndReadableFolders(t *testing.T) {
	har := &fakeHarness{}
	h := newCapabilityHandler(t, nil, nil, nil, har)
	sess := fakeLiveSession(h, "c1", false)
	sess.baseRuntimeID = "codex"
	sess.setReadableDirs("memory", []string{`D:\data\agent-memory\agents\codex`, `D:\s\c1\capabilities\memory`})
	sess.setReadableDirs("skills", []string{`D:\data\agent-skills\skills\review`, `D:\data\agent-memory\agents\codex`})
	h.setMountScope("gw", mountScope{})
	inv := &harnessMCPInvoker{host: h}
	if _, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "gw", ConversationID: "c1"}, "vantaloom_update_memory", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	har.mu.Lock()
	call := har.lastCall
	har.mu.Unlock()
	want := []string{`D:\data\agent-memory\agents\codex`, `D:\s\c1\capabilities\memory`, `D:\data\agent-skills\skills\review`}
	if call.GetAgentKind() != "codex" || !slices.Equal(call.GetReadableDirs(), want) {
		t.Fatalf("call: kind %q dirs %v", call.GetAgentKind(), call.GetReadableDirs())
	}
}
