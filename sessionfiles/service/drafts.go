package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/sdk/go/fsutil"
)

// The composer's draft (text, uploaded attachments, options) is written here as the user types, so switching
// conversations, closing the browser or restarting the backend never loses it.

const maxDraftBytes = 1 << 20

type diskDraft struct {
	Text            string `json:"text"`
	AttachmentsJSON string `json:"attachmentsJson,omitempty"`
	OptionsJSON     string `json:"optionsJson,omitempty"`
	UpdatedAtUnixMs int64  `json:"updatedAtUnixMs"`
}

func (s *Store) draftPath(convID string) (string, error) {
	dir, err := s.sessionDir(convID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, dirState, "draft.json"), nil
}

func (s *Store) GetDraft(_ context.Context, req *connect.Request[sessionfilesv1.GetDraftRequest]) (*connect.Response[sessionfilesv1.GetDraftResponse], error) {
	path, err := s.draftPath(req.Msg.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return connect.NewResponse(&sessionfilesv1.GetDraftResponse{}), nil
	}
	if err != nil {
		return nil, storeErr(err)
	}
	var d diskDraft
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, storeErr(fmt.Errorf("session-files: draft of %s is corrupt: %w", req.Msg.GetConversationId(), err))
	}
	return connect.NewResponse(&sessionfilesv1.GetDraftResponse{Draft: &sessionfilesv1.ComposerDraft{
		Text:            d.Text,
		AttachmentsJson: d.AttachmentsJSON,
		OptionsJson:     d.OptionsJSON,
		UpdatedAtUnixMs: d.UpdatedAtUnixMs,
	}}), nil
}

func (s *Store) PutDraft(_ context.Context, req *connect.Request[sessionfilesv1.PutDraftRequest]) (*connect.Response[sessionfilesv1.PutDraftResponse], error) {
	convID := req.Msg.GetConversationId()
	if _, err := s.ensureSession(convID); err != nil {
		return nil, storeErr(err)
	}
	path, _ := s.draftPath(convID)
	d := req.Msg.GetDraft()
	now := time.Now().UnixMilli()
	raw, err := json.Marshal(diskDraft{
		Text:            d.GetText(),
		AttachmentsJSON: d.GetAttachmentsJson(),
		OptionsJSON:     d.GetOptionsJson(),
		UpdatedAtUnixMs: now,
	})
	if err != nil {
		return nil, storeErr(err)
	}
	if len(raw) > maxDraftBytes {
		return nil, invalidArg(fmt.Errorf("session-files: draft is %d bytes, over the %d KiB limit", len(raw), maxDraftBytes>>10))
	}
	if err := fsutil.AtomicWriteFile(path, raw, false); err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.PutDraftResponse{UpdatedAtUnixMs: now}), nil
}
