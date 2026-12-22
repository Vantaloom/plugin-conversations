package service

import (
	"connectrpc.com/connect"
	"context"
	"os"
	"path/filepath"
	"testing"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

func TestSmartRollbackIncludesCapabilityStateAndExcludesBuild(t *testing.T) {
	store, h := newTestHistory(t)
	id := "test-scope"
	paths, e := store.ensureSession(id)
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	data := filepath.Dir(store.root)
	files := []string{
		filepath.Join(root, "src", "main.go"), filepath.Join(root, ".vantaloom", "memory", "rule.md"),
		filepath.Join(root, "AGENTS.md"), filepath.Join(paths.Capabilities, "memory", "topic.md"),
		filepath.Join(data, "agent-memory", "agents", "native", "index.md"), filepath.Join(data, "agent-skills", "skills", "test", "SKILL.md"),
		filepath.Join(paths.Scratchpad, "notes.md"), h.taskFile(id), filepath.Join(root, "dist", "bundle.js"), filepath.Join(root, "target", "a.exe"),
	}
	write := func(v string) {
		for _, p := range files {
			if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(p, []byte(v), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	write("old")
	ctx := context.Background()
	run, e := h.BeginRunSnapshot(ctx, connect.NewRequest(&sf.BeginRunSnapshotRequest{Run: &sf.RunSnapshot{ConversationId: id, RoundId: "r1", Roots: []string{root}}}))
	if e != nil {
		t.Fatal(e)
	}
	write("new")
	recordWrite(t, h, id, "r1", files[0], ptr("old"), ptr("new"))
	if _, e = h.FinishRunSnapshot(ctx, connect.NewRequest(&sf.FinishRunSnapshotRequest{SnapshotId: run.Msg.SnapshotId})); e != nil {
		t.Fatal(e)
	}
	op := &sf.FileRollbackOperation{ConversationId: id, OperationId: "test", DroppedRoundIds: []string{"r1"}, Roots: []string{root}}
	plan, e := h.PlanFileRollback(ctx, connect.NewRequest(&sf.PlanFileRollbackRequest{Operation: op}))
	if e != nil {
		t.Fatal(e)
	}
	if len(plan.Msg.Report.Items) != 8 {
		t.Fatalf("scope %d: %v", len(plan.Msg.Report.Items), plan.Msg.Report)
	}
	for _, v := range plan.Msg.Report.Items {
		if v.Blocked || v.Conflict {
			t.Fatal("unexpected blocker", v)
		}
		op.Choices = append(op.Choices, &sf.RollbackSelection{Key: v.Key, Include: true})
	}
	op.PlanDigest = plan.Msg.Report.PlanDigest
	if _, e = h.ApplyFileRollback(ctx, connect.NewRequest(&sf.ApplyFileRollbackRequest{Operation: op})); e != nil {
		t.Fatal(e)
	}
	for i, p := range files {
		b, _ := os.ReadFile(p)
		if (i < 8 && string(b) != "old") || (i >= 8 && string(b) != "new") {
			t.Fatal("incorrect file state", p)
		}
	}
	if _, e = h.referencedObjects(); e != nil {
		t.Fatal(e)
	}
	if _, e = h.UndoFileRollback(ctx, connect.NewRequest(&sf.UndoFileRollbackRequest{Operation: op})); e != nil {
		t.Fatal(e)
	}
	for _, p := range files {
		b, _ := os.ReadFile(p)
		if string(b) != "new" {
			t.Fatal("undo failed", p)
		}
	}
}
