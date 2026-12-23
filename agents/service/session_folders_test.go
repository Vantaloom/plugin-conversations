package service

import (
	"slices"
	"strings"
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// strippedBrittleHost runs the agent with Vantaloom's tools only: its folders can change under it.
func strippedBrittleHost(t *testing.T, preserveNative string) *brittleHost {
	t.Helper()
	b := newBrittleHost(t, nativeRelay)
	b.store.convs["c"].LaunchConfigJson = `{"version":1,"runtimeId":"brittle","baseRuntimeId":"brittle","trackMode":"custom","preserveNativeToolsInGateway":` + preserveNative + `}`
	b.store.convs["c"].TrackMode = "custom"
	return b
}

func (b *brittleHost) launches() int {
	n := 0
	for _, e := range b.seen() {
		if e.What == "launch" {
			n++
		}
	}
	return n
}

func (b *brittleHost) say(round string) string {
	b.t.Helper()
	b.message(round, "message "+round)
	b.turn(round, "message "+round)
	return b.last().Text
}

func TestAddedFolderKeepsTheAgentRunning(t *testing.T) {
	b := strippedBrittleHost(t, "false")
	first, second := b.store.convs["c"].WorkspaceRoots[0], t.TempDir()
	if text := b.say("r1"); strings.Contains(text, "vantaloom_folders") {
		t.Fatalf("told about the folders it was started with: %q", text)
	}

	// The user adds one between two turns.
	b.store.convs["c"].WorkspaceRoots = []string{first, second}
	text := b.say("r2")
	if b.launches() != 1 {
		t.Fatalf("restarted for a folder: %+v", b.seen())
	}
	if !strings.Contains(text, "- "+first+" (working directory)\n- "+second+"\n") {
		t.Fatalf("not told: %q", text)
	}
	if _, roots := b.h.resolveConversationRoots("c", ""); !slices.Contains(roots, second) {
		t.Fatalf("its tools are not let in: %v", roots)
	}
	if text := b.say("r3"); strings.Contains(text, "vantaloom_folders") {
		t.Fatalf("told twice: %q", text)
	}

	// And takes it away again.
	b.store.convs["c"].WorkspaceRoots = []string{first}
	if text := b.say("r4"); !strings.Contains(text, first) || strings.Contains(text, second) || b.launches() != 1 {
		t.Fatalf("after the folder went (%d launches): %q", b.launches(), text)
	}
	if _, roots := b.h.resolveConversationRoots("c", ""); slices.Contains(roots, second) {
		t.Fatalf("its tools are still let in: %v", roots)
	}

	// Another working directory is another project: that starts anew.
	b.store.convs["c"].WorkspaceRoots = []string{second, first}
	if b.say("r5"); b.launches() != 2 {
		t.Fatalf("%d launches after the working directory changed", b.launches())
	}
}

func TestFolderTheAgentWasGivenMidTurnStaysWithIt(t *testing.T) {
	b := strippedBrittleHost(t, "false")
	first, given := b.store.convs["c"].WorkspaceRoots[0], t.TempDir()
	b.say("r1")
	b.h.takeAddedFolders("c", []string{given})
	if root, roots := b.h.resolveConversationRoots("c", ""); root != first || !slices.Contains(roots, given) {
		t.Fatalf("in the same turn: %s, %v", root, roots)
	}
	if _, roots := b.h.liveSession("c").folders(); !slices.Contains(roots, given) {
		t.Fatalf("what the session hands on: %v", roots)
	}
	b.store.convs["c"].WorkspaceRoots = []string{first, given}
	if text := b.say("r2"); strings.Contains(text, "vantaloom_folders") || b.launches() != 1 {
		t.Fatalf("the tool's result had told it (%d launches): %q", b.launches(), text)
	}
}

// Tools of its own keep to the folders the process was started with.
func TestAgentWithItsOwnToolsStartsAnewForAFolder(t *testing.T) {
	b := strippedBrittleHost(t, "true")
	first, second := b.store.convs["c"].WorkspaceRoots[0], t.TempDir()
	b.say("r1")
	b.h.takeAddedFolders("c", []string{second})
	b.store.convs["c"].WorkspaceRoots = []string{first, second}
	if b.say("r2"); b.launches() != 2 {
		t.Fatalf("%d launches", b.launches())
	}
	if b.say("r3"); b.launches() != 2 {
		t.Fatalf("restarted once more: %d launches", b.launches())
	}
}

// A window that has not heard of the folder yet sends the ones it knows; the conversation's own count.
func TestTurnUsesTheConversationsFolders(t *testing.T) {
	b := strippedBrittleHost(t, "false")
	stale := b.store.convs["c"].WorkspaceRoots[0]
	b.say("r1")
	given := t.TempDir()
	b.store.convs["c"].WorkspaceRoots = []string{stale, given}
	b.message("r2", "go on")
	b.turnWith(&acphostv1.StartTurnRequest{RoundId: "r2", PromptText: "go on", WorkspaceRoots: []string{stale}})
	if _, roots := b.h.resolveConversationRoots("c", ""); !slices.Contains(roots, given) {
		t.Fatalf("the folder was lost to a stale window: %v", roots)
	}
}
