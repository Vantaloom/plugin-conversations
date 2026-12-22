package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

func newTestHistory(t *testing.T) (*Store, *FileHistory) {
	t.Helper()
	s := newTestStore(t)
	h, err := NewFileHistory(s)
	if err != nil {
		t.Fatal(err)
	}
	return s, h
}

func recordWrite(t *testing.T, h *FileHistory, conv, round, path string, before, after *string) *sessionfilesv1.RecordFileWriteResponse {
	t.Helper()
	req := &sessionfilesv1.RecordFileWriteRequest{ConversationId: conv, ToolCallId: "call-" + round, ToolName: "vantaloom_edit_file", Path: path, RoundId: round}
	if before != nil {
		req.BeforeExists, req.Before = true, []byte(*before)
	}
	if after != nil {
		req.AfterExists, req.After = true, []byte(*after)
	}
	res, err := h.RecordFileWrite(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg
}

func ptr(s string) *string { return &s }

func TestRecordWriteVersionsAndMutations(t *testing.T) {
	_, h := newTestHistory(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.go")

	created := recordWrite(t, h, "c1", "r1", path, nil, ptr("one\ntwo\n"))
	if created.GetMutationId() == "" || created.GetChange().GetKind() != "created" || created.GetChange().GetAdditions() != 2 {
		t.Fatalf("created = %+v", created)
	}
	modified := recordWrite(t, h, "c1", "r2", path, ptr("one\ntwo\n"), ptr("one\nTWO\nthree\n"))
	if c := modified.GetChange(); c.GetKind() != "modified" || c.GetAdditions() != 2 || c.GetDeletions() != 1 || !strings.Contains(c.GetUnifiedDiff(), "+TWO") {
		t.Fatalf("modified = %+v", c)
	}
	same := recordWrite(t, h, "c1", "r2", path, ptr("x"), ptr("x"))
	if same.GetMutationId() != "" {
		t.Fatalf("identical write recorded: %+v", same)
	}

	versions, err := h.ListFileVersions(ctx, connect.NewRequest(&sessionfilesv1.ListFileVersionsRequest{ConversationId: "c1", Path: path}))
	if err != nil {
		t.Fatal(err)
	}
	vs := versions.Msg.GetVersions()
	// newest first: r2 after, r2 before, r1 after (r1 before did not exist)
	if len(vs) != 3 || vs[0].GetMutationId() != modified.GetMutationId() || vs[0].GetState() != "after" || vs[2].GetState() != "after" {
		t.Fatalf("versions = %+v", vs)
	}
	if vs[0].GetToolName() != "vantaloom_edit_file" {
		t.Fatalf("tool name = %q", vs[0].GetToolName())
	}
	content, err := h.ReadFileVersion(ctx, connect.NewRequest(&sessionfilesv1.ReadFileVersionRequest{
		ConversationId: "c1", MutationId: modified.GetMutationId(), State: "before", Path: path,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if content.Msg.GetContent() != "one\ntwo\n" || content.Msg.GetEncoding() != "utf-8" {
		t.Fatalf("content = %+v", content.Msg)
	}

	muts, err := h.ListMutations(ctx, connect.NewRequest(&sessionfilesv1.ListMutationsRequest{ConversationId: "c1", RoundId: "r2"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(muts.Msg.GetMutations()) != 1 || muts.Msg.GetMutations()[0].GetId() != modified.GetMutationId() {
		t.Fatalf("mutations = %+v", muts.Msg.GetMutations())
	}

	empty, err := h.ListFileVersions(ctx, connect.NewRequest(&sessionfilesv1.ListFileVersionsRequest{ConversationId: "other", Path: path}))
	if err != nil || len(empty.Msg.GetVersions()) != 0 {
		t.Fatalf("other conversation versions = %+v, %v", empty, err)
	}
}

func TestRecordWriteRejectsRelativePath(t *testing.T) {
	_, h := newTestHistory(t)
	_, err := h.RecordFileWrite(context.Background(), connect.NewRequest(&sessionfilesv1.RecordFileWriteRequest{
		ConversationId: "c1", Path: "rel/a.go", AfterExists: true, After: []byte("x"),
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("err = %v", err)
	}
}

func TestCommandSnapshotRecordsEdits(t *testing.T) {
	_, h := newTestHistory(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	notEdit, err := h.BeginCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.BeginCommandSnapshotRequest{
		ConversationId: "c1", Command: "ls -la", Roots: []string{root},
	}))
	if err != nil || notEdit.Msg.GetEditClass() {
		t.Fatalf("ls snapshot = %+v, %v", notEdit, err)
	}

	begin, err := h.BeginCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.BeginCommandSnapshotRequest{
		ConversationId: "c1", ToolCallId: "call-1", Command: "Set-Content -Path keep.txt -Value x", Roots: []string{root, filepath.Join(root, "sub-not-there")}, RoundId: "r1",
	}))
	if err != nil || !begin.Msg.GetEditClass() {
		t.Fatalf("begin = %+v, %v", begin, err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("a\nB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "x", "i.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	fin, err := h.FinishCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.FinishCommandSnapshotRequest{SnapshotId: begin.Msg.GetSnapshotId(), ToolName: "vantaloom_exec"}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*sessionfilesv1.FileChange{}
	for _, c := range fin.Msg.GetChanges() {
		got[filepath.Base(c.GetPath())] = c
	}
	if len(got) != 2 || got["keep.txt"].GetKind() != "modified" || got["new.txt"].GetKind() != "created" || fin.Msg.GetMutationId() == "" {
		t.Fatalf("changes = %+v", fin.Msg.GetChanges())
	}
	if _, err := h.FinishCommandSnapshot(ctx, connect.NewRequest(&sessionfilesv1.FinishCommandSnapshotRequest{SnapshotId: begin.Msg.GetSnapshotId()})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("second finish err = %v", err)
	}
}

func TestSnapshotRulesRoundTripAndValidation(t *testing.T) {
	_, h := newTestHistory(t)
	ctx := context.Background()
	got, err := h.GetSnapshotRules(ctx, connect.NewRequest(&sessionfilesv1.GetSnapshotRulesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Msg.GetRulesJson(), "maxFileMB") || got.Msg.GetDefaultRulesJson() == "" {
		t.Fatalf("rules = %q", got.Msg.GetRulesJson())
	}
	edited := strings.Replace(got.Msg.GetRulesJson(), `"extraExcludes": []`, `"extraExcludes": ["*.tmp"]`, 1)
	if edited == got.Msg.GetRulesJson() {
		t.Fatalf("test could not edit rules: %s", got.Msg.GetRulesJson())
	}
	saved, err := h.SaveSnapshotRules(ctx, connect.NewRequest(&sessionfilesv1.SaveSnapshotRulesRequest{RulesJson: edited}))
	if err != nil || !strings.Contains(saved.Msg.GetRulesJson(), "*.tmp") {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	if _, err := h.SaveSnapshotRules(ctx, connect.NewRequest(&sessionfilesv1.SaveSnapshotRulesRequest{RulesJson: `{"unknown":1}`})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("bad rules err = %v", err)
	}
}

func TestGCKeepsReferencedObjects(t *testing.T) {
	_, h := newTestHistory(t)
	recordWrite(t, h, "c1", "r1", filepath.Join(t.TempDir(), "a.txt"), nil, ptr("kept content\n"))
	refs, err := h.referencedObjects()
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs = %v, %v", refs, err)
	}
	if _, err := h.collectGarbage(); err != nil {
		t.Fatal(err)
	}
	for sha := range refs {
		if ok, err := h.objects.Has(sha); err != nil || !ok {
			t.Fatalf("referenced object %s gone: %v", sha, err)
		}
	}
}
