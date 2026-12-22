package service

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	resourcesv1 "vantaloom.dev/proto/gen/vantaloom/resources/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/proc"
)

// The host reports each live conversation's agent tree and the ACP terminal commands it runs for conversations; a
// session that was closed is not reported.
func TestProcessOwnerListsAgentsAndACPTerminalCommands(t *testing.T) {
	h, err := NewHandler(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	spec := proc.Spec{Path: "sleep", Args: []string{"30"}}
	if runtime.GOOS == "windows" {
		spec = proc.Spec{Path: "cmd.exe", Args: []string{"/d", "/c", "ping -n 30 127.0.0.1 >NUL"}}
	}
	mp, err := proc.Start(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mp.KillTree() }()
	h.sessMu.Lock()
	h.sessions["conv-a"] = &managedACPSession{conversationID: "conv-a", mp: mp, launchCommand: []string{spec.Path}}
	h.sessions["conv-closed"] = &managedACPSession{conversationID: "conv-closed", mp: mp, closed: true}
	h.sessMu.Unlock()
	// The stand-in sessions have no peer to close: take them out before the handler closes.
	defer func() {
		h.sessMu.Lock()
		delete(h.sessions, "conv-a")
		delete(h.sessions, "conv-closed")
		h.sessMu.Unlock()
	}()

	if _, err := h.procSup.Start(context.Background(), harness.ExecSpec{
		ConversationID: "conv-a", Command: "echo hi && " + map[bool]string{true: "ping -n 30 127.0.0.1", false: "sleep 30"}[runtime.GOOS == "windows"],
		Background: true, WaitDuration: 200 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := NewProcessOwner(h).ListOwnedProcesses(context.Background(), connect.NewRequest(&resourcesv1.ListOwnedProcessesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var agent, command *resourcesv1.OwnedProcessGroup
	for _, g := range res.Msg.Groups {
		switch g.Kind {
		case resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_AGENT:
			if agent != nil {
				t.Fatalf("the closed session is reported too: %+v", res.Msg.Groups)
			}
			agent = g
		case resourcesv1.ProcessGroupKind_PROCESS_GROUP_KIND_COMMAND:
			command = g
		}
	}
	if agent == nil || agent.ConversationId != "conv-a" || agent.RootPid != int32(mp.PID()) {
		t.Fatalf("agent = %+v", agent)
	}
	if runtime.GOOS == "windows" && !slices.Contains(agent.MemberPids, agent.RootPid) {
		t.Fatalf("agent job members = %v", agent.MemberPids)
	}
	if command == nil || command.ConversationId != "conv-a" || !command.Background || command.RootPid <= 0 {
		t.Fatalf("command = %+v", command)
	}
	if len(res.Msg.Problems) != 0 {
		t.Fatalf("problems: %v", res.Msg.Problems)
	}
}

// L72 end task: an agent is not ended here (the task manager stops its conversation); an ACP terminal command is killed.
func TestProcessOwnerEndsCommandsButNotAgents(t *testing.T) {
	h, err := NewHandler(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	snap, err := h.procSup.Start(context.Background(), harness.ExecSpec{
		ConversationID: "conv-a", Command: map[bool]string{true: "ping -n 30 127.0.0.1", false: "sleep 30"}[runtime.GOOS == "windows"],
		Background: true, WaitDuration: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := NewProcessOwner(h)
	end := func(id string) error {
		_, err := owner.EndOwnedProcessGroup(context.Background(), connect.NewRequest(&resourcesv1.EndOwnedProcessGroupRequest{GroupId: id}))
		return err
	}
	if err := end("agent:conv-a"); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "stop-session") {
		t.Fatalf("agent: %v", err)
	}
	if err := end("acp-terminal:" + snap.ShellID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := h.procSup.WaitForExit(ctx, snap.ShellID); err != nil {
		t.Fatalf("the command did not end: %v", err)
	}
	if err := end("acp-terminal:nope"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown: %v", err)
	}
}
