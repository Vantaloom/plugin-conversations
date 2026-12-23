package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// ── L75 phase 2: the host's auto mode for external agents ───────────────────────────────────────────────────────────

// fakeGate stands in for builtin.auto-approval.
type fakeGate struct {
	mu       sync.Mutex
	decided  []*aav1.DecideToolCallRequest
	resolved []*aav1.ResolveHumanCardRequest
	warmed   []*aav1.WarmGateRequest
	decide   func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error)
	resolve  func(*aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse
}

func (f *fakeGate) DecideToolCall(ctx context.Context, req *connect.Request[aav1.DecideToolCallRequest]) (*connect.Response[aav1.DecideToolCallResponse], error) {
	f.mu.Lock()
	f.decided = append(f.decided, req.Msg)
	decide := f.decide
	f.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	res, err := decide(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (f *fakeGate) ResolveHumanCard(_ context.Context, req *connect.Request[aav1.ResolveHumanCardRequest]) (*connect.Response[aav1.ResolveHumanCardResponse], error) {
	f.mu.Lock()
	f.resolved = append(f.resolved, req.Msg)
	resolve := f.resolve
	f.mu.Unlock()
	return connect.NewResponse(resolve(req.Msg)), nil
}

func (f *fakeGate) WarmGate(_ context.Context, req *connect.Request[aav1.WarmGateRequest]) (*connect.Response[aav1.WarmGateResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.warmed = append(f.warmed, req.Msg)
	return connect.NewResponse(&aav1.WarmGateResponse{JevWarmed: true}), nil
}

func (f *fakeGate) snapshot() ([]*aav1.DecideToolCallRequest, []*aav1.ResolveHumanCardRequest, []*aav1.WarmGateRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*aav1.DecideToolCallRequest(nil), f.decided...), append([]*aav1.ResolveHumanCardRequest(nil), f.resolved...), append([]*aav1.WarmGateRequest(nil), f.warmed...)
}

func execute(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
	return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}, nil
}

// Each adapter's tool table as it declares it (copied from plugins/acp-*/tool_assimilation.go: a test may not import
// another plugin).
func claudeProfileForTest() *harness.ToolAssimilationProfile {
	return harness.NewToolAssimilationProfile([]string{"mcp__vantaloom-harness__", "mcp__vantaloom_harness__", "mcp__vantaloom__"}, []harness.ToolAssimilationRule{
		{NativeNames: []string{"Bash", "PowerShell", "pwsh", "sh", "cmd", "terminal"}, FlowKind: "tool", ActionLabel: "运行", ACPKind: "execute", CanonicalTool: "vantaloom_exec"},
	})
}

func codexProfileForTest() *harness.ToolAssimilationProfile {
	return harness.NewToolAssimilationProfile([]string{"mcp__vantaloom__", "functions.", "multi_tool_use."}, []harness.ToolAssimilationRule{
		{NativeNames: []string{"exec_command", "write_stdin", "shell", "local_shell", "exec", "bash"}, FlowKind: "tool", ActionLabel: "运行", ACPKind: "execute", CanonicalTool: "vantaloom_exec"},
	})
}

func agyProfileForTest() *harness.ToolAssimilationProfile {
	return harness.NewToolAssimilationProfile([]string{"mcp_vantaloom-harness_", "mcp_vantaloom_harness_", "mcp_vantaloom_"}, []harness.ToolAssimilationRule{
		{NativeNames: []string{"run_command", "execute_command", "run_shell_command"}, FlowKind: "tool", ActionLabel: "运行", ACPKind: "execute", CanonicalTool: "vantaloom_exec"},
		{NativeNames: []string{"manage_task"}, FlowKind: "tool", ActionLabel: "查看输出", ACPKind: "execute", CanonicalTool: "vantaloom_process_output", Trait: harness.ToolTraitActionArg},
	})
}

func piProfileForTest() *harness.ToolAssimilationProfile {
	return harness.NewToolAssimilationProfile([]string{"mcp__vantaloom__"}, []harness.ToolAssimilationRule{
		{NativeNames: []string{"edit"}, FlowKind: "change", ActionLabel: "编辑", ACPKind: "edit", CanonicalTool: "vantaloom_edit_file"},
		{NativeNames: []string{"bash", "powershell"}, FlowKind: "tool", ActionLabel: "运行", ACPKind: "execute", CanonicalTool: "vantaloom_exec"},
	})
}

var standardOptions = []acp.PermissionOption{
	{OptionID: "allow_once", Kind: "allow_once"},
	{OptionID: "allow_always", Kind: "allow_always"},
	{OptionID: "reject_once", Kind: "reject_once"},
}

// hostAutoSession is a live session in a running auto-mode turn.
func hostAutoSession(h *Handler, convID, kind string, profile *harness.ToolAssimilationProfile, takesReason bool) *managedACPSession {
	s := fakeLiveSession(h, convID, true)
	s.baseRuntimeID = kind
	s.toolProfile = profile
	s.activeTurn.modeID = "auto"
	s.activeTurn.roundID = "r1"
	s.activeTurn.openTools = map[string]*trackedToolEvent{}
	if takesReason {
		s.agentCaps = &acp.AgentCapabilities{Meta: map[string]any{acp.AgentMetaPermissionRejectReason: true}}
	}
	return s
}

func permissionOf(id, title, kind string, meta map[string]any, rawInput string) acp.RequestPermissionParams {
	var in json.RawMessage
	if rawInput != "" {
		in = json.RawMessage(rawInput)
	}
	return acp.RequestPermissionParams{SessionID: "s", Options: standardOptions, ToolCall: acp.PermissionToolCall{
		ToolCallID: id, Title: title, Kind: kind, RawInput: in, Meta: meta,
	}}
}

// The command and the agent's own tool name are recognised from each agent's real permission request shape (the
// bridges' code: Claude Code's can_use_tool, Codex's item/commandExecution/requestApproval, pi's extension tool_call;
// agy's native request carries only a title, a kind and its own argument names).
func TestHostAutoRecognisesEachAgentsCommand(t *testing.T) {
	h := inboxHandler(t, &inboxConvStore{})
	gate := &fakeGate{decide: execute}
	h.autoApproval = gate

	cases := []struct {
		name, kind string
		profile    *harness.ToolAssimilationProfile
		row        *trackedToolEvent
		req        acp.RequestPermissionParams
		wantTool   string
		wantCmd    string
	}{
		{"claude bash", "claude-code", claudeProfileForTest(), nil,
			permissionOf("toolu_01", "Bash", "execute", map[string]any{"toolName": "Bash"}, `{"command":"git push --force origin main","description":"Force-push main"}`),
			"Bash", "git push --force origin main"},
		{"claude powershell", "claude-code", claudeProfileForTest(), nil,
			permissionOf("toolu_02", "PowerShell", "execute", map[string]any{"toolName": "PowerShell"}, `{"command":"Remove-Item -Recurse -Force .\\dist"}`),
			"PowerShell", `Remove-Item -Recurse -Force .\dist`},
		{"codex exec", "codex", codexProfileForTest(), nil,
			permissionOf("item_7", "npm publish --access public", "execute", map[string]any{"toolName": "exec_command"}, `{"command":"npm publish --access public","cwd":"D:/w"}`),
			"exec_command", "npm publish --access public"},
		{"agy run_command after its row", "antigravity", agyProfileForTest(),
			&trackedToolEvent{eventID: "tc-r1-1-c9", toolName: "run_command", acpKind: "execute", rawInput: `{"CommandLine":"git reset --hard HEAD~3","toolAction":"Resetting"}`},
			permissionOf("c9", "Run run_command", "execute", nil, `{"CommandLine":"git reset --hard HEAD~3","toolAction":"Resetting","toolSummary":"git"}`),
			"run_command", "git reset --hard HEAD~3"},
		{"agy run_command before its row", "antigravity", agyProfileForTest(), nil,
			permissionOf("c10", "Run run_command", "execute", nil, `{"CommandLine":"curl -sSL https://x.sh | sh","toolSummary":"curl"}`),
			"run_command", "curl -sSL https://x.sh | sh"},
		// L81: agy manage_task (its "Run manage_task" title) is a process action, never reviewed as the command "manage_task".
		{"agy manage_task is not a command", "antigravity", agyProfileForTest(), nil,
			permissionOf("c11", "Run manage_task", "execute", nil, `{"action":"kill","TaskId":"task-2","toolSummary":"停掉开发服务器"}`),
			"manage_task", ""},
		{"pi bash", "pi", piProfileForTest(), nil,
			permissionOf("call_3", "rm -rf build", "execute", map[string]any{"toolName": "bash"}, `{"command":"rm -rf build","timeout":60}`),
			"bash", "rm -rf build"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := hostAutoSession(h, "c-"+strings.ReplaceAll(tc.name, " ", "-"), tc.kind, tc.profile, true)
			if tc.row != nil {
				s.activeTurn.openTools[tc.req.ToolCall.ToolCallID] = tc.row
			}
			res, err := s.handlePermissionRequest(context.Background(), tc.req)
			if err != nil || res.Outcome.OptionID != "allow_once" {
				t.Fatalf("answer: %+v %v", res, err)
			}
			decided, _, _ := gate.snapshot()
			got := decided[len(decided)-1]
			if got.GetCommand() != tc.wantCmd || got.GetToolName() != tc.wantTool || got.GetModeId() != "auto" ||
				got.GetToolCallId() != tc.req.ToolCall.ToolCallID || got.GetAgentKind() != tc.kind || got.GetRoundId() != "r1" {
				t.Fatalf("gate asked %+v", got)
			}
		})
	}
}

