package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
)

func writeAged(t *testing.T, dir string, n int, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(dir, at, at); err != nil {
		t.Fatal(err)
	}
}

// L53: runtime folders are reported under their conversation; one of a deleted conversation, an old probe folder and
// a ledger entry of a deleted conversation are orphans; a probe running now and a just-created folder are not; the
// agents' own installs are global. Cleaning removes exactly the orphans, after asking the conversations service.
func TestAcpHostStorageUsageAndCleaning(t *testing.T) {
	f := newImportFixture(t)
	h := f.host
	f.store.mu.Lock()
	f.store.convs["c-live"] = &conversationsv1.ConversationItem{Id: "c-live"}
	f.store.convs["c-stale-list"] = &conversationsv1.ConversationItem{Id: "c-stale-list"}
	f.store.mu.Unlock()

	rt := filepath.Join(h.dataDir, "acp-runtimes")
	writeAged(t, filepath.Join(rt, "c-live"), 100, time.Hour)
	writeAged(t, filepath.Join(rt, "c-gone"), 200, time.Hour)
	writeAged(t, filepath.Join(rt, "c-stale-list"), 300, time.Hour) // missing from the caller's list, still exists
	writeAged(t, filepath.Join(rt, "c-just-made"), 400, 0)
	writeAged(t, filepath.Join(rt, "_quota_probe_x_1"), 50, time.Hour)
	writeAged(t, filepath.Join(rt, "_probe_models_x_2"), 60, 0)
	writeAged(t, filepath.Join(h.dataDir, "acp-bins", "pi"), 1000, time.Hour)
	if err := h.putImportRecord("fakeagent:old", &importedSessionRecord{ConversationID: "c-gone", Done: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.putImportRecord("fakeagent:kept", &importedSessionRecord{ConversationID: "c-live", Done: true}); err != nil {
		t.Fatal(err)
	}

	usage := NewStorageUsage(h)
	ctx := agentTestContext(t)
	res, err := usage.ReportStorageUsage(ctx, connect.NewRequest(&storagev1.ReportStorageUsageRequest{
		LiveConversationIds: []string{"c-live"}, LiveKnown: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]*storagev1.StorageUsageItem{}
	var ledger *storagev1.StorageUsageItem
	for _, it := range res.Msg.GetItems() {
		if it.GetCategory() == "import-ledger" {
			ledger = it
			continue
		}
		byPath[filepath.Base(it.GetPath())] = it
	}
	check := func(name, category, conv string, orphan bool) {
		t.Helper()
		it := byPath[name]
		if it == nil {
			t.Fatalf("%s not reported (%v)", name, byPath)
		}
		if it.GetCategory() != category || it.GetConversationId() != conv || it.GetOrphan() != orphan {
			t.Fatalf("%s: got %s/%q/orphan=%v, want %s/%q/orphan=%v", name, it.GetCategory(), it.GetConversationId(), it.GetOrphan(), category, conv, orphan)
		}
	}
	check("c-live", "agent-runtime", "c-live", false)
	check("c-gone", "agent-runtime", "c-gone", true)
	check("c-just-made", "agent-runtime", "c-just-made", false)
	check("_quota_probe_x_1", "agent-probe-leftover", "", true)
	check("pi", "agent-binaries", "", false)
	if _, running := byPath["_probe_models_x_2"]; running {
		t.Fatalf("a probe running right now is not a leftover")
	}
	if ledger == nil || !ledger.GetOrphan() || ledger.GetLogicalBytes() == 0 {
		t.Fatalf("orphan ledger entry not reported: %+v", ledger)
	}

	clean, err := usage.CleanStorageOrphans(ctx, connect.NewRequest(&storagev1.CleanStorageOrphansRequest{
		LiveConversationIds: []string{"c-live"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	// c-gone, the old probe folder and one ledger entry.
	if clean.Msg.GetRemoved() != 3 {
		t.Fatalf("removed %d, want 3", clean.Msg.GetRemoved())
	}
	for name, want := range map[string]bool{"c-live": true, "c-gone": false, "c-stale-list": true, "c-just-made": true, "_quota_probe_x_1": false, "_probe_models_x_2": true} {
		_, err := os.Stat(filepath.Join(rt, name))
		if (err == nil) != want {
			t.Fatalf("%s present=%v, want %v", name, err == nil, want)
		}
	}
	if _, ok := h.importRecord("fakeagent:old"); ok {
		t.Fatalf("ledger entry of the deleted conversation should be gone")
	}
	if _, ok := h.importRecord("fakeagent:kept"); !ok {
		t.Fatalf("ledger entry of a live conversation must stay")
	}
}

// Deleting a conversation drops its import record (it used to stay forever).
func TestClosingAConversationForgetsItsImportRecord(t *testing.T) {
	f := newImportFixture(t)
	if err := f.host.putImportRecord("fakeagent:x", &importedSessionRecord{ConversationID: "c-del", Done: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.CloseSession(agentTestContext(t), connect.NewRequest(&acphostv1.CloseSessionRequest{ConversationId: "c-del"})); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.host.importRecord("fakeagent:x"); ok {
		t.Fatalf("import record should be dropped with its conversation")
	}
}
