package service

import (
	"encoding/json"
	"strings"
	"testing"

	"vantaloom.dev/sdk/go/harness"
)

// A tool approval is named like that call's row in the flow — the user's words, not the English title written for
// models; a tool the assimilation does not know keeps its title.
func TestApprovalTitleUsesTheFlowWords(t *testing.T) {
	exec := harness.ToolDefinition{Name: "vantaloom_exec", Title: "Execute Supervised Command"}
	title := approvalTitle(exec, json.RawMessage(`{"command":"ping -n 40 127.0.0.1","background":true}`))
	if strings.Contains(title, "Execute Supervised Command") || !strings.Contains(title, "ping -n 40") {
		t.Fatalf("exec approval title %q", title)
	}
	withPurpose := approvalTitle(exec, json.RawMessage(`{"command":"npm ci","purpose":"安装依赖"}`))
	if !strings.Contains(withPurpose, "安装依赖") {
		t.Fatalf("exec approval with a purpose: %q", withPurpose)
	}
	// L55: the session tools that need the user's approval are named like their peer row.
	fork := harness.ToolDefinition{Name: "vantaloom_session_fork", Title: "Fork Session"}
	if got := approvalTitle(fork, json.RawMessage(`{"session_id":"conv-a"}`)); got != "同伴 Fork 会话 conv-a" {
		t.Fatalf("fork approval title %q", got)
	}
	archive := harness.ToolDefinition{Name: "vantaloom_session_archive", Title: "Archive Session"}
	if got := approvalTitle(archive, json.RawMessage(`{"session_id":"conv-b","archived":true}`)); got != "同伴 归档会话 conv-b" {
		t.Fatalf("archive approval title %q", got)
	}
	other := harness.ToolDefinition{Name: "some_plugin_tool", Title: "Do The Thing"}
	if got := approvalTitle(other, json.RawMessage(`{}`)); got != "Do The Thing" {
		t.Fatalf("unknown tool keeps its title, got %q", got)
	}
}
