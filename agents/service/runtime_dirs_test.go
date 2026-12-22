package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

// Two pages: the sweep must read the whole list before removing anything.
type twoPageConvList struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
}

func (twoPageConvList) ListConversations(_ context.Context, req *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	if req.Msg.GetPage().GetCursor() == "" {
		return connect.NewResponse(&conversationsv1.ListConversationsResponse{
			Items: []*conversationsv1.ConversationItem{{Id: "c-keep"}}, PageMeta: &commonv1.PageMeta{HasMore: true, NextCursor: "2"},
		}), nil
	}
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{Items: []*conversationsv1.ConversationItem{{Id: "c-keep-2"}}}), nil
}

// R14: the sweep at start removes the runtime folders of conversations that are gone — not those of conversations on
// either page of the list, not probe folders, not a folder made after the list was read.
func TestOrphanRuntimeFoldersAreSwept(t *testing.T) {
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(twoPageConvList{})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h := &Handler{dataDir: t.TempDir(), convClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL)}

	old := time.Now().Add(-time.Hour)
	mk := func(name string, aged bool) string {
		t.Helper()
		dir := filepath.Join(h.dataDir, "acp-runtimes", name)
		if err := os.MkdirAll(filepath.Join(dir, "claude-config"), 0o755); err != nil {
			t.Fatal(err)
		}
		if aged {
			if err := os.Chtimes(dir, old, old); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	keep, keep2, gone := mk("c-keep", true), mk("c-keep-2", true), mk("c-gone", true)
	probe, fresh := mk("_probe_models_x", true), mk("c-fresh", false)

	h.sweepOrphanRuntimeDirs()
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("a deleted conversation's runtime folder stays: %v", err)
	}
	for _, dir := range []string{keep, keep2, probe, fresh} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("%s was removed: %v", dir, err)
		}
	}
}

// R14: closing a conversation for deletion removes its agent's runtime folder.
func TestDeletingAConversationRemovesItsRuntimeFolder(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	dir := h.runtimeDirOf("c-del")
	if err := os.MkdirAll(filepath.Join(dir, "codex-home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.closeConversation("c-del", time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the runtime folder stays after the delete: %v", err)
	}
}
