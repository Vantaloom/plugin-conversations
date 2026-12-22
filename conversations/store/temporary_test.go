package store

import (
	"context"
	"errors"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func openTestEngine(t *testing.T, folders SessionFolders) *Engine {
	t.Helper()
	eng, err := OpenEngine(Options{RootDir: t.TempDir(), SessionFolders: folders})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng
}

func header(t *testing.T, eng *Engine, id string) *conversationsv1.ConversationItem {
	t.Helper()
	c, _, _, err := eng.GetConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tick makes sure the next millisecond timestamp differs from the last one.
func tick() { time.Sleep(3 * time.Millisecond) }

// L65: only the user's own prompts restart a temporary conversation's clock (and clear a noted cleanup failure);
// sub-agent prompts, notices and a scheduled send nobody sent yet do not.
func TestUserPromptClockCountsOnlyUserPrompts(t *testing.T) {
	eng := openTestEngine(t, nil)
	created, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c", Title: "t", Temporary: true})
	if err != nil {
		t.Fatal(err)
	}
	if !created.GetTemporary() || created.GetTemporarySinceUnixMs() != created.GetCreatedAtUnixMs() || created.GetLastUserPromptAtUnixMs() != 0 {
		t.Fatalf("a new temporary conversation: %+v", created)
	}

	tick()
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "c", Text: "from a sub-agent", Source: "subagent"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.AppendQueuedPrompt("c", &conversationsv1.QueuedPromptItem{Kind: QueuedKindNotice, Content: "a command ended", Source: "background-process"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.AppendQueuedPrompt("c", &conversationsv1.QueuedPromptItem{Kind: QueuedKindScheduled, Content: "later"}); err != nil {
		t.Fatal(err)
	}
	if got := header(t, eng, "c").GetLastUserPromptAtUnixMs(); got != 0 {
		t.Fatalf("not-user activity stamped the clock: %d", got)
	}

	tick()
	before := time.Now().UnixMilli()
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "c", Text: "hello", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	sent := header(t, eng, "c").GetLastUserPromptAtUnixMs()
	if sent < before {
		t.Fatalf("a user prompt did not stamp the clock: %d < %d", sent, before)
	}

	// A noted cleanup failure goes with the next prompt: here an interjection, stamped when the user writes it.
	if _, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", TemporaryCleanupError: ptr("terminals: pwsh")}); err != nil {
		t.Fatal(err)
	}
	tick()
	if _, _, _, err := eng.AppendQueuedPrompt("c", &conversationsv1.QueuedPromptItem{Kind: QueuedKindInterjection, Content: "also this"}); err != nil {
		t.Fatal(err)
	}
	h := header(t, eng, "c")
	if h.GetLastUserPromptAtUnixMs() <= sent || h.GetTemporaryCleanupError() != "" {
		t.Fatalf("an interjection: clock %d (was %d), error %q", h.GetLastUserPromptAtUnixMs(), sent, h.GetTemporaryCleanupError())
	}
	interjected := h.GetLastUserPromptAtUnixMs()

	// The user's scheduled message handed over inside a running round counts when it is handed over.
	_, round, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "c", Text: "round", Source: "subagent"})
	if err != nil {
		t.Fatal(err)
	}
	if got := header(t, eng, "c").GetLastUserPromptAtUnixMs(); got != interjected {
		t.Fatalf("a sub-agent prompt moved the clock: %d", got)
	}
	tick()
	if _, _, _, _, err := eng.TakeQueuedPrompts("c", nil, []string{QueuedKindScheduled}, true, round.GetRoundId()); err != nil {
		t.Fatal(err)
	}
	if got := header(t, eng, "c").GetLastUserPromptAtUnixMs(); got <= interjected {
		t.Fatalf("the user's scheduled message handed over in-round did not stamp the clock: %d", got)
	}

	// Nudge (send a queued message now) is the user's prompt too.
	tick()
	last := header(t, eng, "c").GetLastUserPromptAtUnixMs()
	q, _, _, err := eng.AppendQueuedPrompt("c", &conversationsv1.QueuedPromptItem{Kind: QueuedKindScheduled, Content: "now"})
	if err != nil {
		t.Fatal(err)
	}
	tick()
	if _, _, _, _, err := eng.NudgeQueuedMessage("c", q.GetId()); err != nil {
		t.Fatal(err)
	}
	if got := header(t, eng, "c").GetLastUserPromptAtUnixMs(); got <= last {
		t.Fatalf("a nudge did not stamp the clock: %d", got)
	}
}

func ptr[T any](v T) *T { return &v }

// Making a conversation permanent drops its clock and a noted failure; a failure is not noted on a permanent one;
// marking one temporary starts its clock then. The fields survive a restart.
func TestTemporaryUpdateAndPersistence(t *testing.T) {
	root := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c", Title: "t", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", TemporaryCleanupError: ptr("running")}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "c", Text: "hi", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", TemporaryCleanupError: ptr("commands: npm run dev")}); err != nil {
		t.Fatal(err)
	}
	want := header(t, eng, "c")
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	eng, err = OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	got := header(t, eng, "c")
	if !got.GetTemporary() || got.GetTemporarySinceUnixMs() != want.GetTemporarySinceUnixMs() ||
		got.GetLastUserPromptAtUnixMs() != want.GetLastUserPromptAtUnixMs() || got.GetTemporaryCleanupError() != "commands: npm run dev" {
		t.Fatalf("after a restart: %+v, want %+v", got, want)
	}

	made, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", Temporary: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if made.GetTemporary() || made.GetTemporarySinceUnixMs() != 0 || made.GetTemporaryCleanupError() != "" {
		t.Fatalf("made permanent: %+v", made)
	}
	if made.GetLastUserPromptAtUnixMs() != want.GetLastUserPromptAtUnixMs() {
		t.Fatal("making it permanent must not touch the last prompt time")
	}
	if c, _ := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", TemporaryCleanupError: ptr("running")}); c.GetTemporaryCleanupError() != "" {
		t.Fatal("a cleanup failure was noted on a permanent conversation")
	}

	before := time.Now().UnixMilli()
	marked, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", Temporary: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if !marked.GetTemporary() || marked.GetTemporarySinceUnixMs() < before {
		t.Fatalf("marked temporary: %+v", marked)
	}
}

