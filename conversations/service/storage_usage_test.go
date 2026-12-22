package service_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/conversations/conversations/service"
	"vantaloom.dev/plugins/conversations/conversations/store"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
)

// Storage usage (L53) reports every conversation's folder under its id, a folder no conversation owns as unreadable
// data (never cleanable here), and the store's index files as a global item.
func TestStorageUsageReportsEveryConversationAndStrayFolders(t *testing.T) {
	root := t.TempDir()
	h, cli, cleanup := setupTestServer(t, store.Options{RootDir: root})
	defer cleanup()
	ctx := context.Background()
	var ids []string
	for _, title := range []string{"甲", "乙"} {
		res, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{Title: title}))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Msg.GetConversation().GetId())
	}
	stray := filepath.Join(root, "conversations", "ff", "conv-gone")
	if err := os.MkdirAll(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stray, "events.bin"), make([]byte, 123), 0o644); err != nil {
		t.Fatal(err)
	}

	usage := service.NewStorageUsage(h)
	res, err := usage.ReportStorageUsage(ctx, connect.NewRequest(&storagev1.ReportStorageUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*storagev1.StorageUsageItem{}
	var strayItem *storagev1.StorageUsageItem
	for _, it := range res.Msg.GetItems() {
		switch it.GetCategory() {
		case "conversation-data":
			got[it.GetConversationId()] = it
		case "conversation-unreadable":
			strayItem = it
		}
		if it.GetOrphan() {
			t.Fatalf("the conversation store never offers anything for cleaning: %+v", it)
		}
	}
	for _, id := range ids {
		if got[id] == nil || got[id].GetLogicalBytes() == 0 || got[id].GetFiles() == 0 {
			t.Fatalf("conversation %s missing or empty in %+v", id, got)
		}
	}
	if strayItem == nil || strayItem.GetLogicalBytes() != 123 || strayItem.GetConversationId() != "" {
		t.Fatalf("stray folder not reported as unreadable data: %+v", strayItem)
	}
	if owned := res.Msg.GetOwnedTopLevel(); len(owned) != 1 || owned[0] != filepath.Base(root) {
		t.Fatalf("owned top level = %v", owned)
	}

	clean, err := usage.CleanStorageOrphans(ctx, connect.NewRequest(&storagev1.CleanStorageOrphansRequest{}))
	if err != nil || clean.Msg.GetRemoved() != 0 {
		t.Fatalf("clean: %+v %v", clean, err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Fatalf("stray folder must stay: %v", err)
	}
}
