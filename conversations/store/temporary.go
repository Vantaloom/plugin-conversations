package store

import (
	"errors"
	"strings"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/convlife"
)

// Temporary conversations (L65): the store keeps the mark and the clock on the conversation record; the cleanup itself
// is the temporary-conversations plugin's. Spec: docs/research/v3-roadmap-2026-12/L65-temporary-conversations-should.md.

// ErrTemporaryNotExpired: a delete meant for an expired temporary conversation found it no longer is one — the user
// sent a prompt since, or made it permanent.
var ErrTemporaryNotExpired = errors.New("store: the conversation is no longer an expired temporary conversation")

// isUserPromptSource reports whether a user turn with this source is a prompt the user sent: typed and sent, sent from
// the inbox right away (nudge), or the user's own inbox message handed to the agent (scheduled / interjection). A
// sub-agent's prompt is not.
func isUserPromptSource(source string) bool {
	switch strings.TrimSpace(source) {
	case "", "user", "nudge", QueuedKindScheduled, QueuedKindInterjection:
		return true
	}
	return false
}

// noteUserPromptLocked records that the user sent a prompt at now: the temporary-conversation clock restarts and a
// cleanup failure noted on the conversation no longer applies. Every conversation records it, temporary or not.
// Caller holds ce.mu for writing.
func noteUserPromptLocked(h *conversationsv1.ConversationItem, now int64) {
	h.LastUserPromptAtUnixMs = now
	h.TemporaryCleanupError = ""
}

// noteUserPrompt is noteUserPromptLocked for a conversation not locked by the caller (the manifest is flushed later).
func (e *Engine) noteUserPrompt(convID string) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	if !ce.deleted {
		noteUserPromptLocked(ce.header, time.Now().UnixMilli())
		ce.header.Revision++
		ce.dirtyManifest = true
	}
	ce.mu.Unlock()
	ce.writeMu.Unlock()
}

// applyTemporaryUpdateLocked applies an UpdateConversation's temporary fields. Made permanent: the clock and a noted
// cleanup failure go. Marked temporary: the clock starts now. A cleanup failure is only noted on a temporary
// conversation. Caller holds ce.mu for writing.
func applyTemporaryUpdateLocked(h *conversationsv1.ConversationItem, req *conversationsv1.UpdateConversationRequest, now int64) {
	if req.Temporary != nil {
		was := h.GetTemporary()
		h.Temporary = req.GetTemporary()
		switch {
		case !h.Temporary:
			h.TemporarySinceUnixMs = 0
			h.TemporaryCleanupError = ""
		case !was:
			h.TemporarySinceUnixMs = now
		}
	}
	if req.TemporaryCleanupError != nil {
		reason := strings.TrimSpace(req.GetTemporaryCleanupError())
		if reason == "" || h.GetTemporary() {
			h.TemporaryCleanupError = reason
		}
	}
}

// DeleteExpiredTemporary deletes a temporary conversation whose clock started no later than cutoff (Unix ms), checking
// that under the conversation's write lock and holding it to the end: a prompt that arrives meanwhile waits and then
// finds the conversation gone, instead of landing in one that is being deleted. No longer expired (a prompt came in
// just before, or it was made permanent) → ErrTemporaryNotExpired and nothing is deleted. Nothing is kept: whatever
// cannot be removed fails the delete (the cleanup only deletes conversations with nothing left running).
func (e *Engine) DeleteExpiredTemporary(id string, cutoff int64) (bool, error) {
	deleted, _, err := e.deleteConversation(id, false, func(h *conversationsv1.ConversationItem) error {
		if !convlife.TemporaryExpiredBy(h, cutoff) {
			return ErrTemporaryNotExpired
		}
		return nil
	})
	return deleted, err
}
