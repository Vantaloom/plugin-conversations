package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func addRounds(f *fixture, conv string, n int, live bool) {
	for i := range n {
		f.store.rounds[conv] = append(f.store.rounds[conv], &conversationsv1.RoundSummary{
			RoundId: fmt.Sprintf("%s-r%d", conv, i), RoundIndex: uint32(i), Live: live && i == n-1,
		})
	}
}

// Without an id the caller forks itself; the round it is working on is not copied (Codex fork_thread).
func TestForkWithoutIDForksYourselfUpToTheLastFinishedRound(t *testing.T) {
	f := newFixture(t, "")
	me := session("conv-me", "修登录页")
	me.Running = true
	f.store.put(me)
	addRounds(f, "conv-me", 3, true)

	text, isErr := f.call(t, "conv-me", "vantaloom_session_fork", "")
	if isErr {
		t.Fatal(text)
	}
	if len(f.store.forks) != 1 {
		t.Fatalf("want one ForkConversation, got %d", len(f.store.forks))
	}
	req := f.store.forks[0]
	if req.GetSourceConversationId() != "conv-me" || req.GetUpToRoundId() != "conv-me-r1" || !req.GetRetainContext() || !req.GetRetainAllowedModels() || req.GetAsyncExecution() {
		t.Fatalf("fork request %+v", req)
	}
	for _, s := range []string{`forked: conv-fork-1 "Fork · 修登录页"`, "link: vantaloom://sessions/conv-fork-1", "rounds #1–#2 copied; the round in progress (#3) was not", "It is idle"} {
		if !strings.Contains(text, s) {
			t.Fatalf("fork result lacks %q:\n%s", s, text)
		}
	}

	// An idle session is copied whole, with the title given.
	f.store.put(session("conv-done", "已完成"))
	addRounds(f, "conv-done", 2, false)
	text, _ = f.call(t, "conv-me", "vantaloom_session_fork", `{"session_id":"conv-done","title":"  第二个\n方案 "}`)
	if req := f.store.forks[1]; req.GetUpToRoundId() != "" || req.GetNewTitle() != "第二个 方案" || !strings.Contains(text, "all 2 rounds copied") {
		t.Fatalf("idle fork: %+v\n%s", req, text)
	}
}

func TestForkRefusesWhatCannotBeForked(t *testing.T) {
	f := newFixture(t, "")
	me := session("conv-me", "我")
	me.Running = true
	f.store.put(me)
	addRounds(f, "conv-me", 1, true)
	mirror := session("conv-mirror", "镜像")
	mirror.ReadOnly = true
	f.store.put(mirror)
	remote := session("conv-remote", "别的机器")
	remote.NodeId = "mac-studio"
	f.store.put(remote)
	f.store.put(session("conv-empty", "空的"))
	cases := map[string]string{
		``:                             "no finished round yet",
		`{"session_id":"conv-mirror"}`: "read-only transcript",
		`{"session_id":"conv-remote"}`: "another machine",
		`{"session_id":"conv-empty"}`:  "no rounds yet",
		`{"session_id":"conv-nope"}`:   "no session with id",
		`{"title":"` + strings.Repeat("长", maxTitleLength+1) + `"}`: "title too long",
	}
	for args, want := range cases {
		text, isErr := f.call(t, "conv-me", "vantaloom_session_fork", args)
		if !isErr || !strings.Contains(text, want) {
			t.Fatalf("fork %s → %v %q, want it to say %q", args, isErr, text, want)
		}
	}
	if len(f.store.forks) != 0 {
		t.Fatalf("refused forks must not reach the store, got %d", len(f.store.forks))
	}
}

