// Package service implements builtin.session-files: one folder per conversation (scratchpad with artifacts and
// downloads, persisted composer state), forked and deleted together with the conversation, plus storage usage.
package service

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// Layout of one session folder (under <data>/session-files/sessions/<bucket>/<conversation id>/).
const (
	dirScratchpad = "scratchpad"
	dirArtifacts  = "artifacts" // inside scratchpad
	dirDownloads  = "downloads" // inside scratchpad
	dirState      = "state"
	dirHistory    = "history"
	// Session-level skills / memory / MCP servers; the files inside belong to builtin.agent-skills / -memory / -mcp.
	dirCapabilities = "capabilities"
	dirUploading    = ".uploading" // inside downloads: parts of uploads in progress
)

var ErrInvalidConversationID = errors.New("session-files: invalid conversation id")

// validConversationID keeps ids to a safe filename alphabet so they can never escape the sessions root.
func validConversationID(id string) error {
	if id == "" || len(id) > 200 || id == "." || id == ".." {
		return ErrInvalidConversationID
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return fmt.Errorf("%w: %q", ErrInvalidConversationID, id)
		}
	}
	return nil
}

func bucketOf(id string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return fmt.Sprintf("%02x", h.Sum32()&0xff)
}

// sessionDir is the folder of one conversation (not created).
func (s *Store) sessionDir(convID string) (string, error) {
	if err := validConversationID(convID); err != nil {
		return "", err
	}
	return filepath.Join(s.sessionsRoot, bucketOf(convID), convID), nil
}

func pathsFor(convID, dir string) *sessionfilesv1.SessionPaths {
	scratch := filepath.Join(dir, dirScratchpad)
	return &sessionfilesv1.SessionPaths{
		ConversationId: convID,
		Root:           dir,
		Scratchpad:     scratch,
		Artifacts:      filepath.Join(scratch, dirArtifacts),
		Downloads:      filepath.Join(scratch, dirDownloads),
		Capabilities:   filepath.Join(dir, dirCapabilities),
	}
}

// ensureSession creates the session folder skeleton if missing and returns its paths.
func (s *Store) ensureSession(convID string) (*sessionfilesv1.SessionPaths, error) {
	dir, err := s.sessionDir(convID)
	if err != nil {
		return nil, err
	}
	p := pathsFor(convID, dir)
	for _, d := range []string{p.GetArtifacts(), p.GetDownloads(), filepath.Join(dir, dirState), filepath.Join(dir, dirHistory), p.GetCapabilities()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("session-files: create %s: %w", d, err)
		}
	}
	return p, nil
}

// insideDir reports whether path is dir itself or below it (both cleaned, absolute).
func insideDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
