package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mcpv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_mcp/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/acp"
)

// trailHarness answers calls the way harness does: with the approval trail in a response header.
type trailHarness struct {
	grantHarness
	header string
	err    error
}

func (h *trailHarness) CallCapabilityTool(ctx context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	if h.err != nil {
		cErr := connect.NewError(connect.CodeInternal, h.err)
		cErr.Meta().Set(approvalTrailHeader, h.header)
		return nil, cErr
	}
	res, err := h.grantHarness.CallCapabilityTool(ctx, req)
	if err == nil {
		res.Header().Set(approvalTrailHeader, h.header)
	}
	return res, err
}

func (h *trailHarness) CheckActionGrant(ctx context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	res, err := h.grantHarness.CheckActionGrant(ctx, req)
	if err == nil {
		res.Header().Set(approvalTrailHeader, h.header)
	}
	return res, err
}

func trailHeader(t *testing.T, tr approvalTrail) string {
	t.Helper()
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// trailRig is a live session in a turn whose rows are recorded.
type trailRig struct {
	*managedACPSession
	rec *memConvRecorder
}

func newTrailRig(t *testing.T, mode string) *trailRig {
	t.Helper()
	h, rec, _, cleanup := setupTestHost(t)
	t.Cleanup(cleanup)
	h.harnessClient = &grantHarness{}
	s := hostAutoSession(h, "c-trail", "claude-code", claudeProfileForTest(), true)
	s.activeTurn.modeID = mode
	peerIn, _ := io.Pipe()
	_, peerOut := io.Pipe()
	s.peer = acp.NewPeer(peerIn, peerOut)
	return &trailRig{s, rec}
}

func (r *trailRig) update(kind, id, tool, input, status string) {
	r.handleSessionUpdate(acp.NormalizedUpdate{
		UpdateKind: kind, ToolCallID: id, Title: tool, HasTitle: true, ToolKind: "execute", Status: status,
		RawInput: json.RawMessage(input), Meta: map[string]any{"toolName": tool},
	})
}

// trail is what the row of the call shows (nil = nothing yet).
func (r *trailRig) trail(t *testing.T, id string) *approvalTrail {
	t.Helper()
	for _, ev := range r.rec.snapshotEvents(r.conversationID) {
		if !strings.HasSuffix(ev.GetId(), "-"+id) || ev.GetKind() == "input" {
			continue
		}
		var p struct {
			ToolCallID    string         `json:"toolCallId"`
			ApprovalTrail *approvalTrail `json:"approvalTrail"`
		}
		if err := json.Unmarshal([]byte(ev.GetPayloadJson()), &p); err != nil {
			t.Fatalf("payload %s: %v", ev.GetPayloadJson(), err)
		}
		return p.ApprovalTrail
	}
	t.Fatalf("no row for %s", id)
	return nil
}

func (r *trailRig) expect(t *testing.T, id, source, outcome string) *approvalTrail {
	t.Helper()
	got := r.trail(t, id)
	if got == nil || got.Source != source || got.Outcome != outcome {
		t.Fatalf("%s: %+v, want %s/%s", id, got, source, outcome)
	}
	return got
}

const pushArgs = `{"command":"git push"}`

// A command nobody was asked about: the row says which mode let it through.
func TestCommandsThatNobodyWasAskedAbout(t *testing.T) {
	r := newTrailRig(t, "unrestricted")
	r.update("tool_call", "call-free", "Bash", pushArgs, "pending")
	r.expect(t, "call-free", trailUnrestricted, trailExecuted)
	r.update("tool_call_update", "call-free", "Bash", pushArgs, "completed")
	r.expect(t, "call-free", trailUnrestricted, trailExecuted)

	r = newTrailRig(t, "auto")
	r.nativeAutoMode = true
	r.update("tool_call", "call-native", "Bash", pushArgs, "pending")
	r.expect(t, "call-native", trailAgentAuto, trailExecuted)

	r = newTrailRig(t, "acceptEdits")
	r.update("tool_call", "call-self", "Bash", `{"command":"ls"}`, "pending")
	if got := r.trail(t, "call-self"); got != nil {
		t.Fatalf("it may still ask: %+v", got)
	}
	r.update("tool_call_update", "call-self", "Bash", `{"command":"ls"}`, "completed")
	r.expect(t, "call-self", trailAgentSelf, trailExecuted)
}

// The permission broker's answers reach the row, each with who gave it.
func TestBrokerAnswersReachTheRow(t *testing.T) {
	run := func(t *testing.T, r *trailRig, id string, answer func(*trailRig)) *approvalTrail {
		t.Helper()
		r.update("tool_call", id, "Bash", pushArgs, "pending")
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = r.handlePermissionRequest(context.Background(), bash(id, "git push"))
		}()
		if answer != nil {
			answer(r)
		}
		<-done
		r.update("tool_call_update", id, "Bash", pushArgs, "completed")
		return r.trail(t, id)
	}
	click := func(kind harnessv1.ApprovalDecisionKind, note string) func(*trailRig) {
		return func(r *trailRig) {
			id := waitPendingApproval(t, r.managedACPSession)
			if _, err := r.host.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
				ConversationId: r.conversationID, ApprovalId: id, Decision: kind, Note: note,
			})); err != nil {
				t.Error(err)
			}
		}
	}
	r := newTrailRig(t, "acceptEdits")
	if got := run(t, r, "call-no", click(harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, "先别推")); got == nil || got.Source != trailUser || got.Outcome != trailRejected || got.Note != "先别推" {
		t.Fatalf("rejected: %+v", got)
	}
	if got := run(t, r, "call-yes", click(approveAlways, "")); got == nil || got.Source != trailUser || got.Outcome != trailExecuted {
		t.Fatalf("approved: %+v", got)
	}
	if got := run(t, r, "call-again", nil); got == nil || got.Source != trailGranted || got.Outcome != trailExecuted {
		t.Fatalf("granted: %+v", got)
	}

	// Auto mode: the record of the review, without what the row already has.
	r = newTrailRig(t, "auto")
	r.host.autoApproval = &fakeGate{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REFUSE, Record: &aav1.GateRecord{
			Gate: "hardRefuse", Command: "git push", ConversationId: "c-trail", DecidedBy: "mechanical", Reason: "硬拒绝",
		}}, nil
	}}
	got := run(t, r, "call-refused", nil)
	if got == nil || got.Source != trailGate || got.Outcome != trailRefused || !strings.Contains(string(got.Record), "硬拒绝") || strings.Contains(string(got.Record), "git push") {
		t.Fatalf("refused: %+v", got)
	}
	r.host.autoApproval = &fakeGate{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("plugin stopped"))
	}}
	if got := run(t, r, "call-down", nil); got == nil || got.Outcome != trailRefused || !strings.Contains(got.GateError, "plugin stopped") {
		t.Fatalf("gate down: %+v", got)
	}
	r.host.autoApproval = nil
	if got := run(t, r, "call-gone", nil); got == nil || got.Outcome != trailRefused || got.GateError == "" {
		t.Fatalf("gate missing: %+v", got)
	}
}

