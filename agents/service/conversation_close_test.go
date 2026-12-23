package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// fakeCommand is a command the agent started through the terminal plugin (vantaloom_exec).
type fakeCommand struct {
	conv, shell, command, purpose string
	background                    bool
	running                       bool
	stubborn                      bool // a kill does not end it
	exitAfterLists                int  // once killed, it is still exiting for this many more listings
	killed                        bool
}

// fakeCommands is the terminal plugin's AgentProcessService over a set of commands.
type fakeCommands struct {
	mu    sync.Mutex
	procs []*fakeCommand
}

func (f *fakeCommands) ListAgentProcesses(_ context.Context, req *connect.Request[agentprocessesv1.ListAgentProcessesRequest]) (*connect.Response[agentprocessesv1.ListAgentProcessesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &agentprocessesv1.ListAgentProcessesResponse{}
	for _, p := range f.procs {
		if p.conv != req.Msg.GetConversationId() {
			continue
		}
		if p.killed && p.running && !p.stubborn {
			if p.exitAfterLists > 0 {
				p.exitAfterLists--
			} else {
				p.running = false
			}
		}
		out.Processes = append(out.Processes, &agentprocessesv1.AgentProcess{
			ShellId: p.shell, Command: p.command, Purpose: p.purpose, Background: p.background, Running: p.running, Killed: p.killed,
		})
	}
	return connect.NewResponse(out), nil
}

func (*fakeCommands) ReadAgentProcessOutput(context.Context, *connect.Request[agentprocessesv1.ReadAgentProcessOutputRequest]) (*connect.Response[agentprocessesv1.ReadAgentProcessOutputResponse], error) {
	return nil, errors.New("unused")
}

func (f *fakeCommands) KillAgentProcess(_ context.Context, req *connect.Request[agentprocessesv1.KillAgentProcessRequest]) (*connect.Response[agentprocessesv1.KillAgentProcessResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.procs {
		if p.conv == req.Msg.GetConversationId() && p.shell == req.Msg.GetShellId() {
			p.killed = true
			return connect.NewResponse(&agentprocessesv1.KillAgentProcessResponse{}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, harness.ErrUnknownShell)
}

func (f *fakeCommands) state(shell string) (running, killed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.procs {
		if p.shell == shell {
			return p.running, p.killed
		}
	}
	return false, false
}

func newCloseHandler(cmds *fakeCommands) *Handler {
	return &Handler{
		inbox:         newInboxState(),
		sessions:      map[string]*managedACPSession{},
		launchCancels: map[string]*inflightLaunch{},
		convRoots:     map[string][]string{},
		procSup:       harness.NewProcessSupervisor(),
		procClient:    cmds,
	}
}

func closeConv(h *Handler, convID string) (*connect.Response[acphostv1.CloseSessionResponse], error) {
	return h.CloseSession(context.Background(), connect.NewRequest(&acphostv1.CloseSessionRequest{ConversationId: convID}))
}

// Deleting stops the conversation's foreground and background commands and returns only once they have exited;
// another conversation's commands are left alone.
func TestCloseSessionStopsEveryCommandAndWaits(t *testing.T) {
	cmds := &fakeCommands{procs: []*fakeCommand{
		{conv: "c", shell: "sh-1", command: "npm test", running: true, exitAfterLists: 2},
		{conv: "c", shell: "sh-2", command: "ping -n 120 127.0.0.1", purpose: "等一会", background: true, running: true, exitAfterLists: 1},
		{conv: "other", shell: "sh-3", command: "npm run dev", background: true, running: true},
	}}
	h := newCloseHandler(cmds)

	if _, err := closeConv(h, "c"); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	for _, shell := range []string{"sh-1", "sh-2"} {
		if running, killed := cmds.state(shell); running || !killed {
			t.Fatalf("%s: running=%v killed=%v when CloseSession returned; want it killed and exited", shell, running, killed)
		}
	}
	if running, killed := cmds.state("sh-3"); !running || killed {
		t.Fatalf("another conversation's command was touched: running=%v killed=%v", running, killed)
	}
}

// A command that does not stop within the bound fails the close and is named: the folders must not be deleted.
func TestCloseSessionNamesCommandsThatDoNotStop(t *testing.T) {
	prevTimeout, prevPoll := closeTimeout, closePollInterval
	closeTimeout, closePollInterval = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { closeTimeout, closePollInterval = prevTimeout, prevPoll })

	cmds := &fakeCommands{procs: []*fakeCommand{
		{conv: "c", shell: "sh-7", command: "npm run dev", purpose: "开发服务器", background: true, running: true, stubborn: true},
		{conv: "c", shell: "sh-8", command: "go test ./...", running: true},
	}}
	h := newCloseHandler(cmds)

	_, err := closeConv(h, "c")
	if err == nil {
		t.Fatal("CloseSession succeeded while a command was still running")
	}
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("code = %v, want failed_precondition (%v)", connect.CodeOf(err), err)
	}
	for _, want := range []string{"sh-7", "npm run dev", "开发服务器", "still running"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "sh-8") {
		t.Fatalf("error names a command that did stop: %v", err)
	}
}

// After the close nothing wakes the conversation: wakes are dropped (not even kept in its inbox) and the host starts
// no turn there by itself; the user writing there opens it again.
func TestNoWakeReachesAClosedConversation(t *testing.T) {
	h := newCloseHandler(&fakeCommands{})
	if _, err := closeConv(h, "c"); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}

	for _, hold := range []bool{false, true} {
		_, err := h.WakeConversation(context.Background(), connect.NewRequest(&acphostv1.WakeConversationRequest{
			ConversationId: "c", Source: "background-process", SourceLabel: "后台命令 ping", Text: "Background command sh-2 exited", Hold: hold,
		}))
		if !errors.Is(err, errConversationClosed) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("wake (hold=%v) of a closed conversation: %v; want it dropped", hold, err)
		}
	}
	if err := h.startTurnFromInbox("c", []string{"q-1"}); !errors.Is(err, errConversationClosed) {
		t.Fatalf("inbox turn in a closed conversation: %v", err)
	}
	_, err := h.StartTurn(hostStartedTurn(context.Background()), connect.NewRequest(&acphostv1.StartTurnRequest{ConversationId: "c", PromptText: "wake up"}))
	if !errors.Is(err, errConversationClosed) {
		t.Fatalf("host-started turn in a closed conversation: %v", err)
	}
	if !h.conversationClosed("c") || h.conversationClosed("other") {
		t.Fatal("closed marks wrong")
	}
}

