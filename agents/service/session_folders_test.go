package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/sdk/go/acp"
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

// folderGiver is harness with vantaloom_add_folder behind it: the call writes the folder into the conversation.
type folderGiver struct {
	harnessv1connect.HarnessServiceClient
	give func()
}

func (f *folderGiver) ListCapabilityTools(context.Context, *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{Tools: []*harnessv1.CapabilityToolDescriptor{{Name: addFolderToolName, CrossAgent: true}}}), nil
}

func (f *folderGiver) CallCapabilityTool(context.Context, *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	f.give()
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{ContentText: "added"}), nil
}

type recordedSnapshots struct {
	session_filesv1connect.FileHistoryServiceClient
	mu       sync.Mutex
	begun    []*sessionfilesv1.RunSnapshot
	finished int
}

func (r *recordedSnapshots) BeginRunSnapshot(_ context.Context, req *connect.Request[sessionfilesv1.BeginRunSnapshotRequest]) (*connect.Response[sessionfilesv1.BeginRunSnapshotResponse], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.begun = append(r.begun, req.Msg.GetRun())
	return connect.NewResponse(&sessionfilesv1.BeginRunSnapshotResponse{SnapshotId: fmt.Sprint(len(r.begun))}), nil
}

func (r *recordedSnapshots) FinishRunSnapshot(context.Context, *connect.Request[sessionfilesv1.FinishRunSnapshotRequest]) (*connect.Response[sessionfilesv1.FinishRunSnapshotResponse], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finished++
	return connect.NewResponse(&sessionfilesv1.FinishRunSnapshotResponse{}), nil
}

// addFolderMidTurn runs a turn in which the agent is given a folder on this machine and one on another; it returns what
// the tool told the agent.
func (b *brittleHost) addFolderMidTurn(round, folder string) (string, *recordedSnapshots) {
	b.t.Helper()
	files := &recordedSnapshots{}
	b.h.historyClient = files
	b.store.convs["c"].RemoteWorkspaces = []*commonv1.MachinePath{{NodeId: "node-lab", Path: "/srv/work"}}
	b.h.harnessClient = &folderGiver{give: func() {
		b.store.mu.Lock()
		defer b.store.mu.Unlock()
		c := b.store.convs["c"]
		c.WorkspaceRoots = append(slices.Clone(c.WorkspaceRoots), folder)
		c.RemoteWorkspaces = append(c.RemoteWorkspaces, &commonv1.MachinePath{NodeId: "node-lab", Path: "/opt/logs"})
	}}
	finish := filepath.Join(b.dir, "finish-"+round)
	b.script(brittleStep{Till: finish})
	b.message(round, "work")
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.turn(round, "work")
	}()
	var sess *managedACPSession
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if sess = b.h.liveSession("c"); sess != nil && len(b.seen()) > 0 && b.last().Round == round {
			break
		}
		if time.Now().After(deadline) {
			b.t.Fatal("the turn did not start")
		}
	}
	res, err := (&harnessMCPInvoker{host: b.h}).CallTool(context.Background(), acp.ToolCallContext{
		ConversationID: "c", ServerID: sess.mcpServerID, ToolCallID: "call-1",
	}, addFolderToolName, []byte(`{}`))
	if err != nil {
		b.t.Fatal(err)
	}
	if _, roots := b.h.resolveConversationRoots("c", ""); !slices.Contains(roots, folder) {
		b.t.Fatalf("not in the same turn: %v", roots)
	}
	if _, roots := sess.folders(); !slices.Contains(roots, folder) {
		b.t.Fatalf("not for the sub-agents: %v", roots)
	}
	if machines, mounts := sess.remoteScope(); !slices.Contains(machines, "node-lab") || len(mounts) != 2 {
		b.t.Fatalf("not on the other machine: %v %v", machines, mounts)
	}
	if err := os.WriteFile(finish, nil, 0o600); err != nil {
		b.t.Fatal(err)
	}
	<-done
	return res.Content[0].Text, files
}

func TestFolderAddedMidTurnWorksAtOnceAndStays(t *testing.T) {
	b := strippedBrittleHost(t, "false")
	first, given := b.store.convs["c"].WorkspaceRoots[0], t.TempDir()
	text, files := b.addFolderMidTurn("r1", given)
	if text != "added" {
		t.Fatalf("told %q", text)
	}
	if root, _ := b.h.resolveConversationRoots("c", ""); root != first {
		t.Fatalf("the working directory moved to %s", root)
	}
	// What the turn changes in the new folder can be rolled back with it.
	var local, remote *sessionfilesv1.RunSnapshot
	for _, run := range files.begun[2:] {
		if run.GetRemote() {
			remote = run
		} else {
			local = run
		}
	}
	if len(files.begun) != 4 || local.GetRoundId() != "r1" || !slices.Equal(local.GetRoots(), []string{given}) || !slices.Equal(remote.GetRoots(), []string{"/opt/logs"}) || files.finished != 4 {
		t.Fatalf("snapshots %+v, %d finished", files.begun, files.finished)
	}
	if text := b.say("r2"); strings.Contains(text, "vantaloom_folders") || b.launches() != 1 {
		t.Fatalf("the tool's result had told it (%d launches): %q", b.launches(), text)
	}
}

// Tools of its own keep to the folders the process was started with.
func TestAgentWithItsOwnToolsStartsAnewForAFolder(t *testing.T) {
	b := strippedBrittleHost(t, "true")
	if text, _ := b.addFolderMidTurn("r1", t.TempDir()); !strings.Contains(text, "with your next turn") {
		t.Fatalf("told %q", text)
	}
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

// A sub-agent reaches no further than the one that starts it.
func TestSubagentFoldersStayWithinTheParents(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	own, elsewhere := t.TempDir(), t.TempDir()
	sub := filepath.Join(own, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	scope := func(folders ...string) ([]string, error) {
		_, roots, _, err := b.h.authorizeSubagentMachineAndFolders(context.Background(), b.store.convs["c"], subagentSpec{roots: []string{own}, folders: folders})
		return roots, err
	}
	if roots, err := scope(sub); err != nil || len(roots) != 1 {
		t.Fatalf("a folder of the parent's: %v, %v", roots, err)
	}
	for _, dir := range []string{elsewhere, filepath.Join(sub, "..", "..")} {
		if roots, err := scope(sub, dir); err == nil || !strings.Contains(err.Error(), addFolderToolName) {
			t.Fatalf("%s: %v, %v", dir, roots, err)
		}
	}
}
