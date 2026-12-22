package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// heldFolders: the folder of a conversation whose terminal lives on cannot be removed completely.
type heldFolders struct {
	held []string
	asks []bool
}

func (f *heldFolders) Fork(context.Context, string, string) (ForkedDownloads, error) {
	return ForkedDownloads{}, nil
}

func (f *heldFolders) Delete(_ context.Context, _ string, keepInUse bool) ([]string, error) {
	f.asks = append(f.asks, keepInUse)
	if !keepInUse {
		return nil, errors.New("being used by another process")
	}
	return f.held, nil
}

// L62: deleting a conversation whose terminals were moved out keeps what they hold and deletes the conversation;
// without that the delete fails and the conversation stays.
func TestDeleteConversationKeepsFilesInUseOnlyWhenAsked(t *testing.T) {
	folders := &heldFolders{held: []string{`C:\data\sessions\ab\c-1\scratchpad`}}
	eng, err := OpenEngine(Options{RootDir: t.TempDir(), SessionFolders: folders})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c-1", Title: "t"}); err != nil {
		t.Fatal(err)
	}

	if deleted, _, err := eng.DeleteConversation("c-1", false); err == nil || deleted {
		t.Fatalf("without keep: deleted %v err %v", deleted, err)
	}
	if _, _, _, err := eng.GetConversation("c-1"); err != nil {
		t.Fatalf("the conversation must stay after a failed delete: %v", err)
	}

	deleted, kept, err := eng.DeleteConversation("c-1", true)
	if err != nil || !deleted || !slices.Equal(kept, folders.held) {
		t.Fatalf("with keep: deleted %v kept %v err %v", deleted, kept, err)
	}
	if !slices.Equal(folders.asks, []bool{false, true}) {
		t.Fatalf("asked the folders with %v", folders.asks)
	}
	if _, _, _, err := eng.GetConversation("c-1"); err == nil {
		t.Fatal("the conversation is still there")
	}
}
