package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

func commandSession(h *Handler) *managedACPSession {
	s := &managedACPSession{host: h, conversationID: "c1", runtimeID: "claude-code", baseRuntimeID: "claude-code"}
	s.agentCommands = []acp.AvailableCommand{{Name: "review", Description: "Review the changes"}}
	s.hasAgentCommands = true
	return s
}

// G2: which texts are commands — the agent's own, Vantaloom's /plan and /compact; anything else is plain text.
func TestInboxCommandName(t *testing.T) {
	s := commandSession(nil)
	for text, want := range map[string]string{
		"/review the last commit": "review",
		"  /plan build a cache":   "plan",
		"/compact keep the API":   "compact",
		"/unknown thing":          "",
		"please /review":          "",
		"/":                       "",
		"plain text":              "",
	} {
		if got := s.inboxCommandName(text); got != want {
			t.Fatalf("%q: got %q want %q", text, got, want)
		}
	}
}

// G2: mid-turn, interjections sent before a command go to the agent as usual and the command stays; once the command
// is first, the turn is cut and the command is then started as the next message on its own.
func TestCommandTypedWhileWorkingCutsTheTurnThenRuns(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-text", Kind: inboxKindInterjection, Content: "also fix A"},
		{Id: "q-cmd", Kind: inboxKindInterjection, Content: "/review the last commit"},
	}}
	h := inboxHandler(t, store)
	s := commandSession(h)
	s.activeTurn = &turnState{seq: 1, roundID: "r1", runID: "run-1", openTools: map[string]*trackedToolEvent{}}

	raw, _ := json.Marshal(acp.InboxTakeParams{})
	res, err := s.handleInboxTake(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(acp.InboxTakeResult); !strings.Contains(got.Text, "also fix A") || strings.Contains(got.Text, "/review") {
		t.Fatalf("first step hands over the text before the command only: %+v", got)
	}
	if q := store.queuedSnapshot(); len(q) != 1 || q[0].GetId() != "q-cmd" {
		t.Fatalf("the command stays in the inbox: %v", q)
	}

	res, err = s.handleInboxTake(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(acp.InboxTakeResult); got.Text != "" || got.Count != 0 {
		t.Fatalf("a command is never handed to the running turn: %+v", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if slices.ContainsFunc(store.takeLog(), func(take []string) bool { return slices.Equal(take, []string{"q-cmd"}) }) {
			return // the cut turn settled and the command was handed over on its own
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the command was not started after the cut; takes = %v", store.takeLog())
}

// G2 for an agent that reads no interjections mid-turn: at the end of the turn, what came before the command goes
// as one turn, and the command runs on its own after it.
func TestCommandSplitsTheHandOverAfterATurn(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-text", Kind: inboxKindInterjection, Content: "also fix A"},
		{Id: "q-cmd", Kind: inboxKindInterjection, Content: "/review"},
		{Id: "q-after", Kind: inboxKindInterjection, Content: "and B"},
	}}
	h := inboxHandler(t, store)
	s := commandSession(h)
	h.sessMu.Lock()
	h.sessions["c1"] = s
	h.sessMu.Unlock()
	t.Cleanup(func() { // a bare test session: not for Handler.Close to tear down
		h.sessMu.Lock()
		delete(h.sessions, "c1")
		h.sessMu.Unlock()
	})

	h.afterTurnSettled("c1", nil)
	takes := store.takeLog()
	if len(takes) == 0 || !slices.Equal(takes[0], []string{"q-text"}) {
		t.Fatalf("only what came before the command goes first: %v", takes)
	}
	h.afterTurnSettled("c1", nil)
	takes = store.takeLog()
	if !slices.Equal(takes[len(takes)-1], []string{"q-cmd"}) {
		t.Fatalf("then the command on its own: %v", takes)
	}
}

// G2: a /compact taken from the inbox becomes the compaction round's user message, so taking it records no row of
// its own (the flow showed the command twice).
func TestInboxCompactIsTakenWithoutARowOfItsOwn(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-compact", Kind: inboxKindInterjection, Content: "/compact"},
	}}
	h := inboxHandler(t, store)
	if !h.takeCompactCommand("c1", "q-compact") {
		t.Fatal("not taken")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.takes) != 1 || !slices.Equal(store.takes[0], []string{"q-compact"}) || store.recorded[0] {
		t.Fatalf("takes %v recorded %v", store.takes, store.recorded)
	}
}
