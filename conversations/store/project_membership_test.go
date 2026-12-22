package store

import (
	"testing"

	"google.golang.org/protobuf/proto"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// L58: the projects plugin renames a project on its conversations and moves them out of a deleted one; leaving a
// project clears its title too, a title alone never puts a conversation into a project, and the change survives a
// reopen (manifest).
func TestUpdateConversationProjectMembership(t *testing.T) {
	root := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "c", Title: "t", ProjectId: "proj-a", ProjectTitle: "A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "loose", Title: "l"}); err != nil {
		t.Fatal(err)
	}

	got, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", ProjectTitle: proto.String("  Renamed  ")})
	if err != nil || got.GetProjectId() != "proj-a" || got.GetProjectTitle() != "Renamed" {
		t.Fatalf("rename: %+v %v", got, err)
	}
	got, err = eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "loose", ProjectTitle: proto.String("X")})
	if err != nil || got.GetProjectId() != "" || got.GetProjectTitle() != "" {
		t.Fatalf("a title alone must not put a conversation into a project: %+v %v", got, err)
	}
	got, err = eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{ConversationId: "c", ProjectId: proto.String(""), FolderId: proto.String("f-1")})
	if err != nil || got.GetProjectId() != "" || got.GetProjectTitle() != "" || got.GetFolderId() != "f-1" {
		t.Fatalf("leave the project: %+v %v", got, err)
	}
	if err := eng.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenEngine(Options{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if h := header(t, reopened, "c"); h.GetProjectId() != "" || h.GetProjectTitle() != "" || h.GetFolderId() != "f-1" {
		t.Fatalf("after reopen: %+v", h)
	}
	if list, _, _, _ := reopened.ListConversations(&conversationsv1.ListConversationsRequest{ProjectId: "proj-a"}); len(list) != 0 {
		t.Fatalf("the project filter still finds it: %+v", list)
	}
}
