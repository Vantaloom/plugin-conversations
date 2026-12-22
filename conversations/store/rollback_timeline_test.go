package store

import (
	"testing"
	cv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func TestInterruptedCutCanRecoverButNotOverwriteLaterEvents(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(Options{RootDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	send := func(id string) {
		if _, _, _, err := e.SendMessage(&cv.SendMessageRequest{ConversationId: "c", Text: "text" + id, ClientEventId: id}); err != nil {
			t.Fatal(err)
		}
	}
	send("first")
	send("next")
	req := &cv.TruncateAfterRoundRequest{ConversationId: "c", RoundId: "next", Inclusive: true, Action: "preview"}
	p, err := e.RollbackTimeline(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Action = "checkpoint"
	req.ExpectedDigest = p.TimelineDigest
	req.OperationId = "interrupted"
	cut, err := e.RollbackTimeline(req)
	if err != nil {
		t.Fatal(err)
	}
	ce := e.lookupEntry("c")
	j, err := readUndo(ce)
	if err != nil {
		t.Fatal(err)
	}
	j.After = ""
	if err = j.persist(ce, "rollback-pending.json"); err != nil {
		t.Fatal(err)
	}
	req.Action = "restore"
	req.ExpectedDigest = cut.TimelineDigest
	restored, err := e.RollbackTimeline(req)
	if err != nil || restored.Conversation.RoundCount != 2 {
		t.Fatal(restored, err)
	}
	req.Action = "checkpoint"
	req.OperationId = "again"
	req.ExpectedDigest = restored.TimelineDigest
	if _, err = e.RollbackTimeline(req); err != nil {
		t.Fatal(err)
	}
	send("user")
	req.Action = "restore"
	req.ExpectedDigest = ""
	if _, err = e.RollbackTimeline(req); err == nil {
		t.Fatal("undo destroyed user data")
	}
}
func TestRollbackTimelineUndoSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	eng, e := OpenEngine(Options{RootDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"r1", "r2"} {
		if _, _, _, err := eng.SendMessage(&cv.SendMessageRequest{ConversationId: "c", Text: "message" + id, ClientEventId: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.PutArtifact(&cv.PutArtifactRequest{ConversationId: "c", RoundId: id, Name: "foo.txt", Kind: "text", Data: []byte(id)}); err != nil {
			t.Fatal(err)
		}
	}
	q := &cv.TruncateAfterRoundRequest{ConversationId: "c", RoundId: "r2", Inclusive: true, Action: "preview", Smart: true}
	p, e := eng.RollbackTimeline(q)
	if e != nil {
		t.Fatal(e)
	}
	q.Action = "checkpoint"
	q.OperationId = "one"
	q.ExpectedDigest = p.TimelineDigest
	r, e := eng.RollbackTimeline(q)
	if e != nil || r.Conversation.RoundCount != 1 {
		t.Fatal(r, e)
	}
	_, _, arts, _ := eng.GetConversation("c")
	if len(arts) != 1 || arts[0].RoundId != "r1" {
		t.Fatal("artifact preimage", arts)
	}
	if e = eng.Close(); e != nil {
		t.Fatal(e)
	}
	eng, e = OpenEngine(Options{RootDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	defer eng.Close()
	q.Action = "restore"
	q.ExpectedDigest = r.TimelineDigest
	restored, e := eng.RollbackTimeline(q)
	if e != nil || restored.Conversation.RoundCount != 2 {
		t.Fatal(restored, e)
	}
	_, _, arts, _ = eng.GetConversation("c")
	if len(arts) != 1 || arts[0].RoundId != "r2" {
		t.Fatal("artifact undo", arts)
	}
}