// Vantaloom's own tools: harness's trail reaches the row, with the agent's call id or without it, also when the call failed.
func TestHarnessTrailReachesTheRow(t *testing.T) {
	const tool = "mcp__vantaloom__vantaloom_update_memory"
	r := newTrailRig(t, "auto")
	har := &trailHarness{header: trailHeader(t, approvalTrail{Source: trailGate, Outcome: trailExecuted, Record: json.RawMessage(`{"gate":"autoScreened","jevMs":240}`)})}
	r.host.harnessClient = har
	r.host.mcpScopes = map[string]mountScope{"srv": {}}
	inv := &harnessMCPInvoker{host: r.host}
	call := func(rowID, mountID, text string) *approvalTrail {
		t.Helper()
		args := `{"text":"` + text + `","action":"add"}`
		r.update("tool_call", rowID, tool, args, "pending")
		if got := r.trail(t, rowID); got != nil {
			t.Fatalf("before the call: %+v", got)
		}
		_, _ = inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv", ConversationID: r.conversationID, ToolCallID: mountID},
			"vantaloom_update_memory", json.RawMessage(`{"action":"add","text":"`+text+`"}`))
		r.update("tool_call_update", rowID, tool, args, "completed")
		return r.trail(t, rowID)
	}
	if got := call("call-a", "", "喜欢中文"); got == nil || got.Source != trailGate || !strings.Contains(string(got.Record), "240") {
		t.Fatalf("without a call id: %+v", got)
	}
	if got := call("call-b", "call-b", "喜欢深色"); got == nil || got.Source != trailGate || got.Outcome != trailExecuted {
		t.Fatalf("with a call id: %+v", got)
	}
	har.err = errors.New("remote node offline")
	if got := call("call-c", "call-c", "喜欢浅色"); got == nil || got.Source != trailGate {
		t.Fatalf("a failed call: %+v", got)
	}
	har.err, har.header = nil, "%%%"
	if got := call("call-d", "call-d", "别的"); got == nil || got.Source != trailUnreadable || got.Note == "" {
		t.Fatalf("a header that cannot be read is told: %+v", got)
	}

	// A tool of an MCP server the user installed goes through the same review.
	har.header = trailHeader(t, approvalTrail{Source: trailGranted, Outcome: trailExecuted})
	r.host.agentMCP = &fakeAgentMCP{}
	const installed = "mcp__vantaloom__github__create_issue"
	r.update("tool_call", "call-e", installed, `{"title":"Bug"}`, "pending")
	if _, err := r.host.callInstalledTool(context.Background(), acp.ToolCallContext{ConversationID: r.conversationID},
		&mcpv1.ConversationMcpTool{ExposedName: "github__create_issue", ServerName: "github", ToolName: "create_issue"}, json.RawMessage(`{"title":"Bug"}`)); err != nil {
		t.Fatal(err)
	}
	r.update("tool_call_update", "call-e", installed, `{"title":"Bug"}`, "completed")
	r.expect(t, "call-e", trailGranted, trailExecuted)
}
