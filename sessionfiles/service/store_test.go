package service

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func uploadBytes(t *testing.T, s *Store, conv, name string, data []byte, chunk int) *sessionfilesv1.UploadedFile {
	t.Helper()
	ctx := context.Background()
	begin, err := s.BeginUpload(ctx, connect.NewRequest(&sessionfilesv1.BeginUploadRequest{ConversationId: conv, Name: name, Size: uint64(len(data))}))
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		if _, err := s.UploadChunk(ctx, connect.NewRequest(&sessionfilesv1.UploadChunkRequest{
			ConversationId: conv, UploadId: begin.Msg.GetUploadId(), Offset: uint64(off), Data: data[off:end],
		})); err != nil {
			t.Fatal(err)
		}
	}
	fin, err := s.FinishUpload(ctx, connect.NewRequest(&sessionfilesv1.FinishUploadRequest{ConversationId: conv, UploadId: begin.Msg.GetUploadId()}))
	if err != nil {
		t.Fatal(err)
	}
	return fin.Msg.GetFile()
}

func TestResolveCreatesSkeletonAndRejectsBadIDs(t *testing.T) {
	s := newTestStore(t)
	res, err := s.ResolveSession(context.Background(), connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: "c-1"}))
	if err != nil {
		t.Fatal(err)
	}
	p := res.Msg.GetPaths()
	for _, d := range []string{p.GetScratchpad(), p.GetArtifacts(), p.GetDownloads()} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("%s not created: %v", d, err)
		}
	}
	for _, bad := range []string{"", "..", "a/b", `a\b`, "c:1"} {
		if _, err := s.ResolveSession(context.Background(), connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: bad})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("id %q: want InvalidArgument, got %v", bad, err)
		}
	}
}

