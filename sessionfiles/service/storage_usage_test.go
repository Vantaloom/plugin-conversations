package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
)

// existingConvs answers GetConversation: listed ids exist, anything else is NotFound.
type existingConvs struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	ids map[string]bool
}

func (e existingConvs) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	id := req.Msg.GetConversationId()
	if !e.ids[id] {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{Conversation: &conversationsv1.ConversationItem{Id: id}}), nil
}

func storeWithConvs(t *testing.T, ids ...string) *Store {
	t.Helper()
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(existingConvs{ids: set})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, err := NewStore(t.TempDir(), conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

// L53: every session folder is reported by part (scratchpad without the attachments, attachments, history, state);
// a folder whose conversation is not in the live list is marked orphan; the shared object store is global.
func TestStorageUsageReportsEachPartAndMarksOrphans(t *testing.T) {
	s := storeWithConvs(t, "c-live")
	for _, id := range []string{"c-live", "c-gone"} {
		p, err := s.ensureSession(id)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(p.GetScratchpad(), "notes.md"), 100)
		put(t, filepath.Join(p.GetDownloads(), "photo.png"), 1000)
	}
	put(t, filepath.Join(s.root, "objects", "sha256", "ab", "cd"), 50)

	res, err := NewStorageUsage(s).ReportStorageUsage(context.Background(), connect.NewRequest(&storagev1.ReportStorageUsageRequest{
		LiveConversationIds: []string{"c-live"}, LiveKnown: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	type key struct{ conv, cat string }
	got := map[key]*storagev1.StorageUsageItem{}
	for _, it := range res.Msg.GetItems() {
		got[key{it.GetConversationId(), it.GetCategory()}] = it
	}
	if it := got[key{"c-live", "scratchpad"}]; it == nil || it.GetLogicalBytes() != 100 || it.GetOrphan() {
		t.Fatalf("live scratchpad: %+v", it)
	}
	if it := got[key{"c-live", "downloads"}]; it == nil || it.GetLogicalBytes() != 1000 || it.GetOrphan() {
		t.Fatalf("live downloads: %+v", it)
	}
	if it := got[key{"c-gone", "downloads"}]; it == nil || !it.GetOrphan() {
		t.Fatalf("gone conversation's folder should be an orphan: %+v", it)
	}
	if it := got[key{"", "snapshot-objects"}]; it == nil || it.GetLogicalBytes() != 50 {
		t.Fatalf("object store: %+v", it)
	}

	// Without a known live list nothing is an orphan.
	res, err = NewStorageUsage(s).ReportStorageUsage(context.Background(), connect.NewRequest(&storagev1.ReportStorageUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range res.Msg.GetItems() {
		if it.GetOrphan() {
			t.Fatalf("orphan without a live list: %+v", it)
		}
	}
}

// Cleaning removes a folder only when it is not in the live list AND the conversations service says it is gone.
func TestCleanStorageOrphansDoubleChecksWithConversations(t *testing.T) {
	// c-stale is missing from the (stale) live list the caller sends, but the conversations service still has it.
	s := storeWithConvs(t, "c-live", "c-stale")
	for _, id := range []string{"c-live", "c-stale", "c-gone"} {
		p, err := s.ensureSession(id)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(p.GetScratchpad(), "f"), 10)
	}
	res, err := NewStorageUsage(s).CleanStorageOrphans(context.Background(), connect.NewRequest(&storagev1.CleanStorageOrphansRequest{
		LiveConversationIds: []string{"c-live"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetRemoved() != 1 || res.Msg.GetFreedBytes() != 10 {
		t.Fatalf("removed %d freed %d, want 1 / 10", res.Msg.GetRemoved(), res.Msg.GetFreedBytes())
	}
	for id, want := range map[string]bool{"c-live": true, "c-stale": true, "c-gone": false} {
		dir, _ := s.sessionDir(id)
		_, err := os.Stat(dir)
		if (err == nil) != want {
			t.Fatalf("%s present=%v, want %v", id, err == nil, want)
		}
	}
}
