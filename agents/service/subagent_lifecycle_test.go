package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentprocessesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1"
)

// fakeProcs reports background commands per conversation.
type fakeProcs struct{ running map[string]bool }

func (f fakeProcs) ListAgentProcesses(_ context.Context, req *connect.Request[agentprocessesv1.ListAgentProcessesRequest]) (*connect.Response[agentprocessesv1.ListAgentProcessesResponse], error) {
	out := &agentprocessesv1.ListAgentProcessesResponse{}
	if f.running[req.Msg.GetConversationId()] {
		out.Processes = append(out.Processes, &agentprocessesv1.AgentProcess{ShellId: "sh-1", Command: "npm test", Purpose: "跑测试", Background: true, Running: true})
	}
	return connect.NewResponse(out), nil
}

func (fakeProcs) ReadAgentProcessOutput(context.Context, *connect.Request[agentprocessesv1.ReadAgentProcessOutputRequest]) (*connect.Response[agentprocessesv1.ReadAgentProcessOutputResponse], error) {
	return nil, errors.New("unused")
}

func (f fakeProcs) KillAgentProcess(_ context.Context, req *connect.Request[agentprocessesv1.KillAgentProcessRequest]) (*connect.Response[agentprocessesv1.KillAgentProcessResponse], error) {
	delete(f.running, req.Msg.GetConversationId())
	return connect.NewResponse(&agentprocessesv1.KillAgentProcessResponse{}), nil
}

func newLifecycleHandler(running map[string]bool) *Handler {
	return &Handler{inbox: newInboxState(), sessions: map[string]*managedACPSession{}, procClient: fakeProcs{running: running}}
}

func foreground(h *Handler, child string) *subagentRec {
	rec := &subagentRec{childID: child, parentID: "parent", name: "查日志", status: subagentRunning, waiter: make(chan subagentOutcome, 1)}
	h.subagents.put(rec)
	return rec
}

func received(t *testing.T, waiter chan subagentOutcome) subagentOutcome {
	t.Helper()
	select {
	case out := <-waiter:
		return out
	case <-time.After(time.Second):
		t.Fatal("the waiting caller got nothing")
	}
	return subagentOutcome{}
}

func TestSubagentTurnEndJudgement(t *testing.T) {
	h := newLifecycleHandler(nil)

	// Y1: finish_subagent → finished with its result.
	rec := foreground(h, "c1")
	w := rec.waiter
	rec.finishCalled, rec.finishResult = true, "3 files changed"
	h.subagentTurnEnded("c1", nil, false, "ignored last reply")
	if out := received(t, w); out.status != subagentFinished || out.report != "3 files changed" || out.note != "" {
		t.Fatalf("finish = %+v", out)
	}

	// Y1 fallback: no finish, nothing to wait for → finished with the last reply and a note.
	rec = foreground(h, "c2")
	w = rec.waiter
	h.subagentTurnEnded("c2", nil, false, "the answer is 42")
	if out := received(t, w); out.status != subagentFinished || out.report != "the answer is 42" || !strings.Contains(out.note, "finish_subagent") {
		t.Fatalf("fallback = %+v", out)
	}

	// Y4 / U10: the user stopped it.
	rec = foreground(h, "c3")
	w = rec.waiter
	h.subagentTurnEnded("c3", nil, true, "half done")
	if out := received(t, w); out.status != subagentStopped || !strings.Contains(out.note, "user") {
		t.Fatalf("stop = %+v", out)
	}

	// Y3: an error ends it as failed.
	rec = foreground(h, "c4")
	w = rec.waiter
	h.subagentTurnEnded("c4", errors.New("429 rate limited"), false, "")
	if out := received(t, w); out.status != subagentFailed || !strings.Contains(out.note, "429") {
		t.Fatalf("error = %+v", out)
	}
}

func TestSubagentWaitsForItsBackgroundCommand(t *testing.T) {
	h := newLifecycleHandler(map[string]bool{"c5": true})
	rec := foreground(h, "c5")
	h.subagentTurnEnded("c5", nil, false, "started the tests, waiting")
	if rec.status != subagentWaiting {
		t.Fatalf("status = %s", rec.status)
	}
	select {
	case out := <-rec.waiter:
		t.Fatalf("a waiting sub-agent must not answer its caller yet, got %+v", out)
	default:
	}
	h.watchdog.mu.Lock()
	armed := h.watchdog.watch["c5"] != nil && h.watchdog.watch["c5"].timer != nil
	h.watchdog.mu.Unlock()
	if !armed {
		t.Fatal("a waiting sub-agent is watched")
	}
	// The command exits and wakes it: running again, the wait is over.
	h.subagentTurnStarted("c5")
	if rec.status != subagentRunning {
		t.Fatalf("status after wake = %s", rec.status)
	}
	h.watchdog.mu.Lock()
	stillArmed := h.watchdog.watch["c5"].timer != nil
	h.watchdog.mu.Unlock()
	if stillArmed {
		t.Fatal("a turn start disarms the watchdog")
	}
}

func TestFinishThenInboxContinuesIsAResume(t *testing.T) {
	h := newLifecycleHandler(nil)
	rec := foreground(h, "c6")
	w := rec.waiter
	rec.finishCalled, rec.finishResult = true, "done"
	h.subagentTurnContinues("c6")
	if out := received(t, w); out.status != subagentFinished || out.report != "done" {
		t.Fatalf("report = %+v", out)
	}
	if rec.status != subagentRunning || rec.finishCalled {
		t.Fatalf("after a resume: status %s finishCalled %v", rec.status, rec.finishCalled)
	}
}