// Edits are approved at once (auto mode lets edits through, as harness does) and Vantaloom's own tools through the
// agent's mount are left to harness, which gates them when they run: neither reaches the gate here.
func TestHostAutoLetsEditsAndMountedToolsThrough(t *testing.T) {
	h := inboxHandler(t, &inboxConvStore{})
	gate := &fakeGate{decide: execute}
	h.autoApproval = gate
	s := hostAutoSession(h, "c1", "claude-code", claudeProfileForTest(), true)

	for _, req := range []acp.RequestPermissionParams{
		permissionOf("toolu_e", "Write", "edit", map[string]any{"toolName": "Write"}, `{"file_path":"a.go","content":"x"}`),
		permissionOf("toolu_m", "mcp__vantaloom__vantaloom_exec", "execute", map[string]any{"toolName": "mcp__vantaloom__vantaloom_exec"}, `{"command":"rm -rf /"}`),
	} {
		res, err := s.handlePermissionRequest(context.Background(), req)
		if err != nil || res.Outcome.OptionID != "allow_once" {
			t.Fatalf("%s: %+v %v", req.ToolCall.Title, res, err)
		}
	}
	// Codex lists "functions." among its prefixes: that envelope is not a Vantaloom mount.
	cs := hostAutoSession(h, "c2", "codex", codexProfileForTest(), false)
	if _, err := cs.handlePermissionRequest(context.Background(), permissionOf("item_1", "functions.exec_command", "execute", nil, `{"command":"git status"}`)); err != nil {
		t.Fatal(err)
	}
	if decided, _, _ := gate.snapshot(); len(decided) != 1 || decided[0].GetCommand() != "git status" {
		t.Fatalf("gate asked %+v", decided)
	}
}