func TestCreateUsesYourAgentAndFoldersAndCanStartIt(t *testing.T) {
	f := newFixture(t, "")
	dir := t.TempDir()
	me := session("conv-me", "我")
	me.WorkspaceRoots = []string{dir}
	me.LaunchConfigJson = `{"track":"direct"}`
	me.ConnectionPoolKey = "claude-code::direct"
	me.ActiveModelId = "m-1"
	me.FolderId = "folder-1"
	me.ProjectId, me.ProjectTitle = "p-1", "项目"
	f.store.put(me)

	text, isErr := f.call(t, "conv-me", "vantaloom_session_create", `{"title":"新的任务"}`)
	if isErr {
		t.Fatal(text)
	}
	req := f.store.creates[0]
	if req.GetRuntime() != "claude-code" || req.GetTrackMode() != "direct" || req.GetConnectionPoolKey() != "claude-code::direct" ||
		req.GetLaunchConfigJson() != `{"track":"direct"}` || req.GetActiveModelId() != "m-1" || req.GetParentConversationId() != "" ||
		len(req.GetWorkspaceRoots()) != 1 || req.GetWorkspaceRoots()[0] != dir || req.GetFolderId() != "folder-1" || req.GetProjectId() != "p-1" {
		t.Fatalf("create request %+v", req)
	}
	if !strings.Contains(text, `created: conv-new-1 "新的任务"`) || !strings.Contains(text, "link: vantaloom://sessions/conv-new-1") || !strings.Contains(text, "It is idle") {
		t.Fatalf("create result:\n%s", text)
	}
	if n := len(f.waker.calls); n != 0 {
		t.Fatalf("without a message nothing is sent, got %d wakes", n)
	}

	// Another agent's settings, other folders, and a first message that starts it (as mail from the caller).
	other := session("conv-codex", "Codex 会话")
	other.Runtime, other.RuntimeName, other.TrackMode = "codex", "Codex", "official"
	f.store.put(other)
	elsewhere := realDir(t)
	f.h.Configure(Config{Gate: &fakeGate{}})
	args := fmt.Sprintf(`{"same_agent_as":"conv-codex","folders":[%q],"message":"把测试跑一遍","notify_on_response":true}`, elsewhere)
	text, isErr = f.call(t, "conv-me", "vantaloom_session_create", args)
	if isErr {
		t.Fatal(text)
	}
	req = f.store.creates[1]
	if req.GetRuntime() != "codex" || req.GetTrackMode() != "official" || req.GetWorkspaceRoots()[0] != elsewhere || req.GetProjectId() != "" {
		t.Fatalf("create like another session %+v", req)
	}
	calls := f.waker.callsTo("conv-new-2", sourceAgentMail)
	if len(calls) != 1 || !strings.Contains(calls[0].GetText(), `<message from="conv-me"`) || !strings.Contains(calls[0].GetText(), "把测试跑一遍") {
		t.Fatalf("first message: %+v", calls)
	}
	if !strings.Contains(text, "delivery: woke") || !strings.Contains(text, "Subscribed") || !f.h.settle.has("conv-me", "conv-new-2") {
		t.Fatalf("create with a message:\n%s", text)
	}
}

func TestCreateRefusesBadInput(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	mirror := session("conv-mirror", "镜像")
	mirror.ReadOnly = true
	f.store.put(mirror)
	cases := map[string]string{
		`{"folders":["relative/dir"]}`:                          "not an absolute path",
		fmt.Sprintf(`{"folders":[%q]}`, t.TempDir()+`\missing`): "folder",
		`{"same_agent_as":"conv-mirror"}`:                       "read-only transcript",
		`{"same_agent_as":"conv-nope"}`:                         "no session with id",
		`{"notify_on_response":true}`:                           "needs a message",
	}
	for args, want := range cases {
		text, isErr := f.call(t, "conv-me", "vantaloom_session_create", args)
		if !isErr || !strings.Contains(text, want) {
			t.Fatalf("create %s → %v %q, want it to say %q", args, isErr, text, want)
		}
	}
	if len(f.store.creates) != 0 {
		t.Fatalf("refused creates must not reach the store, got %d", len(f.store.creates))
	}
}

