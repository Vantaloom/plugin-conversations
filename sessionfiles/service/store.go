package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"connectrpc.com/connect"

	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
)

// Store is the SessionFilesService handler.
type Store struct {
	session_filesv1connect.UnimplementedSessionFilesServiceHandler

	root         string // <data>/session-files
	sessionsRoot string
	conv         conversationsv1connect.ConversationsServiceClient // for orphan detection (nil in tests without it)
	capOwners    sync.Map                                          // conversationId -> whose capabilities/ it uses (capabilities_owner.go)

	uploadsMu sync.Mutex
	uploads   map[string]*upload

	history *FileHistory // set by NewFileHistory; dropped ledgers on delete, GC after pruning
}

func NewStore(dataDir string, conv conversationsv1connect.ConversationsServiceClient) (*Store, error) {
	root := filepath.Join(dataDir, "session-files")
	sessions := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		root:         root,
		sessionsRoot: sessions,
		conv:         conv,
		uploads:      map[string]*upload{},
	}
	// usage.json was the old storage index (replaced by storage.usage.session-files, L53).
	_ = os.Remove(filepath.Join(root, "usage.json"))
	return s, nil
}

func invalidArg(err error) error {
	return connect.NewError(connect.CodeInvalidArgument, err)
}

func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrInvalidConversationID), errors.Is(err, errBadUpload):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errUploadNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}

func (s *Store) ResolveSession(ctx context.Context, req *connect.Request[sessionfilesv1.ResolveSessionRequest]) (*connect.Response[sessionfilesv1.ResolveSessionResponse], error) {
	p, err := s.ensureSession(req.Msg.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	// A sub-agent uses its caller's session-level skills, memory and MCP servers (capabilities_owner.go).
	if owner := s.capabilitiesOwner(ctx, req.Msg.GetConversationId()); owner != strings.TrimSpace(req.Msg.GetConversationId()) {
		op, err := s.ensureSession(owner)
		if err != nil {
			return nil, storeErr(err)
		}
		p.Capabilities = op.GetCapabilities()
	}
	return connect.NewResponse(&sessionfilesv1.ResolveSessionResponse{Paths: p}), nil
}

// DeleteSession removes a conversation's folder. With keep_in_use (the conversation's terminals live on after it, L62)
// what a process still holds stays and is listed — the folder is then an orphan the storage page shows and cleans
// later (L53); without it a folder that cannot be removed fails the delete.
func (s *Store) DeleteSession(_ context.Context, req *connect.Request[sessionfilesv1.DeleteSessionRequest]) (*connect.Response[sessionfilesv1.DeleteSessionResponse], error) {
	convID := req.Msg.GetConversationId()
	dir, err := s.sessionDir(convID)
	if err != nil {
		return nil, storeErr(err)
	}
	s.cancelUploadsOf(convID)
	size, _, _ := dirSize(dir)
	var kept []string
	if err := removeConversationFolder(dir); err != nil {
		if !req.Msg.GetKeepInUse() {
			return nil, storeErr(err)
		}
		if kept, err = remainingLeaves(dir, 20); err != nil {
			return nil, storeErr(fmt.Errorf("list what stayed of %s: %w", dir, err))
		}
		log.Printf("[session-files] conversation %s deleted; still in use, kept: %s", convID, strings.Join(kept, ", "))
	}
	if s.history != nil {
		s.history.forget(convID)
	}
	left, _, _ := dirSize(dir)
	return connect.NewResponse(&sessionfilesv1.DeleteSessionResponse{FreedBytes: size - min(size, left), KeptPaths: kept}), nil
}

// remainingLeaves lists what is left under dir after a partial removal: the files and empty folders at the ends of
// the tree (at most limit; the last entry then says how many more).
func remainingLeaves(dir string, limit int) ([]string, error) {
	var out []string
	more := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			entries, err := os.ReadDir(path)
			if err != nil || len(entries) > 0 {
				return err
			}
		}
		if len(out) < limit {
			out = append(out, path)
		} else {
			more++
		}
		return nil
	})
	if more > 0 {
		out = append(out, fmt.Sprintf("(%d more)", more))
	}
	return out, err
}