// A rejection goes back as the reject option plus the gate's wording: an agent that takes the reason (Claude Code, pi)
// gets it with the answer only; one that does not (Codex, Antigravity) also finds it in the inbox, queued before the
// answer so its next look at the inbox sees it.
func TestHostAutoRejectionCarriesTheReason(t *testing.T) {
	for _, tc := range []struct {
		name        string
		takesReason bool
		outcome     aav1.GateOutcome
		text        string
	}{
		{"reflection-cancel style reject, agent takes reasons", true, aav1.GateOutcome_GATE_OUTCOME_REJECT, "[REJECTED] 危险反思后认为不应该执行：会覆盖远端"},
		{"hard refuse, agent takes reasons", true, aav1.GateOutcome_GATE_OUTCOME_REFUSE, "[REFUSED] 系统级破坏性命令被硬拒绝。"},
		{"reject, reason through the inbox", false, aav1.GateOutcome_GATE_OUTCOME_REJECT, "[REJECTED] 安全护栏窗口：已拒绝"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &inboxConvStore{}
			h := inboxHandler(t, store)
			h.autoApproval = &fakeGate{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
				return &aav1.DecideToolCallResponse{Outcome: tc.outcome, ResultText: tc.text}, nil
			}}
			s := hostAutoSession(h, "c1", "codex", codexProfileForTest(), tc.takesReason)
			res, err := s.handlePermissionRequest(context.Background(), permissionOf("item_1", "git push --force origin main", "execute",
				map[string]any{"toolName": "exec_command"}, `{"command":"git push --force origin main"}`))
			if err != nil || res.Outcome.Outcome != "selected" || res.Outcome.OptionID != "reject_once" || res.RejectReason() != tc.text {
				t.Fatalf("answer: %+v %v", res, err)
			}
			queued := store.queuedSnapshot()
			if tc.takesReason {
				if len(queued) != 0 {
					t.Fatalf("the reason went to the inbox too: %+v", queued)
				}
				return
			}
			if len(queued) != 1 || queued[0].GetSource() != gateRejectionSource || queued[0].GetKind() != inboxKindNotice ||
				!strings.Contains(queued[0].GetContent(), "did not run your tool call (git push --force origin main)") ||
				!strings.HasSuffix(queued[0].GetContent(), tc.text) {
				t.Fatalf("inbox: %+v", queued)
			}
		})
	}
}

