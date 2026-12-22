package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
)

// fakeSessionFiles resolves conversation folders under a temp dir (other methods are not used by acp-host).
type fakeSessionFiles struct {
	session_filesv1connect.SessionFilesServiceClient
	root string
}

func testSessionFiles(t *testing.T) *fakeSessionFiles {
	t.Helper()
	return &fakeSessionFiles{root: t.TempDir()}
}

func (f *fakeSessionFiles) ResolveSession(_ context.Context, req *connect.Request[sessionfilesv1.ResolveSessionRequest]) (*connect.Response[sessionfilesv1.ResolveSessionResponse], error) {
	dir := filepath.Join(f.root, req.Msg.GetConversationId())
	scratch := filepath.Join(dir, "scratchpad")
	if err := os.MkdirAll(filepath.Join(scratch, "downloads"), 0o755); err != nil {
		return nil, err
	}
	return connect.NewResponse(&sessionfilesv1.ResolveSessionResponse{Paths: &sessionfilesv1.SessionPaths{
		ConversationId: req.Msg.GetConversationId(),
		Root:           dir,
		Scratchpad:     scratch,
		Artifacts:      filepath.Join(scratch, "artifacts"),
		Downloads:      filepath.Join(scratch, "downloads"),
		Capabilities:   filepath.Join(dir, "capabilities"),
	}}), nil
}
