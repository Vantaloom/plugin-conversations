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
	"time"

	"vantaloom.dev/sdk/go/convlife"
)

// Each conversation's agent runs with a runtime data dir of its own (acp-runtimes/<conversation>, session_spawn.go:
// isolated Claude Code config, Codex homes, adapter state). Deleting the conversation deletes it (R14 — it used to stay:
// 281 dirs, 157 MB of deleted test conversations had piled up). Dirs of conversations deleted while acp-host was not
// running go at the next start, once the whole conversation list has been read; a list that cannot be read removes
// nothing, and neither a live session's dir nor one touched after the list was read is ever removed.

func (h *Handler) runtimeDirOf(convID string) string {
	return filepath.Join(h.dataDir, "acp-runtimes", sanitizePathToken(convID))
}

// removeRuntimeDir retries for a moment: Windows keeps the files of a process that just exited locked briefly.
func removeRuntimeDir(dir string) error {
	var last error
	for range 15 {
		if last = os.RemoveAll(dir); last == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("remove the agent's runtime folder %s: %w", dir, last)
}

// sweepOrphanRuntimeDirs removes the runtime dirs of conversations that no longer exist (run once at start).
func (h *Handler) sweepOrphanRuntimeDirs() {
	if h.convClient == nil {
		return
	}
	root := filepath.Join(h.dataDir, "acp-runtimes")
	var existing map[string]bool
	var listedAt time.Time
	for attempt := 0; ; attempt++ {
		listedAt = time.Now()
		ids, err := convlife.AllConversationIDs(context.Background(), h.convClient)
		if err == nil {
			existing = ids
			break
		}
		if attempt >= 24 {
			log.Printf("acp-host: runtime folders of deleted conversations not swept, the conversation list stays unreadable: %v", err)
			return
		}
		time.Sleep(5 * time.Second) // the conversations plugin may still be starting
	}
	keep := map[string]bool{}
	for id := range existing {
		keep[sanitizePathToken(id)] = true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("acp-host: read %s: %v", root, err)
		}
		return
	}
	for _, e := range entries {
		name := e.Name()
		// Probe and quota dirs ("_probe_models_…", "_quota_…") are removed by their own code.
		if !e.IsDir() || keep[name] || strings.HasPrefix(name, "_") || h.liveSession(name) != nil {
			continue
		}
		if info, err := e.Info(); err != nil || !info.ModTime().Before(listedAt.Add(-time.Minute)) {
			continue
		}
		if err := removeRuntimeDir(filepath.Join(root, name)); err != nil {
			log.Printf("acp-host: %v", err)
		}
	}
}
