package service

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"time"

	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/proc"
)

// Temp directories a launch plan hands over to be deleted when the session ends (EphemeralCleanupPaths: an Antigravity
// session's --gemini-dir / --app-data-dir under ~/.vantaloom-agy, an unbound conversation's scratch cwd). They hold
// transcripts and session databases, so they must not outlive their session — also when acp-host is killed (a kernel
// restart) and closeNow never runs. A ledger (acp-host/ephemeral-dirs.json) records each one with the pid of the
// acp-host that owns it; on start, every directory whose owner is gone is removed. An owner still alive (the old
// instance during a hot swap) keeps its directories.

type ephemeralDirsState struct {
	// Dirs maps a directory to the pid of the acp-host that owns it.
	Dirs map[string]int `json:"dirs"`
}

type ephemeralDirs struct {
	store *config.Store[ephemeralDirsState]
	self  int
}

func openEphemeralDirs(path string) (*ephemeralDirs, error) {
	st, err := config.OpenStore(path, ephemeralDirsState{Dirs: map[string]int{}})
	if err != nil {
		return nil, fmt.Errorf("open ephemeral dir ledger: %w", err)
	}
	return &ephemeralDirs{store: st, self: os.Getpid()}, nil
}

// track records directories this acp-host will delete when their session ends.
func (d *ephemeralDirs) track(paths []string) {
	paths = nonEmpty(paths)
	if d == nil || len(paths) == 0 {
		return
	}
	if _, _, err := d.store.Update(0, func(cur ephemeralDirsState) (ephemeralDirsState, error) {
		next := cloneDirs(cur.Dirs)
		for _, p := range paths {
			next[p] = d.self
		}
		return ephemeralDirsState{Dirs: next}, nil
	}); err != nil {
		log.Printf("[acp-host] ephemeral dir ledger: %v", err)
	}
}

// remove deletes the directories (retrying while a just-exited process still holds files, as Windows does for a
// moment) and drops the deleted ones from the ledger; what could not be deleted stays recorded for the next start and
// is returned as the error.
func (d *ephemeralDirs) remove(paths []string) error {
	paths = nonEmpty(paths)
	var errs []error
	var gone []string
	for _, p := range paths {
		if err := removeDirPatiently(p); err != nil {
			errs = append(errs, err)
			continue
		}
		gone = append(gone, p)
	}
	if d != nil && len(gone) > 0 {
		if _, _, err := d.store.Update(0, func(cur ephemeralDirsState) (ephemeralDirsState, error) {
			next := cloneDirs(cur.Dirs)
			for _, p := range gone {
				delete(next, p)
			}
			return ephemeralDirsState{Dirs: next}, nil
		}); err != nil {
			errs = append(errs, fmt.Errorf("ephemeral dir ledger: %w", err))
		}
	}
	return errors.Join(errs...)
}

// sweepOrphans deletes the recorded directories of acp-host instances that are no longer running.
func (d *ephemeralDirs) sweepOrphans() {
	if d == nil {
		return
	}
	cur, _ := d.store.Get()
	var orphans []string
	for p, owner := range cur.Dirs {
		if owner != d.self && !proc.Alive(owner) {
			orphans = append(orphans, p)
		}
	}
	if err := d.remove(orphans); err != nil {
		log.Printf("[acp-host] leftover session temp dirs: %v", err)
	} else if len(orphans) > 0 {
		log.Printf("[acp-host] removed %d leftover session temp dir(s)", len(orphans))
	}
}

// removeDirPatiently is os.RemoveAll with a few short retries: right after a process tree exits, Windows can still
// refuse to delete files it had open.
func removeDirPatiently(path string) error {
	var err error
	for attempt := range 8 {
		err = os.RemoveAll(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
	}
	return fmt.Errorf("remove %s: %w", path, err)
}

func nonEmpty(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

func cloneDirs(m map[string]int) map[string]int {
	next := make(map[string]int, len(m))
	for k, v := range m {
		next[k] = v
	}
	return next
}
