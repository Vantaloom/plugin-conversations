package service

import (
	"path/filepath"
	"sync"
	"time"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
)

// Real file changes of a tool call: the capability that did the write (or the command snapshot) returns the
// before / after diff it recorded in the conversation's file history. They arrive with the MCP result, a moment
// before the agent reports the call finished; the projector then puts them on the tool event instead of the diff
// rebuilt from the call's arguments (whose line numbers are relative to a snippet).

const toolChangesTTL = 10 * time.Minute

type toolChangesEntry struct {
	changes []*harnessv1.CapabilityToolFileChange
	at      time.Time
}

type toolChangeStash struct {
	mu      sync.Mutex
	entries map[string]toolChangesEntry // conversation id + "\x00" + tool call id
}

func toolChangeKey(convID, callID string) string { return convID + "\x00" + callID }

func (t *toolChangeStash) put(convID, callID string, changes []*harnessv1.CapabilityToolFileChange) {
	if convID == "" || callID == "" || len(changes) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = map[string]toolChangesEntry{}
	}
	now := time.Now()
	for k, e := range t.entries {
		if now.Sub(e.at) > toolChangesTTL {
			delete(t.entries, k)
		}
	}
	t.entries[toolChangeKey(convID, callID)] = toolChangesEntry{changes: changes, at: now}
}

func (t *toolChangeStash) get(convID, callID string, consume bool) []*harnessv1.CapabilityToolFileChange {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := toolChangeKey(convID, callID)
	e, ok := t.entries[k]
	if ok && consume {
		delete(t.entries, k)
	}
	return e.changes
}

// applyRealChanges replaces the argument-based files / diff of a tool event with the recorded changes, if any.
// final consumes the entry (the call is done; later updates of it carry nothing new).
func (h *Handler) applyRealChanges(convID, callID string, ev *harness.AssimilatedToolEvent, final bool) {
	changes := h.toolChanges.get(convID, callID, final)
	if len(changes) == 0 {
		return
	}
	files := make([]harness.AssimilatedFile, 0, len(changes))
	totalAdd, totalDel := 0, 0
	for _, c := range changes {
		add, del := int(c.GetAdditions()), int(c.GetDeletions())
		totalAdd += add
		totalDel += del
		files = append(files, harness.AssimilatedFile{
			ID:         c.GetMutationId() + ":" + c.GetPath(),
			Name:       filepath.Base(c.GetPath()),
			Path:       c.GetPath(),
			Diff:       c.GetUnifiedDiff(),
			Kind:       c.GetKind(),
			Additions:  &add,
			Deletions:  &del,
			MutationID: c.GetMutationId(),
		})
	}
	ev.Files = files
	ev.PrimaryDiff = files[0].Diff
	ev.TotalAdditions = &totalAdd
	ev.TotalDeletions = &totalDel
}
