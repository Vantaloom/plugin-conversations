package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// ForkSession gives the fork its own copy of the source's session folder. The user's attachments (downloads/)
// are read-only and hard-linked, so they take no extra space; the agent's own working files are copied (the
// fork may change them independently); the file history ledger is copied (its content objects are shared in the
// global store); the session-level skills / memory / MCP servers (capabilities/) are copied. Composer state is not
// carried over — the fork starts with an empty composer.
func (s *Store) ForkSession(_ context.Context, req *connect.Request[sessionfilesv1.ForkSessionRequest]) (*connect.Response[sessionfilesv1.ForkSessionResponse], error) {
	srcDir, err := s.sessionDir(req.Msg.GetSourceConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	dstID := req.Msg.GetTargetConversationId()
	dstDir, err := s.sessionDir(dstID)
	if err != nil {
		return nil, storeErr(err)
	}
	if _, err := os.Stat(dstDir); err == nil {
		return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("session-files: %s already has a folder", dstID))
	}
	paths, err := s.ensureSession(dstID)
	if err != nil {
		return nil, storeErr(err)
	}
	var copied, linked uint64
	if _, err := os.Stat(srcDir); err == nil {
		srcPaths := pathsFor(req.Msg.GetSourceConversationId(), srcDir)
		c, l, err := copyTree(srcPaths.GetScratchpad(), paths.GetScratchpad(), srcPaths.GetDownloads())
		if err != nil {
			_ = removeAllWritable(dstDir)
			return nil, storeErr(fmt.Errorf("session-files: fork scratchpad: %w", err))
		}
		copied, linked = c, l
		c, _, err = copyTree(filepath.Join(srcDir, dirHistory), filepath.Join(dstDir, dirHistory), "")
		if err != nil {
			_ = removeAllWritable(dstDir)
			return nil, storeErr(fmt.Errorf("session-files: fork history: %w", err))
		}
		copied += c
		c, _, err = copyTree(srcPaths.GetCapabilities(), paths.GetCapabilities(), "")
		if err != nil {
			_ = removeAllWritable(dstDir)
			return nil, storeErr(fmt.Errorf("session-files: fork capabilities: %w", err))
		}
		copied += c
	}
	return connect.NewResponse(&sessionfilesv1.ForkSessionResponse{Paths: paths, CopiedBytes: copied, LinkedBytes: linked}), nil
}

// copyTree copies src into dst. Files under linkUnder (the read-only attachments) are hard-linked when the
// filesystem allows it (same volume); otherwise copied. In-progress upload parts are skipped.
func copyTree(src, dst, linkUnder string) (copied, linked uint64, err error) {
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) && path == src {
				return filepath.SkipDir
			}
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if filepath.Base(src) == dirHistory && (rel == "rollback-pending.json" || rel == "undo-state.json") {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == dirUploading {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil // symlinks and devices are not carried over
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if linkUnder != "" && insideDir(path, linkUnder) {
			if err := os.Link(path, target); err == nil {
				linked += uint64(info.Size())
				return nil
			} else if !errors.Is(err, os.ErrExist) && !isCrossDeviceOrUnsupported(err) {
				return err
			}
		}
		if err := copyFile(path, target, info.Mode()); err != nil {
			return err
		}
		copied += uint64(info.Size())
		return nil
	})
	return copied, linked, err
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cErr := io.Copy(out, in)
	clErr := out.Close()
	if cErr != nil {
		return cErr
	}
	if clErr != nil {
		return clErr
	}
	if mode&0o200 == 0 {
		return os.Chmod(dst, 0o444)
	}
	return nil
}

// removeConversationFolder deletes a conversation's folder, retrying for a moment: Windows keeps the files of a
// process that just exited (a terminal or command closed right before the delete) locked briefly.
func removeConversationFolder(dir string) error {
	var last error
	for range removeAttempts {
		if last = removeTree(dir); last == nil {
			return nil
		}
		time.Sleep(removeRetryDelay)
	}
	return last
}

// The folder removal and its retries (tests make a removal fail without holding a real process).
var (
	removeTree       = removeAllWritable
	removeAttempts   = 15
	removeRetryDelay = 200 * time.Millisecond
)

// removeAllWritable deletes a tree, first clearing the read-only flag that attachments carry (Windows refuses
// to delete read-only files).
func removeAllWritable(dir string) error {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, iErr := d.Info(); iErr == nil && info.Mode()&0o200 == 0 {
				_ = os.Chmod(path, 0o644)
			}
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// dirSize sums regular file sizes under dir.
func dirSize(dir string) (bytes uint64, files uint64, err error) {
	err = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.Type().IsRegular() {
			if info, iErr := d.Info(); iErr == nil {
				bytes += uint64(info.Size())
				files++
			}
		}
		return nil
	})
	return bytes, files, err
}
