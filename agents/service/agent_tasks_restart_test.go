package service

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

// R11 (ledger L3 G3): Vantaloom ending an agent's process on purpose takes its own background tasks down; the
// conversation is told with its next turn (held in the inbox, no turn starts). An agent with nothing running, or one
// that does not know the method, is restarted without a note.
func TestARestartReportsTheAgentsStoppedBackgroundTasks(t *testing.T) {
	store := &inboxConvStore{}
	h := inboxHandler(t, store)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connect := func(convID string, tasks []acp.AgentTaskInfo, knowsMethod bool) *managedACPSession {
		sess := fakeLiveSession(h, convID, false)
		sess.acpSessionID = "s-" + convID
		hostIn, agentOut := io.Pipe()
		agentIn, hostOut := io.Pipe()
		sess.peer = acp.NewPeer(hostIn, hostOut)
		agent := acp.NewPeer(agentIn, agentOut)
		if knowsMethod {
			agent.Handle(acp.MethodVantaloomTasksList, func(_ context.Context, _ json.RawMessage) (any, error) {
				return acp.AgentTasksListResult{Tasks: tasks}, nil
			})
		}
		go func() { _ = sess.peer.Serve(ctx) }()
		go func() { _ = agent.Serve(ctx) }()
		return sess
	}
	queued := func() []string {
		store.mu.Lock()
		defer store.mu.Unlock()
		var out []string
		for _, q := range store.queued {
			out = append(out, q.GetContent())
		}
		return out
	}

	h.closeForRestart(connect("c-bg", []acp.AgentTaskInfo{
		{ID: "b1", Command: "npm run dev", Purpose: "dev server", Running: true},
		{ID: "b2", Command: "ping -n 3 127.0.0.1", Running: false, Status: "completed"},
	}, true), restartForLaunch)
	got := queued()
	if len(got) != 1 || !strings.Contains(got[0], "b1 `npm run dev` (dev server)") || strings.Contains(got[0], "b2") ||
		!strings.Contains(got[0], restartForLaunch) {
		t.Fatalf("the held note must name the running task only: %q", got)
	}
	if took := store.takeLog(); len(took) != 0 {
		t.Fatalf("the note waits for the next turn, nothing is taken now: %v", took)
	}

	h.closeForRestart(connect("c-idle", []acp.AgentTaskInfo{{ID: "b3", Command: "done", Running: false}}, true), restartForTools)
	h.closeForRestart(connect("c-plain", nil, false), restartForConfig)
	if got := queued(); len(got) != 1 {
		t.Fatalf("nothing running / no such method: no note, queued = %q", got)
	}
}
