package service

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

// After a restart, a first message that is one of the agent's commands (a skill, /goal) must still start with the
// command: the history goes to the agent on its own first, and its acknowledgement stays out of the flow.
func TestHandoffNeverGoesInFrontOfAnAgentCommand(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess := fakeLiveSession(h, "c-restarted", true)
	hostIn, agentOut := io.Pipe()
	agentIn, hostOut := io.Pipe()
	sess.peer = acp.NewPeer(hostIn, hostOut)
	agent := acp.NewPeer(agentIn, agentOut)
	var mu sync.Mutex
	var prompts []string
	agent.Handle(acp.MethodSessionPrompt, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		prompts = append(prompts, p.Prompt[0].Text)
		mu.Unlock()
		// A hook asking for the inbox during that exchange gets nothing (its answer would not be shown).
		takeRaw, _ := json.Marshal(acp.InboxTakeParams{SessionID: "s", Moment: "end"})
		if took, err := sess.handleInboxTake(context.Background(), takeRaw); err != nil || took.(acp.InboxTakeResult).Count != 0 {
			t.Errorf("inbox taken while the history is handed over: %+v, %v", took, err)
		}
		// The agent's acknowledgement streams while the history is handed over.
		sess.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "OK"}})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})
	go func() { _ = sess.peer.Serve(ctx) }()
	go func() { _ = agent.Serve(ctx) }()
	sess.recordAgentCommands([]acp.AvailableCommand{{Name: "review", Description: "a skill"}})

	sess.pendingHandoffPreamble = "<conversation_handoff>\n### Turn 1\n- User: remember LIME\n</conversation_handoff>"
	got, err := sess.withHandoff(ctx, "/review src/ for bugs")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/review src/ for bugs" {
		t.Fatalf("the command must stay first and untouched, got %q", got)
	}
	mu.Lock()
	if len(prompts) != 1 || !strings.HasPrefix(prompts[0], "<conversation_handoff>") || !strings.Contains(prompts[0], handoffAckPrompt) {
		t.Fatalf("history not handed over on its own first: %q", prompts)
	}
	mu.Unlock()
	if sess.activeTurn.replyBuf.Len() != 0 || sess.activeTurn.hadAnyReply {
		t.Fatalf("the acknowledgement leaked into the turn: %q", sess.activeTurn.replyBuf.String())
	}
	if sess.takePendingHandoffPreamble() != "" {
		t.Fatal("the history is handed over once")
	}

	// An ordinary first message (or "/something" the agent does not know) gets the history in front, in one prompt.
	sess.pendingHandoffPreamble = "<conversation_handoff>\nX\n</conversation_handoff>"
	got, err = sess.withHandoff(ctx, "/usr/bin is missing, why?")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "<conversation_handoff>") || !strings.HasSuffix(got, "/usr/bin is missing, why?") {
		t.Fatalf("plain message = %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 1 {
		t.Fatalf("no extra prompt for a plain message: %d", len(prompts))
	}
}
