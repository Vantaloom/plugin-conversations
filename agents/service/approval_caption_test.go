package service

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// A permission request is called what its call's row in the flow says (agy-fixes-should.md §2): Antigravity titles
// an MCP call "Run mcp_<server>_<tool>", the card must not show that.
func TestApprovalCaptionIsTheRowsWords(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-cap", true)
	sess.activeTurn.openTools = map[string]*trackedToolEvent{
		// Announced before the agent asked: the host already knows what the call is.
		"t-open": {toolName: "mcp_vantaloom_vantaloom_browser_open", acpKind: "execute", rawInput: `{"url":"https://example.com"}`},
	}
	for _, tc := range []struct {
		name string
		call acp.PermissionToolCall
		want string
	}{
		{"agy whoami", acp.PermissionToolCall{ToolCallID: "t1", Title: "Run mcp_vantaloom_vantaloom_whoami", Kind: "execute", RawInput: json.RawMessage(`{"toolAction":"Get session identity","toolSummary":"Get session identity"}`)}, "同伴 查看自己的会话 id"},
		{"agy installed server", acp.PermissionToolCall{ToolCallID: "t2", Title: "Run mcp_vantaloom_github__create_issue", Kind: "execute", RawInput: json.RawMessage(`{"title":"Bug","toolSummary":"Open issue"}`)}, "调用 github · create_issue"},
		{"agy own server", acp.PermissionToolCall{ToolCallID: "t3", Title: "Run mcp_github_create_issue", Kind: "execute"}, "调用 github · create_issue"},
		{"agy memory", acp.PermissionToolCall{ToolCallID: "t4", Title: "Run mcp_vantaloom_vantaloom_update_memory", Kind: "execute", RawInput: json.RawMessage(`{"action":"add","text":"用户偏好中文"}`)}, "记忆 用户偏好中文"},
		{"tracked row", acp.PermissionToolCall{ToolCallID: "t-open", Kind: "execute"}, "浏览 open example.com"},
		{"command", acp.PermissionToolCall{ToolCallID: "t5", Title: "Bash", Kind: "execute", RawInput: json.RawMessage(`{"command":"git push","description":"推送"}`)}, "运行 推送"},
		{"plan confirmation keeps the agent's title", acp.PermissionToolCall{ToolCallID: "t6", Title: "ExitPlanMode", Kind: "switch_mode", RawInput: json.RawMessage(`{"plan":"1. x"}`)}, "ExitPlanMode"},
	} {
		if got := sess.approvalCaption(tc.call); got != tc.want {
			t.Fatalf("%s: caption %q, want %q", tc.name, got, tc.want)
		}
	}
}

// End to end: the listed approval carries the caption; the note sent back names the call as the agent did.
func TestAntigravityMCPApprovalIsListedInTheRowsWords(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-agy", true)
	inR, _ := io.Pipe()
	_, outW := io.Pipe()
	sess.peer = acp.NewPeer(inR, outW)

	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := sess.handlePermissionRequest(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.PermissionToolCall{ToolCallID: "t1", Title: "Run mcp_vantaloom_vantaloom_whoami", Kind: "execute", RawInput: json.RawMessage(`{"toolSummary":"Get session identity"}`)},
			Options:  []acp.PermissionOption{{OptionID: "allow", Kind: "allow_once"}, {OptionID: "deny", Kind: "reject_once"}},
		})
		done <- res
	}()
	got := waitPending(t, h, 1)
	if got[0].GetTitle() != "同伴 查看自己的会话 id" {
		t.Fatalf("listed as %q", got[0].GetTitle())
	}
	var payload struct {
		ApprovalID string `json:"approvalId"`
	}
	if err := json.Unmarshal([]byte(got[0].GetPayloadJson()), &payload); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	agentTitle := sess.approvals[payload.ApprovalID].agentTitle
	sess.mu.Unlock()
	if agentTitle != "Run mcp_vantaloom_vantaloom_whoami" {
		t.Fatalf("agent title %q", agentTitle)
	}
	if _, err := h.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
		ConversationId: "c-agy", ApprovalId: payload.ApprovalID, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.Outcome.OptionID != "allow" {
			t.Fatalf("outcome %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("permission request did not end")
	}
}
