package service

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mcpv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1"
	"vantaloom.dev/sdk/go/acp"
)

const (
	approveOnce   = harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ONCE
	approveAlways = harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_APPROVE_ALWAYS
)

// grantHarness records what acp-host tells harness: pre-grants, and the calls it passes on.
type grantHarness struct {
	fakeHarness
	pregrants []string
	checks    []*harnessv1.CheckActionGrantRequest
	stage2    []string
}

func (g *grantHarness) DecideApproval(_ context.Context, req *connect.Request[harnessv1.DecideApprovalRequest]) (*connect.Response[harnessv1.DecideApprovalResponse], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pregrants = append(g.pregrants, req.Msg.GetApprovalId())
	return connect.NewResponse(&harnessv1.DecideApprovalResponse{Resolved: true}), nil
}

func (g *grantHarness) CheckActionGrant(ctx context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	g.mu.Lock()
	g.checks = append(g.checks, req.Msg)
	g.stage2 = append(g.stage2, req.Header().Get("X-Vantaloom-Harness-Stage2"))
	g.mu.Unlock()
	return g.fakeHarness.CheckActionGrant(ctx, req)
}

func (g *grantHarness) GetHarnessPolicy(context.Context, *connect.Request[harnessv1.GetHarnessPolicyRequest]) (*connect.Response[harnessv1.GetHarnessPolicyResponse], error) {
	return connect.NewResponse(&harnessv1.GetHarnessPolicyResponse{Policy: &harnessv1.HarnessPolicy{}}), nil
}

func approvalModeSession(t *testing.T, convID string) (*managedACPSession, *grantHarness) {
	t.Helper()
	h, _, _, cleanup := setupTestHost(t)
	t.Cleanup(cleanup)
	gh := &grantHarness{}
	h.harnessClient = gh
	s := hostAutoSession(h, convID, "claude-code", claudeProfileForTest(), true)
	s.activeTurn.modeID = "acceptEdits"
	peerIn, _ := io.Pipe()
	_, peerOut := io.Pipe()
	s.peer = acp.NewPeer(peerIn, peerOut)
	return s, gh
}

// askAndDecide sends one permission request and answers the card it shows.
func askAndDecide(t *testing.T, s *managedACPSession, p acp.RequestPermissionParams, kind harnessv1.ApprovalDecisionKind) {
	t.Helper()
	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := s.handlePermissionRequest(context.Background(), p)
		done <- res
	}()
	id := waitPendingApproval(t, s)
	if _, err := s.host.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
		ConversationId: s.conversationID, ApprovalId: id, Decision: kind,
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.Outcome.Outcome != "selected" {
			t.Fatalf("answer: %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the permission request did not end")
	}
}

// asksTheUser: the request shows a card (it waits; here until its context ends) instead of being let through.
func asksTheUser(t *testing.T, s *managedACPSession, p acp.RequestPermissionParams) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	res, _ := s.handlePermissionRequest(ctx, p)
	return res.Outcome.Outcome == "cancelled"
}

func bash(id, command string) acp.RequestPermissionParams {
	in, _ := json.Marshal(map[string]string{"command": command})
	return permissionOf(id, "Bash", "execute", map[string]any{"toolName": "Bash"}, string(in))
}

var planRequest = permissionOf("toolu_plan", "ExitPlanMode", "switch_mode", map[string]any{"toolName": "ExitPlanMode"}, `{"plan":"1. 改代码"}`)

// Approving a plan is not approving a command: the next one asks, here and in harness.
func TestApprovingAPlanGrantsNothing(t *testing.T) {
	for _, kind := range []harnessv1.ApprovalDecisionKind{approveOnce, approveAlways} {
		s, gh := approvalModeSession(t, "c-plan")
		askAndDecide(t, s, planRequest, kind)
		if len(gh.pregrants) != 0 {
			t.Fatalf("%v: harness was told %v", kind, gh.pregrants)
		}
		if !asksTheUser(t, s, bash("toolu_1", "git push --force")) {
			t.Fatalf("%v: a command ran without asking after a plan was approved", kind)
		}
	}
}

