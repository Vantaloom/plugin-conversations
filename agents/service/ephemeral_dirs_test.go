package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vantaloom.dev/sdk/go/proc"
)

// Session temp dirs are deleted when their session ends; when acp-host died without closing them (a kernel restart),
// the next acp-host deletes them on start — unless their owner is still running (hot swap).
func TestEphemeralDirsAreRemovedOnCloseAndAfterAnUncleanExit(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "ephemeral-dirs.json")
	mk := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(p, "app"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "app", "transcript.jsonl"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}

	d, err := openEphemeralDirs(ledger)
	if err != nil {
		t.Fatal(err)
	}
	closed := mk("sess-closed")
	d.track([]string{closed, ""})
	if err := d.remove([]string{closed}); err != nil || exists(closed) {
		t.Fatalf("closed session: err=%v, still there=%v", err, exists(closed))
	}

	// An acp-host that was killed: its directory stays recorded under its (now dead) pid.
	orphan := mk("sess-orphan")
	d.track([]string{orphan})
	if _, _, err := d.store.Update(0, func(cur ephemeralDirsState) (ephemeralDirsState, error) {
		next := cloneDirs(cur.Dirs)
		next[orphan] = deadPID(t)
		return ephemeralDirsState{Dirs: next}, nil
	}); err != nil {
		t.Fatal(err)
	}
	// A live owner (this process, e.g. the old instance during a hot swap) keeps its directory.
	live := mk("sess-live")
	d.track([]string{live})

	next, err := openEphemeralDirs(ledger)
	if err != nil {
		t.Fatal(err)
	}
	next.self = -1 // the new instance is another process
	next.sweepOrphans()
	if exists(orphan) {
		t.Fatal("the dead owner's directory must be removed on start")
	}
	if !exists(live) {
		t.Fatal("a running owner's directory must be kept")
	}
	cur, _ := next.store.Get()
	if _, ok := cur.Dirs[orphan]; ok {
		t.Fatalf("the removed directory must leave the ledger: %v", cur.Dirs)
	}
	if _, ok := cur.Dirs[live]; !ok {
		t.Fatalf("the kept directory must stay recorded: %v", cur.Dirs)
	}
}

// deadPID is the pid of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := proc.Start(context.Background(), proc.Spec{Path: exe, Args: []string{"-test.run=^$"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Wait()
	return p.PID()
}
