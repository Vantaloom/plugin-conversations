package service

// 「导入已有会话」(L45) bookkeeping: which agent session became which Vantaloom conversation. An import is recorded
// "importing" before its first event is written and "done" after its last, so a second import of the same session
// opens the existing conversation, and a half-written one left by a host that died mid-import is removed before the
// session is imported again. One import of a session at a time (per-session lock); different sessions run in parallel.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/config"
)

type persistedImportedSessions struct {
	ByKey map[string]importedSessionRecord `json:"byKey"`
}

type importedSessionRecord struct {
	ConversationID   string `json:"conversationId"`
	Done             bool   `json:"done"`
	SourcePath       string `json:"sourcePath,omitempty"`
	ImportedAtUnixMs int64  `json:"importedAtUnixMs"`
	ImportedRounds   uint32 `json:"importedRounds,omitempty"`
	TotalRounds      uint32 `json:"totalRounds,omitempty"`
	Partial          bool   `json:"partial,omitempty"`
}

func openImportedSessions(path string) (*config.Store[persistedImportedSessions], error) {
	return config.OpenStore(path, persistedImportedSessions{ByKey: map[string]importedSessionRecord{}})
}

// importKey names an agent session: its adapter and its id (or, for a file with no id, the file).
func importKey(baseRuntimeID, sessionID, sourcePath string) string {
	base := strings.ToLower(strings.TrimSpace(baseRuntimeID))
	if id := strings.TrimSpace(sessionID); id != "" {
		return base + ":" + strings.ToLower(id)
	}
	return base + ":path:" + strings.ToLower(filepath.Clean(strings.TrimSpace(sourcePath)))
}

// lockImport serializes imports of one session.
func (h *Handler) lockImport(key string) func() {
	v, _ := h.importLocks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (h *Handler) importRecord(key string) (importedSessionRecord, bool) {
	if h.importedSessions == nil {
		return importedSessionRecord{}, false
	}
	st, _ := h.importedSessions.Get()
	rec, ok := st.ByKey[key]
	return rec, ok
}

func (h *Handler) putImportRecord(key string, rec *importedSessionRecord) error {
	if h.importedSessions == nil {
		return errors.New("the import ledger is not open")
	}
	_, _, err := h.importedSessions.Update(0, func(cur persistedImportedSessions) (persistedImportedSessions, error) {
		next := maps.Clone(cur.ByKey)
		if next == nil {
			next = map[string]importedSessionRecord{}
		}
		if rec == nil {
			delete(next, key)
		} else {
			next[key] = *rec
		}
		return persistedImportedSessions{ByKey: next}, nil
	})
	return err
}

// conversationOf reads a conversation; ok is false when it does not exist (deleted).
func (h *Handler) conversationOf(ctx context.Context, convID string) (*conversationsv1.ConversationItem, bool, error) {
	res, err := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return res.Msg.GetConversation(), res.Msg.GetConversation() != nil, nil
}

// existingImport is the conversation a finished earlier import of the session made, if it still exists. A record left
// "importing" (the host stopped mid-import) has its half-written conversation deleted and is dropped; so is a record
// whose conversation the user deleted.
func (h *Handler) existingImport(ctx context.Context, key string) (*conversationsv1.ConversationItem, importedSessionRecord, error) {
	rec, ok := h.importRecord(key)
	if !ok {
		return nil, importedSessionRecord{}, nil
	}
	if rec.Done {
		conv, exists, err := h.conversationOf(ctx, rec.ConversationID)
		if err != nil {
			return nil, importedSessionRecord{}, err
		}
		if exists {
			return conv, rec, nil
		}
	} else if err := h.deleteConversation(context.WithoutCancel(ctx), rec.ConversationID); err != nil {
		return nil, importedSessionRecord{}, fmt.Errorf("remove the half-imported conversation %s left by an earlier import: %w", rec.ConversationID, err)
	}
	return nil, importedSessionRecord{}, h.putImportRecord(key, nil)
}

func (h *Handler) deleteConversation(ctx context.Context, convID string) error {
	if strings.TrimSpace(convID) == "" {
		return nil
	}
	dCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := h.convClient.DeleteConversation(dCtx, connect.NewRequest(&conversationsv1.DeleteConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}

// importedRecords maps the sessions of a list page that were imported (and whose conversation still exists) to
// their ledger records. Each conversation is looked up once per call.
func (h *Handler) importedRecords(ctx context.Context, keys []string) (map[string]importedSessionRecord, error) {
	out := map[string]importedSessionRecord{}
	checked := map[string]bool{}
	for _, key := range keys {
		rec, ok := h.importRecord(key)
		if !ok || !rec.Done || strings.TrimSpace(rec.ConversationID) == "" {
			continue
		}
		exists, seen := checked[rec.ConversationID]
		if !seen {
			var err error
			_, exists, err = h.conversationOf(ctx, rec.ConversationID)
			if err != nil {
				return nil, err
			}
			checked[rec.ConversationID] = exists
		}
		if exists {
			out[key] = rec
		}
	}
	return out, nil
}

// conversationHasPostImportActivity reports whether an imported conversation already has live turns, active ACP
// sessions, or user-added rounds written after import — in which case re-importing a wider range must preserve it.
func (h *Handler) conversationHasPostImportActivity(ctx context.Context, conv *conversationsv1.ConversationItem) (bool, error) {
	if conv == nil {
		return false, nil
	}
	convID := strings.TrimSpace(conv.GetId())
	if convID == "" {
		return false, nil
	}
	if conv.GetRunning() || conv.GetPendingApproval() {
		return true, nil
	}
	h.sessMu.Lock()
	hasLiveSess := h.sessions[convID] != nil || h.launchCancels[convID] != nil
	h.sessMu.Unlock()
	if hasLiveSess {
		return true, nil
	}
	impPrefix := "imp-" + sanitizePathToken(convID) + "-"
	cursor := ""
	for {
		res, err := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: convID,
			Page:           &commonv1.PageRequest{Limit: 200, Cursor: cursor},
		}))
		if err != nil {
			if connect.CodeOf(err) == connect.CodeNotFound || connect.CodeOf(err) == connect.CodeUnimplemented {
				return false, nil
			}
			return false, err
		}
		for _, rs := range res.Msg.GetRounds() {
			rid := strings.TrimSpace(rs.GetRoundId())
			if rid != "" && !strings.HasPrefix(rid, impPrefix) {
				return true, nil
			}
		}
		if res.Msg.GetPageMeta() == nil || !res.Msg.GetPageMeta().GetHasMore() || res.Msg.GetPageMeta().GetNextCursor() == "" {
			break
		}
		cursor = res.Msg.GetPageMeta().GetNextCursor()
	}
	return false, nil
}