// A one-time approval is for that call: another command, and another of the agent's tools, ask again.
func TestAOneTimeApprovalCoversOnlyThatCall(t *testing.T) {
	s, gh := approvalModeSession(t, "c-once")
	askAndDecide(t, s, bash("toolu_1", "ls"), approveOnce)
	if !asksTheUser(t, s, bash("toolu_2", "git push --force")) {
		t.Fatal("approving `ls` let another command through")
	}
	askAndDecide(t, s, permissionOf("toolu_3", "WebFetch", "fetch", map[string]any{"toolName": "WebFetch"}, `{"url":"https://a"}`), approveOnce)
	if !asksTheUser(t, s, bash("toolu_4", "git push --force")) {
		t.Fatal("approving a fetch let a command through")
	}
	if len(gh.pregrants) != 0 {
		t.Fatalf("harness was told %v", gh.pregrants)
	}
}

// 「始终允许」 keeps meaning what it did.
func TestAlwaysAllowIsUnchanged(t *testing.T) {
	s, gh := approvalModeSession(t, "c-always")
	askAndDecide(t, s, bash("toolu_1", "ls"), approveAlways)
	if asksTheUser(t, s, bash("toolu_2", "git status")) || asksTheUser(t, s, bash("toolu_3", "git log")) {
		t.Fatal("always allow asked again")
	}
	if len(gh.pregrants) != 1 || gh.pregrants[0] != "grant:exec:Bash" {
		t.Fatalf("harness was told %v", gh.pregrants)
	}
}

// Why a one-time approval is remembered at all: the agent asks before it calls a Vantaloom tool on its mount, and harness
// would ask again for the very same call. That call goes through marked as approved, once; the same tool with other
// arguments does not.
func TestAnApprovedMountedToolCallIsNotAskedTwice(t *testing.T) {
	s, gh := approvalModeSession(t, "c-mcp")
	s.host.mcpScopes = map[string]mountScope{"srv": {}}
	inv := &harnessMCPInvoker{host: s.host}
	mounted := func(id, command string) acp.RequestPermissionParams {
		return permissionOf(id, "mcp__vantaloom__vantaloom_update_memory", "other", map[string]any{"toolName": "mcp__vantaloom__vantaloom_update_memory"}, `{"text":"`+command+`","action":"add"}`)
	}
	run := func(callID, text string) bool {
		t.Helper()
		// The arguments arrive in another key order, and without the agent's call id (an HTTP mount carries none).
		if _, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv", ConversationID: "c-mcp", ToolCallID: callID}, "vantaloom_update_memory",
			json.RawMessage(`{"action": "add", "text": "`+text+`"}`)); err != nil {
			t.Fatal(err)
		}
		gh.mu.Lock()
		defer gh.mu.Unlock()
		return gh.lastCall.GetPreAuthorized()
	}
	askAndDecide(t, s, mounted("toolu_1", "喜欢中文"), approveOnce)
	if run("", "别的内容") {
		t.Fatal("other arguments were taken as approved")
	}
	if !run("", "喜欢中文") {
		t.Fatal("the approved call would be asked again")
	}
	if run("", "喜欢中文") {
		t.Fatal("a one-time approval was used twice")
	}
	// An agent whose mount carries the call id.
	askAndDecide(t, s, mounted("toolu_2", "喜欢深色"), approveOnce)
	if run("toolu_9", "喜欢浅色") {
		t.Fatal("another call was taken as approved")
	}
	if !run("toolu_2", "喜欢深色") {
		t.Fatal("the approved call id would be asked again")
	}
	if len(gh.pregrants) != 0 {
		t.Fatalf("harness was told %v", gh.pregrants)
	}
}

// The same for the tools of an MCP server the user installed: harness only checks the deny rules for the approved call.
func TestAnApprovedInstalledToolCallIsNotAskedTwice(t *testing.T) {
	s, gh := approvalModeSession(t, "c-inst")
	s.host.agentMCP = &fakeAgentMCP{}
	tool := &mcpv1.ConversationMcpTool{ExposedName: "github__create_issue", ServerName: "github", ToolName: "create_issue"}
	askAndDecide(t, s, permissionOf("toolu_1", "mcp__vantaloom__github__create_issue", "other",
		map[string]any{"toolName": "mcp__vantaloom__github__create_issue"}, `{"title":"Bug"}`), approveOnce)
	for _, args := range []string{`{"title":"另一个"}`, `{"title":"Bug"}`, `{"title":"Bug"}`} {
		if _, err := s.host.callInstalledTool(context.Background(), acp.ToolCallContext{ConversationID: "c-inst"}, tool, json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"", "1", ""}; !slices.Equal(gh.stage2, want) {
		t.Fatalf("already approved = %q, want %q", gh.stage2, want)
	}
}