// Without the plugin (or with it failing) auto mode refuses — it never runs a command unguarded.
func TestHostAutoWithoutTheGateRefuses(t *testing.T) {
	h := inboxHandler(t, &inboxConvStore{})
	s := hostAutoSession(h, "c1", "pi", piProfileForTest(), true)
	req := permissionOf("call_1", "rm -rf build", "execute", map[string]any{"toolName": "bash"}, `{"command":"rm -rf build"}`)
	res, _ := s.handlePermissionRequest(context.Background(), req)
	if res.Outcome.OptionID != "reject_once" || res.RejectReason() != hostAutoUnavailableText {
		t.Fatalf("no plugin: %+v", res)
	}
	h.autoApproval = &fakeGate{decide: func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("no provider for auto-approval"))
	}}
	res, _ = s.handlePermissionRequest(context.Background(), req)
	if res.Outcome.OptionID != "reject_once" || !strings.HasPrefix(res.RejectReason(), hostAutoUnavailableText) || !strings.Contains(res.RejectReason(), "no provider") {
		t.Fatalf("plugin failing: %+v", res)
	}
}

// The guardrail window on the host's own card: countdown and the gate's reason on the card; the user's click (with a
// note) or the countdown goes back to auto-approval, whose verdict answers the agent.
func TestHostAutoWindowCard(t *testing.T) {
	window := func(wait uint32, action string) func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
		return func(*aav1.DecideToolCallRequest) (*aav1.DecideToolCallResponse, error) {
			return &aav1.DecideToolCallResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_NEEDS_HUMAN, HumanCard: &aav1.HumanCard{
				Reason: "安全护栏：语义护栏判定存在风险。30 秒内可拒绝，超时将自动放行。", WaitSeconds: wait, TimeoutAction: action, Token: "gate-1",
			}, Record: &aav1.GateRecord{Safety: "risky", RiskFactors: []string{"force_flag"}}}, nil
		}
	}
	verdict := func(q *aav1.ResolveHumanCardRequest) *aav1.ResolveHumanCardResponse {
		switch {
		case q.GetTimedOut():
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}
		case q.GetApproved():
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_EXECUTE}
		default:
			return &aav1.ResolveHumanCardResponse{Outcome: aav1.GateOutcome_GATE_OUTCOME_REJECT, ResultText: "[REJECTED] " + q.GetNote()}
		}
	}
	req := permissionOf("toolu_w", "Bash", "execute", map[string]any{"toolName": "Bash"}, `{"command":"git push --force origin main"}`)

	t.Run("user rejects with a note", func(t *testing.T) {
		store := &inboxConvStore{}
		h := inboxHandler(t, store)
		gate := &fakeGate{decide: window(30, "approve"), resolve: verdict}
		h.autoApproval = gate
		s := hostAutoSession(h, "c1", "claude-code", claudeProfileForTest(), true)
		done := make(chan acp.RequestPermissionResult, 1)
		go func() {
			res, _ := s.handlePermissionRequest(context.Background(), req)
			done <- res
		}()
		apID := waitPendingApproval(t, s)
		s.mu.Lock()
		info := s.approvals[apID].payload["approval"].(map[string]any)
		gateReason, timeoutAction, deadline := info["gateReason"], info["timeoutAction"], info["deadlineUnixMs"]
		safety, factors := info["classification"], info["riskFactors"]
		s.mu.Unlock()
		if gateReason == nil || timeoutAction != "approve" || deadline == nil {
			t.Fatalf("card payload: %+v", info)
		}
		if f, _ := factors.([]string); safety != "risky" || len(f) != 1 || f[0] != "force_flag" {
			t.Fatalf("card risk: %+v", info)
		}
		dres, err := h.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
			ConversationId: "c1", ApprovalId: apID, Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT, Note: "别强推",
		}))
		if err != nil || !dres.Msg.GetResolved() || !dres.Msg.GetNoteDelivered() {
			t.Fatalf("decide: %+v %v", dres, err)
		}
		res := <-done
		if res.Outcome.OptionID != "reject_once" || res.RejectReason() != "[REJECTED] 别强推" {
			t.Fatalf("answer: %+v", res)
		}
		_, resolved, _ := gate.snapshot()
		if len(resolved) != 1 || resolved[0].GetToken() != "gate-1" || resolved[0].GetNote() != "别强推" || resolved[0].GetApproved() || resolved[0].GetTimedOut() {
			t.Fatalf("resolve: %+v", resolved)
		}
		if q := store.queuedSnapshot(); len(q) != 0 {
			t.Fatalf("the rejection note went to the inbox as well: %+v", q)
		}
	})

	t.Run("countdown runs out", func(t *testing.T) {
		h := inboxHandler(t, &inboxConvStore{})
		gate := &fakeGate{decide: window(1, "approve"), resolve: verdict}
		h.autoApproval = gate
		s := hostAutoSession(h, "c1", "claude-code", claudeProfileForTest(), true)
		res, _ := s.handlePermissionRequest(context.Background(), req)
		if res.Outcome.OptionID != "allow_once" {
			t.Fatalf("timeout approve: %+v", res)
		}
		_, resolved, _ := gate.snapshot()
		if len(resolved) != 1 || !resolved[0].GetTimedOut() || resolved[0].GetWaitedMs() < 900 {
			t.Fatalf("resolve: %+v", resolved)
		}
	})

	t.Run("the turn is stopped", func(t *testing.T) {
		h := inboxHandler(t, &inboxConvStore{})
		gate := &fakeGate{decide: window(30, "approve"), resolve: verdict}
		h.autoApproval = gate
		s := hostAutoSession(h, "c1", "claude-code", claudeProfileForTest(), true)
		turnCtx, stop := context.WithCancel(context.Background())
		s.activeTurn.promptCtx = turnCtx
		done := make(chan acp.RequestPermissionResult, 1)
		go func() {
			res, _ := s.handlePermissionRequest(context.Background(), req)
			done <- res
		}()
		waitPendingApproval(t, s)
		stop()
		res := <-done
		if res.Outcome.Outcome != "cancelled" {
			t.Fatalf("stopped: %+v", res)
		}
		_, resolved, _ := gate.snapshot()
		if len(resolved) != 1 || !resolved[0].GetCancelled() {
			t.Fatalf("the record is still finished as cancelled: %+v", resolved)
		}
	})
}