// A sub-agent's commands may run in its caller's scratchpad: deleting the caller closes the sub-agent first (its
// commands stopped and exited, nothing wakes it), and the workbench's later delete of the child still works.
func TestDeletingTheCallerStopsItsSubagentsCommands(t *testing.T) {
	cmds := &fakeCommands{procs: []*fakeCommand{
		{conv: "child", shell: "sh-9", command: "npm run build", background: true, running: true, exitAfterLists: 1},
	}}
	h := newCloseHandler(cmds)
	rec := &subagentRec{childID: "child", parentID: "parent", name: "构建", status: subagentRunning}
	h.subagents.put(rec)

	if _, err := closeConv(h, "parent"); err != nil {
		t.Fatalf("CloseSession(parent): %v", err)
	}
	if running, killed := cmds.state("sh-9"); running || !killed {
		t.Fatalf("sub-agent's command: running=%v killed=%v; want killed and exited", running, killed)
	}
	if rec.status != subagentStopped {
		t.Fatalf("sub-agent status = %q, want stopped", rec.status)
	}
	if !h.conversationClosed("child") {
		t.Fatal("the sub-agent's conversation can still be woken")
	}
	// The workbench deletes the child after the caller's close.
	if res, err := closeConv(h, "child"); err != nil || res.Msg.GetClosed() {
		t.Fatalf("CloseSession(child) after the caller's: closed=%v err=%v", res.Msg.GetClosed(), err)
	}
}

