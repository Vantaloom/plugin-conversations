package service

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/proc"
)

// A conversation's next agent process starts only when its last one has exited.
func TestTheNextAgentWaitsForTheLastToExit(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	spec := proc.Spec{Path: "sleep", Args: []string{"30"}}
	if runtime.GOOS == "windows" {
		spec = proc.Spec{Path: "cmd.exe", Args: []string{"/d", "/c", "ping -n 30 127.0.0.1 >NUL"}}
	}
	mp, err := proc.Start(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mp.KillTree() }()
	sess := fakeLiveSession(h, "c1", false)
	sess.mp = mp
	h.sessMu.Lock()
	h.retireLocked(sess)
	_, still := h.sessions["c1"]
	h.sessMu.Unlock()
	if still {
		t.Fatal("a retired agent still serves the conversation")
	}
	soon, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := h.awaitRetired(soon, "c1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the process is still there: %v", err)
	}
	if err := h.awaitRetired(context.Background(), "another"); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = mp.KillTree() })
	if err := h.awaitRetired(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-mp.Done():
	default:
		t.Fatal("it did not wait")
	}
	if len(h.retired) != 0 {
		t.Fatalf("left behind: %v", h.retired)
	}
}
