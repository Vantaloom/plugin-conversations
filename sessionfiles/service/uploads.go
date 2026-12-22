package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // image.DecodeConfig for attachment dimensions
	_ "image/jpeg" // image.DecodeConfig for attachment dimensions
	_ "image/png"  // image.DecodeConfig for attachment dimensions
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// Attachments go straight into the conversation's downloads/ while the user is still writing the message (paste,
// drop, the + button); removing the token or the chip deletes the file again. Uploads are chunked so the
// workbench shows progress and can cancel; a part file lives in downloads/.uploading until the size checks out.

const (
	maxUploadBytes   = 512 << 20
	uploadChunkBytes = 4 << 20
	maxReadDownload  = 32 << 20
)

var (
	errBadUpload      = errors.New("session-files: bad upload")
	errUploadNotFound = errors.New("session-files: upload not found")
)

type upload struct {
	id        string
	convID    string
	fileName  string
	finalPath string
	partPath  string
	size      uint64
	received  uint64
	mimeType  string
}

// safeFileName keeps the user's file name readable but valid on every OS.
func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20, strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	if out == "" || out == "." || out == ".." {
		return "file"
	}
	if len(out) > 180 {
		ext := filepath.Ext(out)
		out = out[:180-len(ext)] + ext
	}
	return out
}

// reserveName picks name, name-2.ext, name-3.ext… not taken on disk nor by an upload in progress. Caller holds uploadsMu.
func (s *Store) reserveName(downloads, convID, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		candidate := name
		if i > 1 {
			candidate = stem + "-" + strconv.Itoa(i) + ext
		}
		if _, err := os.Lstat(filepath.Join(downloads, candidate)); err == nil {
			continue
		}
		taken := false
		for _, u := range s.uploads {
			if u.convID == convID && strings.EqualFold(u.fileName, candidate) {
				taken = true
				break
			}
		}
		if !taken {
			return candidate
		}
	}
}

func newUploadID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Store) BeginUpload(_ context.Context, req *connect.Request[sessionfilesv1.BeginUploadRequest]) (*connect.Response[sessionfilesv1.BeginUploadResponse], error) {
	m := req.Msg
	if m.GetSize() > maxUploadBytes {
		return nil, invalidArg(fmt.Errorf("%w: %d bytes is over the %d MiB limit", errBadUpload, m.GetSize(), maxUploadBytes>>20))
	}
	paths, err := s.ensureSession(m.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	partDir := filepath.Join(paths.GetDownloads(), dirUploading)
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		return nil, storeErr(err)
	}
	id := newUploadID()
	s.uploadsMu.Lock()
	name := s.reserveName(paths.GetDownloads(), m.GetConversationId(), safeFileName(m.GetName()))
	u := &upload{
		id:        id,
		convID:    m.GetConversationId(),
		fileName:  name,
		finalPath: filepath.Join(paths.GetDownloads(), name),
		partPath:  filepath.Join(partDir, id+".part"),
		size:      m.GetSize(),
		mimeType:  strings.TrimSpace(m.GetMimeType()),
	}
	s.uploads[id] = u
	s.uploadsMu.Unlock()
	f, err := os.OpenFile(u.partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		s.dropUpload(id)
		return nil, storeErr(err)
	}
	_ = f.Close()
	return connect.NewResponse(&sessionfilesv1.BeginUploadResponse{
		UploadId:   id,
		FileName:   name,
		Path:       u.finalPath,
		ChunkBytes: uploadChunkBytes,
	}), nil
}

func (s *Store) lookupUpload(convID, id string) (*upload, error) {
	s.uploadsMu.Lock()
	defer s.uploadsMu.Unlock()
	u := s.uploads[id]
	if u == nil || u.convID != convID {
		return nil, errUploadNotFound
	}
	return u, nil
}

func (s *Store) dropUpload(id string) *upload {
	s.uploadsMu.Lock()
	defer s.uploadsMu.Unlock()
	u := s.uploads[id]
	delete(s.uploads, id)
	return u
}

