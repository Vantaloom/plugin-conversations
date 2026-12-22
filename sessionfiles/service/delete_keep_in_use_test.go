package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// holdDir makes removals leave `held` (and the folders above it) in place, the way a shell whose working directory
// it is does on Windows.
func holdDir(t *testing.T, held string) {
	t.Helper()
	prevTree, prevAttempts, prevDelay := removeTree, removeAttempts, removeRetryDelay
	removeAttempts, removeRetryDelay = 2, time.Millisecond
	removeTree = func(dir string) error {
		// Everything goes but the held folder and the folders above it (os.RemoveAll on Windows does the same).
		held := filepath.Clean(held)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			path = filepath.Clean(path)
			if path == held || strings.HasPrefix(held, path+string(filepath.Separator)) {
				return nil
			}
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return err
		}
		if _, err := os.Stat(held); err == nil {
			return errors.New("remove " + held + ": The process cannot access the file because it is being used by another process.")
		}
		return os.RemoveAll(dir)
	}
	t.Cleanup(func() { removeTree, removeAttempts, removeRetryDelay = prevTree, prevAttempts, prevDelay })
}

// A terminal moved out of a deleted conversation still sits in its scratchpad (L62): with keep_in_use the delete
// removes the rest and names what stayed; without it the delete fails as before.
func TestDeleteSessionKeepsWhatIsInUse(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	res, err := s.ResolveSession(ctx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: "c-1"}))
	if err != nil {
		t.Fatal(err)
	}
	scratch := res.Msg.GetPaths().GetScratchpad()
	if err := os.WriteFile(filepath.Join(scratch, "notes.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	holdDir(t, scratch)

	if _, err := s.DeleteSession(ctx, connect.NewRequest(&sessionfilesv1.DeleteSessionRequest{ConversationId: "c-1"})); err == nil ||
		!strings.Contains(err.Error(), "being used by another process") {
		t.Fatalf("without keep_in_use the delete fails with the reason, got %v", err)
	}

	if err := os.WriteFile(filepath.Join(scratch, "notes.txt"), []byte("hello again"), 0o644); err != nil {
		t.Fatal(err)
	}
	del, err := s.DeleteSession(ctx, connect.NewRequest(&sessionfilesv1.DeleteSessionRequest{ConversationId: "c-1", KeepInUse: true}))
	if err != nil {
		t.Fatalf("keep_in_use: %v", err)
	}
	if len(del.Msg.GetKeptPaths()) != 1 || filepath.Clean(del.Msg.GetKeptPaths()[0]) != filepath.Clean(scratch) {
		t.Fatalf("kept %v, want the scratchpad %s", del.Msg.GetKeptPaths(), scratch)
	}
	if _, err := os.Stat(filepath.Join(scratch, "notes.txt")); !os.IsNotExist(err) {
		t.Fatal("what was not in use should be gone")
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatal("what is in use stays")
	}
}