// The delete of an expired temporary conversation checks again in the store: a conversation the user prompted since
// (or made permanent) is not deleted.
func TestDeleteExpiredTemporaryRechecks(t *testing.T) {
	eng := openTestEngine(t, nil)
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "tmp", Title: "t", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "kept", Title: "k"}); err != nil {
		t.Fatal(err)
	}
	tick()
	cutoff := time.Now().UnixMilli() // the cleanup decided "expired" with this cutoff…
	tick()
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "tmp", Text: "still using it", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	// …but the user sent a prompt before the delete.
	if deleted, err := eng.DeleteExpiredTemporary("tmp", cutoff); !errors.Is(err, ErrTemporaryNotExpired) || deleted {
		t.Fatalf("prompted since: deleted %v err %v", deleted, err)
	}
	header(t, eng, "tmp")
	if deleted, err := eng.DeleteExpiredTemporary("kept", time.Now().Add(time.Hour).UnixMilli()); !errors.Is(err, ErrTemporaryNotExpired) || deleted {
		t.Fatalf("a permanent conversation: deleted %v err %v", deleted, err)
	}

	if deleted, err := eng.DeleteExpiredTemporary("tmp", time.Now().Add(time.Hour).UnixMilli()); err != nil || !deleted {
		t.Fatalf("expired: deleted %v err %v", deleted, err)
	}
	if _, _, _, err := eng.GetConversation("tmp"); !errors.Is(err, ErrConversationNotFound) {
		t.Fatalf("still there: %v", err)
	}
}

// slowFolders blocks the session-folder delete until released.
type slowFolders struct {
	fakeFolders
	deleting chan struct{}
	release  chan struct{}
}

func (s slowFolders) Delete(context.Context, string, bool) ([]string, error) {
	close(s.deleting)
	<-s.release
	return nil, nil
}

// A prompt that arrives while an expired temporary conversation is being deleted waits for the delete and then finds
// the conversation gone; it never lands in it (nor recreates its folder).
func TestPromptDuringExpiredDeleteWaitsAndFails(t *testing.T) {
	folders := slowFolders{fakeFolders: fakeFolders{root: t.TempDir()}, deleting: make(chan struct{}), release: make(chan struct{})}
	eng := openTestEngine(t, folders)
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "tmp", Title: "t", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "tmp", Text: "first", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := eng.DeleteExpiredTemporary("tmp", time.Now().Add(time.Hour).UnixMilli())
		deleted <- err
	}()
	<-folders.deleting

	sent := make(chan error, 1)
	go func() {
		_, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "tmp", Text: "late", Source: "user"})
		sent <- err
	}()
	select {
	case err := <-sent:
		t.Fatalf("the prompt went through while the conversation was being deleted: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(folders.release)
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if err := <-sent; !errors.Is(err, ErrConversationNotFound) {
		t.Fatalf("the late prompt: %v", err)
	}
	if _, _, _, err := eng.GetConversation("tmp"); !errors.Is(err, ErrConversationNotFound) {
		t.Fatalf("the conversation came back: %v", err)
	}
}

// A fork of a temporary conversation is temporary too, its clock starting at the fork.
func TestForkOfTemporaryIsTemporary(t *testing.T) {
	eng := openTestEngine(t, fakeFolders{root: t.TempDir()})
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "src", Title: "s", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "src", Text: "hi", Source: "user"}); err != nil {
		t.Fatal(err)
	}
	tick()
	before := time.Now().UnixMilli()
	fork, err := eng.ForkConversationWithRequest(&conversationsv1.ForkConversationRequest{SourceConversationId: "src", NewTitle: "f"})
	if err != nil {
		t.Fatal(err)
	}
	if !fork.GetTemporary() || fork.GetTemporarySinceUnixMs() < before || fork.GetLastUserPromptAtUnixMs() != 0 {
		t.Fatalf("fork: %+v", fork)
	}
}
