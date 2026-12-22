package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

type fakeFolders struct{ root string }

func (f fakeFolders) downloads(id string) string {
	return filepath.Join(f.root, id, "scratchpad", "downloads")
}

func (f fakeFolders) Fork(_ context.Context, src, dst string) (ForkedDownloads, error) {
	return ForkedDownloads{Source: f.downloads(src), Target: f.downloads(dst)}, nil
}

func (f fakeFolders) Delete(context.Context, string, bool) ([]string, error) { return nil, nil }

// A fork's history names its own downloads: deleting the source conversation must not break the fork's attachments.
func TestForkRepointsAttachmentsToItsOwnDownloads(t *testing.T) {
	folders := fakeFolders{root: t.TempDir()}
	eng, err := OpenEngine(Options{RootDir: t.TempDir(), SessionFolders: folders})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	srcShot := filepath.Join(folders.downloads("src"), "shot-1.png")
	elsewhere := filepath.Join(folders.root, "workspace", "spec.md")
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{
		ConversationId: "src",
		Text:           "what is in [pic_1] and [file_1]?",
		Attachments: []*conversationsv1.ConversationAttachment{
			{Id: "a1", Name: "shot.png", MimeType: "image/png", Label: "pic_1", LocalPath: srcShot},
			{Id: "a2", Name: "spec.md", MimeType: "text/markdown", Label: "file_1", LocalPath: elsewhere},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.SendMessage(&conversationsv1.SendMessageRequest{ConversationId: "src", Text: "no attachment here"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: "fork", Title: "Fork"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.runForkJob("fork", persistedForkSpec{SourceConversationID: "src", NewTitle: "Fork", RetainContext: true}); err != nil {
		t.Fatal(err)
	}

	events, _, err := eng.GetRoundEvents(&conversationsv1.GetRoundEventsRequest{ConversationId: "fork", Page: &commonv1.PageRequest{Limit: 50}})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	texts := 0
	for _, ev := range events {
		if ev.GetKind() == "user" {
			texts++
		}
		for _, a := range ev.GetAttachments() {
			paths = append(paths, a.GetLocalPath())
		}
	}
	if texts != 2 || len(paths) != 2 {
		t.Fatalf("fork history = %d user messages, attachment paths %v", texts, paths)
	}
	if want := filepath.Join(folders.downloads("fork"), "shot-1.png"); !strings.EqualFold(paths[0], want) {
		t.Fatalf("the fork's [pic_1] = %q, want its own downloads %q", paths[0], want)
	}
	if paths[1] != elsewhere {
		t.Fatalf("a path outside the source's downloads must stay: %q", paths[1])
	}

	// The source keeps its own paths.
	srcEvents, _, err := eng.GetRoundEvents(&conversationsv1.GetRoundEventsRequest{ConversationId: "src", Page: &commonv1.PageRequest{Limit: 50}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range srcEvents {
		for _, a := range ev.GetAttachments() {
			if a.GetLabel() == "pic_1" && a.GetLocalPath() != srcShot {
				t.Fatalf("the source's attachment moved: %q", a.GetLocalPath())
			}
		}
	}
}
