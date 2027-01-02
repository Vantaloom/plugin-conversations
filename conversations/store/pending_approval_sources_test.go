package store

import (
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// R9: acp-host (agent approvals and questions) and harness (Vantaloom tool approvals) each own a share of the
// sidebar's "needs you" flag; one of them settling must not clear the other's.
func TestPendingApprovalIsAnyOfItsSources(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c-1", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	set := func(source string, pending bool) bool {
		t.Helper()
		it, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
			ConversationId:        "c-1",
			PendingApproval:       &pending,
			PendingApprovalSource: &source,
		})
		if err != nil {
			t.Fatal(err)
		}
		return it.GetPendingApproval()
	}
	if !set("harness", true) {
		t.Fatal("harness waiting: flag on")
	}
	if !set("acp-host", true) {
		t.Fatal("both waiting: flag on")
	}
	if !set("acp-host", false) {
		t.Fatal("acp-host's question answered while harness still waits: flag must stay on")
	}
	if set("harness", false) {
		t.Fatal("nobody waits: flag off")
	}
	if set("acp-host", false) {
		t.Fatal("clearing a source that was not waiting keeps it off")
	}

	set("harness", true)
	if it, err := eng.StopConversationRun("c-1"); err != nil || it.GetPendingApproval() {
		t.Fatalf("stopping the run clears every share: %v %v", it.GetPendingApproval(), err)
	}
	if set("acp-host", false) {
		t.Fatal("after a stop no stale share may turn the flag back on")
	}
}

func TestStoppedQuestionRoundReportsInterrupted(t *testing.T) {
	e, err := OpenEngine(Options{RootDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "wait", Title: "wait"}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"user", "question"} {
		if _, _, err = e.AppendEvent(&conversationsv1.AppendConversationEventRequest{ConversationId: "wait", Event: &conversationsv1.ConversationEventItem{Id: kind, RoundId: "wait-1", Kind: kind, Title: kind}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.StopConversationRun("wait"); err != nil {
		t.Fatal(err)
	}
	rounds, _, _, _, err := e.ListRounds(&conversationsv1.ListRoundsRequest{ConversationId: "wait"})
	if err != nil || len(rounds) != 1 || !rounds[0].GetInterrupted() {
		t.Fatalf("stop was not visible to the sender: %v %v", rounds, err)
	}
}