func TestUploadChunksDedupesNamesAndReadsBack(t *testing.T) {
	s := newTestStore(t)
	data := bytes.Repeat([]byte("abc"), 1000)
	f1 := uploadBytes(t, s, "c-1", "notes.txt", data, 700)
	f2 := uploadBytes(t, s, "c-1", "notes.txt", []byte("x"), 10)
	if f1.GetFileName() != "notes.txt" || f2.GetFileName() != "notes-2.txt" || f1.GetSize() != 3000 {
		t.Fatalf("unexpected names/sizes: %s %s %d", f1.GetFileName(), f2.GetFileName(), f1.GetSize())
	}
	if st, _ := os.Stat(f1.GetPath()); st.Mode()&0o200 != 0 {
		t.Fatal("attachments must be read-only")
	}
	read, err := s.ReadDownload(context.Background(), connect.NewRequest(&sessionfilesv1.ReadDownloadRequest{ConversationId: "c-1", FileName: "notes.txt"}))
	if err != nil || !bytes.Equal(read.Msg.GetData(), data) {
		t.Fatalf("read back: %v", err)
	}
	if _, err := s.ReadDownload(context.Background(), connect.NewRequest(&sessionfilesv1.ReadDownloadRequest{ConversationId: "c-1", FileName: "../x"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("path escape must be refused, got %v", err)
	}
}

func TestUploadRejectsWrongOffsetAndShortData(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	begin, err := s.BeginUpload(ctx, connect.NewRequest(&sessionfilesv1.BeginUploadRequest{ConversationId: "c-1", Name: "a.bin", Size: 10}))
	if err != nil {
		t.Fatal(err)
	}
	id := begin.Msg.GetUploadId()
	if _, err := s.UploadChunk(ctx, connect.NewRequest(&sessionfilesv1.UploadChunkRequest{ConversationId: "c-1", UploadId: id, Offset: 3, Data: []byte("x")})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("wrong offset must be refused, got %v", err)
	}
	if _, err := s.UploadChunk(ctx, connect.NewRequest(&sessionfilesv1.UploadChunkRequest{ConversationId: "c-1", UploadId: id, Offset: 0, Data: []byte("12345")})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishUpload(ctx, connect.NewRequest(&sessionfilesv1.FinishUploadRequest{ConversationId: "c-1", UploadId: id})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("a short upload must never look like a success, got %v", err)
	}
	if _, err := os.Stat(begin.Msg.GetPath()); !os.IsNotExist(err) {
		t.Fatal("no final file may exist after a failed upload")
	}
}

func TestImageDimensionsAndDelete(t *testing.T) {
	s := newTestStore(t)
	img := image.NewRGBA(image.Rect(0, 0, 7, 5))
	img.Set(1, 1, color.Black)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	f := uploadBytes(t, s, "c-1", "shot.png", buf.Bytes(), 4096)
	if f.GetWidth() != 7 || f.GetHeight() != 5 || f.GetMimeType() != "image/png" {
		t.Fatalf("dims %dx%d mime %s", f.GetWidth(), f.GetHeight(), f.GetMimeType())
	}
	if _, err := s.DeleteUpload(context.Background(), connect.NewRequest(&sessionfilesv1.DeleteUploadRequest{ConversationId: "c-1", FileName: "shot.png"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.GetPath()); !os.IsNotExist(err) {
		t.Fatal("deleted attachment still on disk")
	}
}

func TestForkLinksAttachmentsCopiesScratchpadAndDeleteCleansUp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	src, _ := s.ResolveSession(ctx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: "c-src"}))
	uploadBytes(t, s, "c-src", "big.dat", bytes.Repeat([]byte{1}, 50000), 1<<20)
	if err := os.WriteFile(filepath.Join(src.Msg.GetPaths().GetScratchpad(), "work.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	fork, err := s.ForkSession(ctx, connect.NewRequest(&sessionfilesv1.ForkSessionRequest{SourceConversationId: "c-src", TargetConversationId: "c-dst"}))
	if err != nil {
		t.Fatal(err)
	}
	if fork.Msg.GetLinkedBytes() != 50000 || fork.Msg.GetCopiedBytes() != 2 {
		t.Fatalf("linked %d copied %d", fork.Msg.GetLinkedBytes(), fork.Msg.GetCopiedBytes())
	}
	dst := fork.Msg.GetPaths()
	if err := os.WriteFile(filepath.Join(dst.GetScratchpad(), "work.txt"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(src.Msg.GetPaths().GetScratchpad(), "work.txt")); string(got) != "v1" {
		t.Fatal("changing the fork's working file changed the source")
	}
	if _, err := s.ForkSession(ctx, connect.NewRequest(&sessionfilesv1.ForkSessionRequest{SourceConversationId: "c-src", TargetConversationId: "c-dst"})); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("forking onto an existing folder must fail, got %v", err)
	}
	del, err := s.DeleteSession(ctx, connect.NewRequest(&sessionfilesv1.DeleteSessionRequest{ConversationId: "c-dst"}))
	if err != nil || del.Msg.GetFreedBytes() == 0 {
		t.Fatalf("delete: %v freed %d", err, del.Msg.GetFreedBytes())
	}
	if _, err := os.Stat(dst.GetRoot()); !os.IsNotExist(err) {
		t.Fatal("session folder (with read-only attachments) not removed")
	}
	if _, err := os.Stat(filepath.Join(src.Msg.GetPaths().GetDownloads(), "big.dat")); err != nil {
		t.Fatal("deleting the fork removed the source's attachment")
	}
}

func TestForkCopiesSessionCapabilities(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	src, err := s.ResolveSession(ctx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: "c-src"}))
	if err != nil {
		t.Fatal(err)
	}
	capDir := src.Msg.GetPaths().GetCapabilities()
	if st, err := os.Stat(capDir); err != nil || !st.IsDir() {
		t.Fatalf("capabilities folder not created: %v", err)
	}
	skill := filepath.Join(capDir, "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\nname: review\n---"), 0o644); err != nil {
		t.Fatal(err)
	}
	fork, err := s.ForkSession(ctx, connect.NewRequest(&sessionfilesv1.ForkSessionRequest{SourceConversationId: "c-src", TargetConversationId: "c-dst"}))
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(fork.Msg.GetPaths().GetCapabilities(), "skills", "review", "SKILL.md")
	if got, err := os.ReadFile(copied); err != nil || string(got) != "---\nname: review\n---" {
		t.Fatalf("session skill not forked: %v", err)
	}
}

func TestDraftRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	empty, err := s.GetDraft(ctx, connect.NewRequest(&sessionfilesv1.GetDraftRequest{ConversationId: "c-1"}))
	if err != nil || empty.Msg.GetDraft() != nil {
		t.Fatalf("no draft yet: %v %v", err, empty.Msg.GetDraft())
	}
	if _, err := s.PutDraft(ctx, connect.NewRequest(&sessionfilesv1.PutDraftRequest{ConversationId: "c-1", Draft: &sessionfilesv1.ComposerDraft{
		Text: "看 [pic_1]", AttachmentsJson: `[{"label":"pic_1"}]`, OptionsJson: `{"mode":"danger"}`,
	}})); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDraft(ctx, connect.NewRequest(&sessionfilesv1.GetDraftRequest{ConversationId: "c-1"}))
	if err != nil || got.Msg.GetDraft().GetText() != "看 [pic_1]" || got.Msg.GetDraft().GetOptionsJson() != `{"mode":"danger"}` {
		t.Fatalf("round trip: %v %+v", err, got.Msg.GetDraft())
	}
}