func (s *Store) UploadChunk(_ context.Context, req *connect.Request[sessionfilesv1.UploadChunkRequest]) (*connect.Response[sessionfilesv1.UploadChunkResponse], error) {
	m := req.Msg
	u, err := s.lookupUpload(m.GetConversationId(), m.GetUploadId())
	if err != nil {
		return nil, storeErr(err)
	}
	data := m.GetData()
	switch {
	case len(data) > uploadChunkBytes:
		return nil, invalidArg(fmt.Errorf("%w: chunk of %d bytes is over %d", errBadUpload, len(data), uploadChunkBytes))
	case m.GetOffset() != u.received:
		return nil, invalidArg(fmt.Errorf("%w: chunk at %d, expected %d", errBadUpload, m.GetOffset(), u.received))
	case u.received+uint64(len(data)) > u.size:
		return nil, invalidArg(fmt.Errorf("%w: more bytes than the declared %d", errBadUpload, u.size))
	}
	f, err := os.OpenFile(u.partPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, storeErr(err)
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr != nil {
		return nil, storeErr(wErr)
	}
	if cErr != nil {
		return nil, storeErr(cErr)
	}
	u.received += uint64(len(data))
	return connect.NewResponse(&sessionfilesv1.UploadChunkResponse{Received: u.received}), nil
}

func (s *Store) FinishUpload(_ context.Context, req *connect.Request[sessionfilesv1.FinishUploadRequest]) (*connect.Response[sessionfilesv1.FinishUploadResponse], error) {
	m := req.Msg
	u, err := s.lookupUpload(m.GetConversationId(), m.GetUploadId())
	if err != nil {
		return nil, storeErr(err)
	}
	info, err := os.Stat(u.partPath)
	if err != nil {
		return nil, storeErr(err)
	}
	if uint64(info.Size()) != u.size || u.received != u.size {
		// A truncated upload must never look like a success.
		s.dropUpload(u.id)
		_ = os.Remove(u.partPath)
		return nil, invalidArg(fmt.Errorf("%w: got %d of %d bytes", errBadUpload, info.Size(), u.size))
	}
	if err := os.Rename(u.partPath, u.finalPath); err != nil {
		return nil, storeErr(err)
	}
	s.dropUpload(u.id)
	// Attachments are what the user sent: read-only (the agent copies them into the scratchpad to change them),
	// which also makes hard-linking them into forks safe.
	if err := os.Chmod(u.finalPath, 0o444); err != nil {
		return nil, storeErr(err)
	}
	file, err := describeFile(u.finalPath, u.mimeType)
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.FinishUploadResponse{File: file}), nil
}

func describeFile(path, mimeType string) (*sessionfilesv1.UploadedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return nil, err
	}
	if mimeType == "" {
		mimeType = mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	}
	out := &sessionfilesv1.UploadedFile{
		FileName: filepath.Base(path),
		Path:     path,
		Size:     uint64(size),
		MimeType: mimeType,
		Sha256:   hex.EncodeToString(h.Sum(nil)),
	}
	if strings.HasPrefix(mimeType, "image/") {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				out.Width, out.Height = uint32(cfg.Width), uint32(cfg.Height)
			}
		}
	}
	return out, nil
}

func (s *Store) DeleteUpload(_ context.Context, req *connect.Request[sessionfilesv1.DeleteUploadRequest]) (*connect.Response[sessionfilesv1.DeleteUploadResponse], error) {
	m := req.Msg
	if id := strings.TrimSpace(m.GetUploadId()); id != "" {
		u, err := s.lookupUpload(m.GetConversationId(), id)
		if err == nil {
			s.dropUpload(u.id)
			_ = os.Remove(u.partPath)
			return connect.NewResponse(&sessionfilesv1.DeleteUploadResponse{}), nil
		}
		if m.GetFileName() == "" {
			return nil, storeErr(err)
		}
	}
	path, err := s.downloadPath(m.GetConversationId(), m.GetFileName())
	if err != nil {
		return nil, storeErr(err)
	}
	_ = os.Chmod(path, 0o644)
	if err := os.Remove(path); err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.DeleteUploadResponse{}), nil
}

// downloadPath resolves a file directly inside the conversation's downloads (no subpaths, no escaping).
func (s *Store) downloadPath(convID, fileName string) (string, error) {
	dir, err := s.sessionDir(convID)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(fileName)
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("%w: file name %q", errBadUpload, fileName)
	}
	return filepath.Join(pathsFor(convID, dir).GetDownloads(), name), nil
}

func (s *Store) ReadDownload(_ context.Context, req *connect.Request[sessionfilesv1.ReadDownloadRequest]) (*connect.Response[sessionfilesv1.ReadDownloadResponse], error) {
	path, err := s.downloadPath(req.Msg.GetConversationId(), req.Msg.GetFileName())
	if err != nil {
		return nil, storeErr(err)
	}
	limit := int64(req.Msg.GetMaxBytes())
	if limit <= 0 || limit > maxReadDownload {
		limit = maxReadDownload
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, storeErr(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, storeErr(err)
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	return connect.NewResponse(&sessionfilesv1.ReadDownloadResponse{
		Data:      data,
		MimeType:  mime.TypeByExtension(strings.ToLower(filepath.Ext(path))),
		Truncated: truncated,
	}), nil
}

// cancelUploadsOf drops the in-progress uploads of a conversation (it is being deleted).
func (s *Store) cancelUploadsOf(convID string) {
	s.uploadsMu.Lock()
	var parts []string
	for id, u := range s.uploads {
		if u.convID == convID {
			parts = append(parts, u.partPath)
			delete(s.uploads, id)
		}
	}
	s.uploadsMu.Unlock()
	for _, p := range parts {
		_ = os.Remove(p)
	}
}