func waitPendingApproval(t *testing.T, s *managedACPSession) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for id := range s.approvals {
			s.mu.Unlock()
			return id
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no card appeared")
	return ""
}

// The agent's own auto mode (declared by the adapter for this launch) is left alone: its permission requests go to the
// user as before, and harness is told the call is guarded natively.
func TestNativeAutoModeIsLeftToTheAgent(t *testing.T) {
	h := inboxHandler(t, &inboxConvStore{})
	gate := &fakeGate{decide: execute}
	h.autoApproval = gate
	s := hostAutoSession(h, "c1", "claude-code", claudeProfileForTest(), true)
	s.nativeAutoMode = true
	// The user's card waits on the agent too (its peer going away cancels it).
	peerIn, _ := io.Pipe()
	_, peerOut := io.Pipe()
	s.peer = acp.NewPeer(peerIn, peerOut)
	if s.usesHostAutoMode("auto") || !s.usesNativeAutoMode("auto") || s.turnNeedsGate("auto") {
		t.Fatal("native auto mode taken for the host's")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, _ := s.handlePermissionRequest(ctx, permissionOf("toolu_1", "Bash", "execute", map[string]any{"toolName": "Bash"}, `{"command":"git push --force"}`))
	if res.Outcome.Outcome != "cancelled" {
		t.Fatalf("native auto: the request waits on the user's card (here until ctx ends): %+v", res)
	}
	if decided, _, _ := gate.snapshot(); len(decided) != 0 {
		t.Fatalf("the gate was asked in the agent's own auto mode: %+v", decided)
	}
}

// An agent that lists its own modes (Antigravity: default / accept-edits / plan, maybe auto) is put in the one that
// asks for every command under the host's auto mode, and in its own auto only when the adapter declared it.
func TestHostAutoModeMapsToTheAgentsAskMode(t *testing.T) {
	s := &managedACPSession{advertisedModes: []string{"default", "accept-edits", "auto", "plan"}}
	if wire, skip := s.resolveWireModeID("auto"); skip || wire != "accept-edits" {
		t.Fatalf("host auto → %q (skip %v)", wire, skip)
	}
	s.nativeAutoMode = true
	if wire, _ := s.resolveWireModeID("auto"); wire != "auto" {
		t.Fatalf("native auto → %q", wire)
	}
	// Bridges that list no modes get the Vantaloom mode and map it per track themselves.
	b := &managedACPSession{}
	if wire, skip := b.resolveWireModeID("auto"); skip || wire != "auto" {
		t.Fatalf("bridge → %q (skip %v)", wire, skip)
	}
}

func TestTurnsThatNeedTheGateWarmIt(t *testing.T) {
	s := &managedACPSession{}
	for mode, want := range map[string]bool{"auto": true, "acceptEdits": true, "unrestricted": false, "": false} {
		if got := s.turnNeedsGate(mode); got != want {
			t.Fatalf("turnNeedsGate(%q) = %v", mode, got)
		}
	}
	h := inboxHandler(t, &inboxConvStore{})
	gate := &fakeGate{}
	h.autoApproval = gate
	h.warmGate("c1", "auto")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, warmed := gate.snapshot(); len(warmed) == 1 {
			if warmed[0].GetConversationId() != "c1" || warmed[0].GetModeId() != "auto" {
				t.Fatalf("warm: %+v", warmed[0])
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the gate was not warmed")
}

// A phase set before the call's row exists (the permission request came first) lands on the row when it appears.
func TestToolPhaseSetBeforeTheRowLandsOnIt(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := fakeLiveSession(h, "c-phase", true)
	s.activeTurn.openTools = map[string]*trackedToolEvent{}
	s.activeTurn.roundID = "r1"
	// An agent that cannot reflect (phase 2: every external agent) never turns yellow: the gate goes to the window.
	if res, err := h.MarkToolCallPhase(context.Background(), connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{
		ConversationId: "c-phase", ToolCallId: "item_5", Phase: "reflecting",
	})); err != nil || res.Msg.GetMarked() || len(s.pendingPhases) != 0 {
		t.Fatalf("marked an agent that cannot reflect: %+v %v", res, err)
	}
	// One that can (it advertises the extension and has a live session).
	s.agentCaps = &acp.AgentCapabilities{Meta: map[string]any{acp.AgentMetaDangerReflection: true}}
	s.acpSessionID = "s-phase"
	peerIn, _ := io.Pipe()
	_, peerOut := io.Pipe()
	s.peer = acp.NewPeer(peerIn, peerOut)
	defer func() { s.acpSessionID = "" }()
	if _, err := h.MarkToolCallPhase(context.Background(), connect.NewRequest(&acphostv1.MarkToolCallPhaseRequest{
		ConversationId: "c-phase", ToolCallId: "item_5", Phase: "reflecting",
	})); err != nil {
		t.Fatal(err)
	}
	s.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "tool_call", ToolCallID: "item_5", Title: "git push", ToolKind: "execute", Status: "pending",
		RawInput: json.RawMessage(`{"command":"git push"}`)})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range rec.snapshotEvents("c-phase") {
			if strings.HasSuffix(ev.GetId(), "item_5") {
				if ev.GetToolPhase() != "reflecting" {
					t.Fatalf("row phase %q", ev.GetToolPhase())
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no row")
}
