package store

import (
	"context"
	"os"
	"testing"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// blockingFolders holds the fork's session-folder copy until released, so the test can delete the fork mid-copy.
type blockingFolders struct {
	fakeFolders
	started chan struct{}
	release chan struct{}
	deleted chan string
}

func (b blockingFolders) Fork(ctx context.Context, src, dst string) (ForkedDownloads, error) {
	close(b.started)
	<-b.release
	return b.fakeFolders.Fork(ctx, src, dst)
}

func (b blockingFolders) Delete(_ context.Context, id string, _ bool) ([]string, error) {
	b.deleted <- id
	return nil, nil
}

// L67: a fork deleted while its job was still copying left a folder with the copied events and no manifest (the
// copy recreated what the delete had removed). The job now removes it again once it sees the delete.
func TestForkDeletedMidCopyLeavesNothingBehind(t *testing.T) {
	folders := blockingFolders{
		fakeFolders: fakeFolders{root: t.TempDir()},
		started:     make(chan struct{}),
		release:     make(chan struct{}),
		deleted:     make(chan string, 4),
	}
	eng, err := OpenEngine(Options{RootDir: t.TempDir(), SessionFolders: folders})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "src", Text: "remember RELAY-OMEGA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "fork", Title: "Fork"}); err != nil {
		t.Fatal(err)
	}
	dir := eng.ConvDir("fork")

	done := make(chan error, 1)
	go func() {
		done <- eng.runForkJob("fork", persistedForkSpec{SourceConversationID: "src", NewTitle: "Fork", RetainContext: true})
	}()
	<-folders.started // the history is already copied into the fork's folder; the session folder copy is blocked

	if ok, _, err := eng.DeleteConversation("fork", false); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	<-folders.deleted // the delete's own session-folder removal
	close(folders.release)

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the job finished a fork that was deleted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fork job did not finish")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(dir)
		t.Fatalf("the deleted fork's folder came back: %v (%d entries)", err, len(entries))
	}
	select {
	case id := <-folders.deleted:
		if id != "fork" {
			t.Fatalf("removed session folder of %q", id)
		}
	default:
		t.Fatal("the session folder the copy recreated was not removed again")
	}
}

// The exact L67 leftover: the delete lands before the history copy, which then recreates the folder with the
// copied events (and no manifest). Holding the source's write lock parks the job right before that copy.
func TestForkDeletedBeforeHistoryCopyLeavesNoStrayFolder(t *testing.T) {
	eng, err := OpenEngine(Options{RootDir: t.TempDir(), SessionFolders: fakeFolders{root: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "src", Text: "remember RELAY-OMEGA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "fork", Title: "Fork"}); err != nil {
		t.Fatal(err)
	}
	dir := eng.ConvDir("fork")
	src := eng.lookupEntry("src")
	src.writeMu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- eng.runForkJob("fork", persistedForkSpec{SourceConversationID: "src", NewTitle: "Fork", RetainContext: true})
	}()
	time.Sleep(100 * time.Millisecond) // the job is now waiting for the source's lock
	if ok, _, err := eng.DeleteConversation("fork", false); err != nil || !ok {
		src.writeMu.Unlock()
		t.Fatalf("delete: %v %v", ok, err)
	}
	src.writeMu.Unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("fork job did not finish")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(dir)
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("the deleted fork's folder came back with %v", names)
	}
}