// Codex create_thread: only when the user explicitly asks — written into the description the agent reads.
func TestCreateDescriptionSaysOnlyWhenTheUserAsks(t *testing.T) {
	f := newFixture(t, "")
	res, err := f.h.DescribeCapabilities(context.Background(), connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, td := range res.Msg.GetTools() {
		if td.GetName() == "vantaloom_session_create" {
			if !strings.Contains(td.GetDescription(), "ONLY when your user explicitly asks") || !strings.Contains(td.GetDescription(), "never on your own initiative") {
				t.Fatalf("create description: %s", td.GetDescription())
			}
			return
		}
	}
	t.Fatal("no vantaloom_session_create")
}

func TestRenameDefaultsToYourself(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "旧名字"))
	f.store.put(session("conv-x", "别人"))
	text, isErr := f.call(t, "conv-me", "vantaloom_session_rename", `{"title":"新名字"}`)
	if isErr || f.store.get("conv-me").GetTitle() != "新名字" || !strings.Contains(text, `renamed: conv-me from "旧名字" to "新名字"`) {
		t.Fatalf("rename self: %v %q", isErr, text)
	}
	if _, isErr := f.call(t, "conv-me", "vantaloom_session_rename", `{"session_id":"conv-x","title":"改过的"}`); isErr || f.store.get("conv-x").GetTitle() != "改过的" {
		t.Fatal("rename another session")
	}
	if text, isErr := f.call(t, "conv-me", "vantaloom_session_rename", `{"title":"  "}`); !isErr || !strings.Contains(text, "title is required") {
		t.Fatalf("empty title: %v %q", isErr, text)
	}
}

func TestArchiveTakesTheSubAgentsAlongBothWays(t *testing.T) {
	f := newFixture(t, "")
	f.store.put(session("conv-me", "我"))
	root := session("conv-root", "主任务")
	root.Pinned = true
	f.store.put(root)
	for _, c := range []struct{ id, parent string }{{"conv-sub-a", "conv-root"}, {"conv-sub-b", "conv-root"}, {"conv-sub-a1", "conv-sub-a"}} {
		s := session(c.id, c.id)
		s.ParentConversationId = c.parent
		f.store.put(s)
	}
	f.store.put(session("conv-other", "无关"))

	text, isErr := f.call(t, "conv-me", "vantaloom_session_archive", `{"session_id":"conv-root","archived":true}`)
	if isErr {
		t.Fatal(text)
	}
	for _, id := range []string{"conv-root", "conv-sub-a", "conv-sub-b", "conv-sub-a1"} {
		if !f.store.get(id).GetArchived() {
			t.Fatalf("%s not archived:\n%s", id, text)
		}
	}
	if f.store.get("conv-other").GetArchived() || f.store.get("conv-root").GetPinned() {
		t.Fatal("archive touched an unrelated session, or left the root pinned")
	}
	if !strings.Contains(text, "with its 3 sub-agent sessions (4 changed") {
		t.Fatalf("archive result:\n%s", text)
	}

	text, isErr = f.call(t, "conv-me", "vantaloom_session_archive", `{"session_id":"conv-root","archived":false}`)
	if isErr {
		t.Fatal(text)
	}
	for _, id := range []string{"conv-root", "conv-sub-a", "conv-sub-b", "conv-sub-a1"} {
		if f.store.get(id).GetArchived() {
			t.Fatalf("%s still archived:\n%s", id, text)
		}
	}
	if text, _ := f.call(t, "conv-me", "vantaloom_session_archive", `{"session_id":"conv-root","archived":false}`); !strings.Contains(text, "Nothing to do") {
		t.Fatalf("second unarchive:\n%s", text)
	}

	for args, want := range map[string]string{
		`{"session_id":"conv-me","archived":true}`: "cannot archive your own session",
		`{"session_id":"conv-root"}`:               "archived is required",
		`{"archived":true}`:                        "session_id is required",
	} {
		if text, isErr := f.call(t, "conv-me", "vantaloom_session_archive", args); !isErr || !strings.Contains(text, want) {
			t.Fatalf("archive %s → %v %q, want %q", args, isErr, text, want)
		}
	}
}
