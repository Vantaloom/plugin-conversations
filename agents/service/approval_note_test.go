package service

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// The note the user attaches to a permission decision reaches every agent through the inbox (read at its next step,
// or after the turn for an agent that cannot take anything mid-turn) — no agent depends on live session/steer.
func TestApprovalNoteGoesThroughTheInbox(t *testing.T) {
	store := &inboxConvStore{}
	h := inboxHandler(t, store)
	sess := fakeLiveSession(h, "c1", true)
	sess.approvals["ap-1"] = &pendingApproval{
		// The card says the row's words; the note to the agent names the call as the agent did.
		approvalID: "ap-1", conversationID: "c1", eventID: "ev-ap-1", title: "运行 清理备份", agentTitle: "Bash",
		decisionCh: make(chan acp.ApprovalDecisionOutcome, 1),
	}
	h.registerApprovalRoute("ap-1", sess)

	res, err := h.DecideAcpApproval(context.Background(), connect.NewRequest(&acphostv1.DecideAcpApprovalRequest{
		ConversationId: "c1", ApprovalId: "ap-1",
		Decision: harnessv1.ApprovalDecisionKind_APPROVAL_DECISION_KIND_REJECT,
		Note:     "move it to backup/ instead of deleting",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Msg.GetResolved() || !res.Msg.GetNoteDelivered() {
		t.Fatalf("decision = %+v; the note must be handed over", res.Msg)
	}
	queued := store.queuedSnapshot()
	if len(queued) != 1 {
		t.Fatalf("inbox = %v; want the note as one notice", queued)
	}
	n := queued[0]
	if n.GetKind() != inboxKindNotice || n.GetSource() != approvalNoteSource ||
		!strings.Contains(n.GetContent(), "rejected your permission request (Bash)") ||
		!strings.Contains(n.GetContent(), "move it to backup/ instead of deleting") {
		t.Fatalf("note item = %+v", n)
	}
	if got := store.takeLog(); len(got) != 0 {
		t.Fatalf("the turn still runs: the note waits for the agent's next step, takes = %v", got)
	}
	// The agent's next step (here the Vantaloom pull) reads it as a reminder.
	text := formatInboxForRunningTurn([]*conversationsv1.QueuedPromptItem{n})
	if !strings.HasPrefix(text, "<system-reminder>\n审批附言:\nThe user rejected") {
		t.Fatalf("as read by the agent: %q", text)
	}
}