func TestWatchdogNudgesAtMostThreeTimesPerStretch(t *testing.T) {
	testWatchdogLimit = 20 * time.Millisecond
	defer func() { testWatchdogLimit = 0 }()
	h := newLifecycleHandler(map[string]bool{"c7": true})
	foreground(h, "c7")
	nudges := func() int {
		h.watchdog.mu.Lock()
		defer h.watchdog.mu.Unlock()
		return h.watchdog.watch["c7"].nudges
	}
	for i := 1; i <= 4; i++ {
		h.subagentTurnEnded("c7", nil, false, "")
		time.Sleep(60 * time.Millisecond)
		want := min(i, watchdogMaxNudges)
		if got := nudges(); got != want {
			t.Fatalf("after wait %d: nudges = %d, want %d", i, got, want)
		}
	}
	// expect_wait lengthens the next stretch.
	h.expectWait("c7", "long build", time.Hour)
	h.watchdog.mu.Lock()
	h.watchdog.watch["c7"].nudged = false // a real event woke it: a fresh stretch
	h.watchdog.mu.Unlock()
	h.subagentTurnEnded("c7", nil, false, "")
	time.Sleep(60 * time.Millisecond)
	if got := nudges(); got != 0 {
		t.Fatalf("an expected wait must not be nudged early, nudges = %d", got)
	}
	h.disarmWatchdog("c7")
}

func TestSubagentNotificationText(t *testing.T) {
	txt := subagentNotification("查日志", subagentOutcome{status: subagentFailed, report: "partial", note: "Error: boom"})
	for _, want := range []string{"<name>查日志</name>", "<status>failed</status>", "partial", "Error: boom", "send_message"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("notification lacks %q:\n%s", want, txt)
		}
	}
}

func TestCallerWaitingOnBackgroundSubagentsIsWatched(t *testing.T) {
	h := newLifecycleHandler(nil)
	h.subagents.put(&subagentRec{childID: "bg", parentID: "p", name: "后台审查", status: subagentRunning})
	h.callerTurnEnded("p")
	h.watchdog.mu.Lock()
	armed := h.watchdog.watch["p"] != nil && h.watchdog.watch["p"].timer != nil
	h.watchdog.mu.Unlock()
	if !armed {
		t.Fatal("a caller that only waits for a background sub-agent is watched")
	}
	h.disarmWatchdog("p")
	// A top-level conversation with nothing dispatched is not watched (a dev server running on is normal).
	h.callerTurnEnded("lonely")
	h.watchdog.mu.Lock()
	_, watched := h.watchdog.watch["lonely"]
	h.watchdog.mu.Unlock()
	if watched {
		t.Fatal("not watched")
	}
}

// The user stops the caller while it waits for a foreground sub-agent that itself waits for its background command
// (Claude Code: Esc stops the foreground Task, its shells die with it; background sub-agents keep running).
func TestStoppingTheCallerStopsOnlyItsForegroundSubagents(t *testing.T) {
	procs := map[string]bool{"fg": true, "bg": true}
	h := newLifecycleHandler(procs)
	fg := &subagentRec{childID: "fg", parentID: "p", name: "前台", status: subagentWaiting, waiter: make(chan subagentOutcome, 1)}
	bg := &subagentRec{childID: "bg", parentID: "p", name: "后台", status: subagentRunning}
	h.subagents.put(fg)
	h.subagents.put(bg)
	w := fg.waiter
	h.callerTurnCancelled("p")
	out := received(t, w)
	if out.status != subagentStopped || !strings.Contains(out.note, "caller was stopped") || !strings.Contains(out.note, "background commands were stopped") {
		t.Fatalf("foreground outcome = %+v", out)
	}
	if procs["fg"] {
		t.Fatal("the foreground sub-agent's background command must be killed")
	}
	if bg.status != subagentRunning || !procs["bg"] {
		t.Fatalf("a background sub-agent keeps running: status %s, command running %v", bg.status, procs["bg"])
	}
	// The killed command's exit must not wake the stopped sub-agent (it would run on and report to its caller).
	if delivery, err := h.dispatchIdleInbox("fg", []string{"exit-note"}, wakesAfterUserStop("process")); err != nil || delivery != "held" {
		t.Fatalf("a command exit after the stop = %q, %v; want held", delivery, err)
	}
	// A turn end arriving after the stop is not judged again.
	h.subagentTurnEnded("fg", nil, true, "")
	select {
	case again := <-w:
		t.Fatalf("judged twice: %+v", again)
	default:
	}
}

func TestDeletingASubagentReportsItStopped(t *testing.T) {
	h := newLifecycleHandler(nil)
	rec := foreground(h, "del")
	w := rec.waiter
	h.subagentConversationClosing("del")
	if out := received(t, w); out.status != subagentStopped || !strings.Contains(out.note, "deleted") {
		t.Fatalf("outcome = %+v", out)
	}
}

// After a user stop, only news from the agent's own sub-agents wakes it; mail from another session waits until the
// user writes there (L18 S5) — found in browser acceptance, where cross-session mail woke a stopped session.
func TestOnlySubagentNewsOverridesAUserStop(t *testing.T) {
	for source, want := range map[string]bool{
		"subagent-report": true, "subagent-mail": true,
		"agent-mail": false, "background-process": false, "watchdog": false, "": false,
	} {
		if got := wakesAfterUserStop(source); got != want {
			t.Fatalf("wakesAfterUserStop(%q) = %v, want %v", source, got, want)
		}
	}
}