// TestHelperHoldingAgent is an ACP agent whose turn starts a command in its working directory (a grandchild holding
// that folder, like a Bash tool call), then asks for approval and waits for the answer. A prompt without "hold" just
// ends the turn.
func TestHelperHoldingAgent(t *testing.T) {
	switch os.Getenv("VTL_TEST_HOLDING_AGENT") {
	case "command":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "agent":
	default:
		return
	}
	peer := acp.NewPeer(os.Stdin, os.Stdout)
	var mu sync.Mutex
	var cwd string
	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		return acp.InitializeResult{
			ProtocolVersion: acp.V1ProtocolVersion(),
			AgentInfo:       acp.PeerInfo{Name: "holding", Version: "1.0.0"},
			AgentCapabilities: &acp.AgentCapabilities{
				SessionCapabilities: map[string]any{"close": map[string]any{}},
			},
		}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionNewParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		cwd = p.Cwd
		mu.Unlock()
		return acp.SessionNewResult{SessionID: "sess-holding"}, nil
	})
	peer.Handle(acp.MethodSessionClose, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(reqCtx context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		var text strings.Builder
		for _, b := range p.Prompt {
			text.WriteString(b.Text)
		}
		if !strings.Contains(text.String(), "hold") {
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")}})
			return acp.SessionPromptResult{StopReason: "end_turn"}, nil
		}
		mu.Lock()
		dir := cwd
		mu.Unlock()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldingAgent$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "VTL_TEST_HOLDING_AGENT=command")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		_ = os.WriteFile(os.Getenv("VTL_TEST_HOLDING_PID_FILE"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		var res acp.RequestPermissionResult
		_ = peer.Call(reqCtx, acp.MethodSessionRequestPermission, acp.RequestPermissionParams{
			SessionID: p.SessionID,
			ToolCall:  acp.PermissionToolCall{ToolCallID: "hold_1", Title: "Run the build", Kind: "execute"},
			Options:   []acp.PermissionOption{{OptionID: "allow", Kind: "allow_once"}, {OptionID: "reject", Kind: "reject_once"}},
		}, &res)
		<-reqCtx.Done()
		return nil, reqCtx.Err()
	})
	_ = peer.Serve(context.Background())
	os.Exit(0)
}

// Deleting a conversation while its turn waits on an approval and a command it started holds its folder: the close
// ends the approval card, the agent's whole process tree is gone when it returns (the folder can be removed at once),
// and afterwards nothing wakes it — until the user writes there again.
func TestDeletingARunningConversationEndsTurnApprovalAndProcessTree(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	cmds := &fakeCommands{procs: []*fakeCommand{
		{conv: "conv-del", shell: "sh-1", command: "ping -n 120 127.0.0.1", background: true, running: true},
	}}
	h.procClient = cmds

	ctx := agentTestContext(t)
	ws := filepath.Join(t.TempDir(), "scratchpad")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "command.pid")
	agent := &acphostv1.CustomRuntimeCommand{
		Path: os.Args[0],
		Args: []string{"-test.run=^TestHelperHoldingAgent$"},
		Env:  map[string]string{"VTL_TEST_HOLDING_AGENT": "agent", "VTL_TEST_HOLDING_PID_FILE": pidFile},
	}
	if _, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "conv-del", RoundId: "r-1", RuntimeId: "claude-code", PromptText: "hold the folder",
		WorkspaceRoots: []string{ws}, CustomCommand: agent,
	})); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	approvalID := ""
	for deadline := time.Now().Add(time.Minute); approvalID == "" && time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, e := range rec.snapshotEvents("conv-del") {
			if e.Kind == "approval" && e.Status == "pending" {
				approvalID = e.GetId()
			}
		}
	}
	if approvalID == "" {
		t.Fatal("the turn never asked for approval")
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the agent's command did not start: %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))

	res, err := closeConv(h, "conv-del")
	if err != nil || !res.Msg.GetClosed() {
		t.Fatalf("CloseSession: closed=%v err=%v", res.Msg.GetClosed(), err)
	}
	if isPIDAliveTest(pid) {
		t.Fatalf("the agent's command (pid %d) still runs after CloseSession returned", pid)
	}
	if err := os.RemoveAll(ws); err != nil {
		t.Fatalf("the conversation's folder cannot be removed right after CloseSession: %v", err)
	}
	if running, killed := cmds.state("sh-1"); running || !killed {
		t.Fatalf("terminal command: running=%v killed=%v", running, killed)
	}
	for _, e := range rec.snapshotEvents("conv-del") {
		if e.GetId() == approvalID && e.Status != "failed" {
			t.Fatalf("approval card status %q after the close, want failed", e.Status)
		}
	}
	if _, err := h.WakeConversation(ctx, connect.NewRequest(&acphostv1.WakeConversationRequest{
		ConversationId: "conv-del", Source: "background-process", Text: "Background command sh-1 was stopped",
	})); !errors.Is(err, errConversationClosed) {
		t.Fatalf("wake after the close: %v; want it dropped", err)
	}

	// The delete failed and the user goes on there: their turn opens the conversation again.
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "conv-del", RoundId: "r-2", RuntimeId: "claude-code", PromptText: "hello again",
		WorkspaceRoots: []string{ws}, CustomCommand: agent, WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("the user's turn after a failed delete: %v", err)
	}
	if h.conversationClosed("conv-del") {
		t.Fatal("the user's turn did not open the conversation again")
	}
}

// An agent that cannot be launched fails the turn as a failure, recorded in the conversation — not as a stop the user
// made, which leaves nothing behind once the page reloads (the check used to run after the launch context was
// cancelled on every path, so every launch error looked like a stop).
func TestFailedLaunchIsRecordedNotTakenForAStop(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	_, err := h.StartTurn(agentTestContext(t), connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "conv-nolaunch", RoundId: "r-1", RuntimeId: "claude-code", PromptText: "hi",
		CustomCommand: &acphostv1.CustomRuntimeCommand{Path: filepath.Join(t.TempDir(), "no-such-agent.exe")},
	}))
	if err == nil {
		t.Fatal("a launch that cannot start succeeded")
	}
	if code := connect.CodeOf(err); code == connect.CodeCanceled {
		t.Fatalf("a failed launch reported as a stop: %v", err)
	}
	var recorded bool
	for _, e := range rec.snapshotEvents("conv-nolaunch") {
		if strings.HasPrefix(e.GetId(), "err-launch-") {
			recorded = true
		}
	}
	if !recorded {
		t.Fatalf("the launch error is not in the conversation: %+v", rec.snapshotEvents("conv-nolaunch"))
	}
}

// A turn's error carries what the agent wrote to stderr during that turn — not the lines of turns long past, which
// read as the cause of an unrelated failure.
func TestTurnErrorCarriesOnlyThatTurnsStderr(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := agentTestContext(t)
	ws := t.TempDir()
	start := func(round, text string) {
		t.Helper()
		_, _ = h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: "conv-stderr", RoundId: round, RuntimeId: "claude-code", PromptText: text,
			WorkspaceRoots: []string{ws}, CustomCommand: helperCommand("stderr_per_turn"), WaitUntilComplete: true,
		}))
	}
	start("r-1", "first")
	start("r-2", "second")

	var detail string
	for deadline := time.Now().Add(30 * time.Second); detail == "" && time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, e := range rec.snapshotEvents("conv-stderr") {
			if e.Kind == "error" && strings.Contains(e.GetDetail(), "upstream broke") {
				detail = e.GetDetail()
			}
		}
	}
	if detail == "" {
		t.Fatalf("no error for the second turn: %+v", rec.snapshotEvents("conv-stderr"))
	}
	if !strings.Contains(detail, "stderr-during-turn-two") || strings.Contains(detail, "stderr-during-turn-one") {
		t.Fatalf("the error should carry only the second turn's stderr:\n%s", detail)
	}
}

// A deleted agent's remembered slash commands go with it; at start the lists of agents deleted earlier are dropped,
// while the adapters' own lists stay.
func TestDeletedAgentsForgetTheirCommands(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	if _, _, err := h.overridesStore.Update(0, func(cur persistedOverridesState) (persistedOverridesState, error) {
		next := map[string]persistedRuntimeOverride{}
		maps.Copy(next, cur.Overrides)
		next["pi--live"] = persistedRuntimeOverride{}
		next["pi--doomed"] = persistedRuntimeOverride{}
		return persistedOverridesState{Overrides: next}, nil
	}); err != nil {
		t.Fatal(err)
	}
	cmds := []acp.AvailableCommand{{Name: "compact"}}
	if _, _, err := h.commandsStore.Update(0, func(persistedAgentCommandsState) (persistedAgentCommandsState, error) {
		return persistedAgentCommandsState{CommandsByRuntime: map[string][]acp.AvailableCommand{
			"pi": cmds, "pi--live": cmds, "pi--doomed": cmds, "pi--deleted-long-ago": cmds,
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.DeleteRuntimeOverride(context.Background(), connect.NewRequest(&acphostv1.DeleteRuntimeOverrideRequest{RuntimeId: "pi--doomed"})); err != nil {
		t.Fatal(err)
	}
	st, _ := h.commandsStore.Get()
	if _, ok := st.CommandsByRuntime["pi--doomed"]; ok {
		t.Fatal("the deleted agent's commands are still remembered")
	}

	h.forgetDeletedAgentsCommands()
	st, _ = h.commandsStore.Get()
	got := slices.Sorted(maps.Keys(st.CommandsByRuntime))
	if !slices.Equal(got, []string{"pi", "pi--live"}) {
		t.Fatalf("remembered lists after the start sweep: %v", got)
	}
}
