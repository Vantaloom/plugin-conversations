package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
)

// fakeGate is harness deciding on folder requests.
type fakeGate struct {
	refuse string
	note   string
	asked  []folderRequest
	seen   []*harnessv1.CheckActionGrantRequest
	during func()
}

func (g *fakeGate) CheckActionGrant(_ context.Context, req *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error) {
	var r folderRequest
	if err := json.Unmarshal([]byte(req.Msg.GetDetail()), &r); err != nil {
		return nil, err
	}
	g.asked, g.seen = append(g.asked, r), append(g.seen, req.Msg)
	if g.during != nil {
		g.during()
	}
	out := &harnessv1.CheckActionGrantResponse{Allowed: g.refuse == "", Reason: g.note}
	if g.refuse != "" {
		out.Reason = g.refuse
	}
	res := connect.NewResponse(out)
	res.Header().Set(approvalTrailHeader, "trail")
	return res, nil
}

func realDir(t *testing.T, parts ...string) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(append([]string{base}, parts...)...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (f *fixture) invoke(t *testing.T, tool, args string) *connect.Response[harnessv1.InvokeCapabilityToolResponse] {
	t.Helper()
	res, err := f.h.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "conv-me", ToolCallId: "call-7", ModeId: "auto", ToolName: tool, ArgumentsJson: args,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func folderArgs(path, reason string) string {
	b, _ := json.Marshal(map[string]string{"path": path, "reason": reason})
	return string(b)
}

func newFolderFixture(t *testing.T) (*fixture, *fakeGate, string) {
	t.Helper()
	f, g := newFixture(t, ""), &fakeGate{}
	f.h.Configure(Config{Gate: g})
	me, own := session("conv-me", "我"), realDir(t, "own")
	me.WorkspaceRoots = []string{own}
	f.store.put(me)
	return f, g, own
}

func TestAddFolderAsksForTheResolvedFolderAndWritesIt(t *testing.T) {
	f, g, own := newFolderFixture(t)
	dir := realDir(t, "Other", "repo")
	late := realDir(t, "late")
	// The user adds one himself while the request is open.
	g.during = func() { f.store.convs["conv-me"].WorkspaceRoots = []string{own, late} }
	g.note = "只读看看"

	messy := filepath.Join(dir, "x") + string(filepath.Separator) + ".." + string(filepath.Separator)
	res := f.invoke(t, addFolderTool, folderArgs(messy, "用户要对照另一个仓库"))
	if res.Msg.GetIsError() {
		t.Fatal(res.Msg.GetContentText())
	}
	if len(g.asked) != 1 || !slices.Equal(g.asked[0].Folders, []string{dir}) || g.asked[0].Reason != "用户要对照另一个仓库" || g.asked[0].Tool != addFolderTool {
		t.Fatalf("asked %+v", g.asked)
	}
	if q := g.seen[0]; q.GetModeId() != "auto" || q.GetMeta().GetCommandId() != "call-7" || q.GetScopeKey() != addFolderTool {
		t.Fatalf("request %+v", q)
	}
	if got := f.store.get("conv-me").GetWorkspaceRoots(); !slices.Equal(got, []string{own, late, dir}) {
		t.Fatalf("folders now %v", got)
	}
	if u := f.store.updates; len(u) != 1 || !u[0].GetReplaceWorkspaceRoots() {
		t.Fatalf("updates %+v", u)
	}
	if text := res.Msg.GetContentText(); !strings.Contains(text, "added: "+dir) || !strings.Contains(text, "只读看看") {
		t.Fatalf("result %q", text)
	}
	if res.Header().Get(approvalTrailHeader) != "trail" {
		t.Fatal("the approval trail got lost")
	}
}

func TestAddFolderDoesNotAskWithoutNeed(t *testing.T) {
	f, g, own := newFolderFixture(t)
	inside := filepath.Join(own, "sub")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := f.invoke(t, addFolderTool, folderArgs(inside, "x")); res.Msg.GetIsError() || !strings.Contains(res.Msg.GetContentText(), "already") {
		t.Fatalf("a folder inside: %+v", res.Msg)
	}
	file := filepath.Join(own, "a.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		folderArgs(filepath.Join(own, "..", "missing"), "x"): "does not exist",
		folderArgs(file, "x"):                                "not a folder",
		folderArgs("other/x", "x"):                           "not an absolute path",
		folderArgs("", "x"):                                  "path is required",
		folderArgs(realDir(t), " "):                          "reason is required",
	} {
		if res := f.invoke(t, addFolderTool, args); !res.Msg.GetIsError() || !strings.Contains(res.Msg.GetContentText(), want) {
			t.Errorf("%s → %+v, want %q", args, res.Msg, want)
		}
	}
	if len(g.asked) != 0 || len(f.store.updates) != 0 {
		t.Fatalf("asked %+v, wrote %+v", g.asked, f.store.updates)
	}
}

func TestRefusedFolderIsNotAdded(t *testing.T) {
	f, g, _ := newFolderFixture(t)
	g.refuse = "no basis for it"
	res := f.invoke(t, addFolderTool, folderArgs(realDir(t), "x"))
	if !res.Msg.GetIsError() || res.Msg.GetContentText() != "no basis for it" || len(f.store.updates) != 0 {
		t.Fatalf("%+v, wrote %+v", res.Msg, f.store.updates)
	}
	if res.Header().Get(approvalTrailHeader) != "trail" {
		t.Fatal("a refusal has its trail too")
	}
}

func TestCreateAsksOnlyForFoldersBeyondYourOwn(t *testing.T) {
	f, g, own := newFolderFixture(t)
	elsewhere := realDir(t, "elsewhere")
	args := func(folders ...string) string {
		b, _ := json.Marshal(map[string]any{"title": "新的", "folders": folders})
		return string(b)
	}
	if res := f.invoke(t, "vantaloom_session_create", args(own)); res.Msg.GetIsError() || len(g.asked) != 0 {
		t.Fatalf("own folder: %+v, asked %+v", res.Msg, g.asked)
	}
	res := f.invoke(t, "vantaloom_session_create", args(own, elsewhere))
	if res.Msg.GetIsError() || len(g.asked) != 1 || !slices.Equal(g.asked[0].Folders, []string{elsewhere}) || g.asked[0].Tool != "vantaloom_session_create" {
		t.Fatalf("%+v, asked %+v", res.Msg, g.asked)
	}
	if got := f.store.creates[1].GetWorkspaceRoots(); !slices.Equal(got, []string{own, elsewhere}) {
		t.Fatalf("created with %v", got)
	}
	if got := f.store.get("conv-me").GetWorkspaceRoots(); !slices.Equal(got, []string{own}) {
		t.Fatalf("the creator got the folder as well: %v", got)
	}
	g.refuse = "no basis"
	if res := f.invoke(t, "vantaloom_session_create", args(elsewhere)); !res.Msg.GetIsError() || len(f.store.creates) != 2 {
		t.Fatalf("refused, yet created: %+v", res.Msg)
	}
}

func TestRemoteFolders(t *testing.T) {
	const selfID = "node-home"
	fleet := newMultiNodeStore(selfID)
	fleet.nodes["node-lab"], fleet.nodes["node-full"] = newFakeStore(), newFakeStore()
	h, err := NewHandler(&routedMultiStore{selfID: selfID, fleet: fleet}, &routedWaker{}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGate{}
	h.Configure(Config{SelfNodeID: selfID, Gate: g})
	me := session("conv-me", "我")
	me.NodeId, me.AccessibleMachineIds = selfID, []string{"node-full"}
	me.RemoteWorkspaces = []*commonv1.MachinePath{
		{NodeId: "node-lab", Path: "/srv/work"},
		{NodeId: "node-lab", Path: "/srv/ref", ReadOnly: true},
	}
	fleet.nodes[selfID].put(me)
	run := func(tool, args string) (string, bool) {
		res, err := h.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
			ConversationId: "conv-me", ToolName: tool, ArgumentsJson: args,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetContentText(), res.Msg.GetIsError()
	}

	for args, want := range map[string]string{
		`{"machine":"node-lab","path":"/srv/work/sub","reason":"x"}`:             "already",
		`{"machine":"node-full","path":"/anywhere","reason":"x"}`:                "already",
		`{"machine":"node-lab","path":"/srv/work/../ref/a","reason":"x"}`:        "read-only",
		`{"machine":"node-lab","path":"srv","reason":"x"}`:                       "not an absolute path",
		`{"path":"machine://node-lab/srv/x","machine":"node-full","reason":"x"}`: "another machine",
		`{"machine":"node-else","path":"/srv","reason":"x"}`:                     "",
	} {
		if text, isErr := run(addFolderTool, args); !strings.Contains(text, want) || (want == "" && !isErr) {
			t.Errorf("%s → %v %q, want %q", args, isErr, text, want)
		}
	}
	if len(g.asked) != 0 {
		t.Fatalf("asked %+v", g.asked)
	}

	text, isErr := run(addFolderTool, `{"path":"machine://node-lab/opt/data/../logs/","reason":"看日志"}`)
	if isErr || len(g.asked) != 1 || g.asked[0].Machine != "node-lab" || !slices.Equal(g.asked[0].Folders, []string{"/opt/logs"}) || g.seen[0].GetTargetNodeId() != "node-lab" {
		t.Fatalf("%q, asked %+v", text, g.asked)
	}
	mounts := fleet.nodes[selfID].get("conv-me").GetRemoteWorkspaces()
	if len(mounts) != 3 || mounts[2].GetNodeId() != "node-lab" || mounts[2].GetPath() != "/opt/logs" || mounts[2].GetReadOnly() || !mounts[1].GetReadOnly() {
		t.Fatalf("mounts %+v", mounts)
	}

	// A session on another machine that is to reach back here gets no more of this one than its creator has.
	home := realDir(t, "private")
	args := fmt.Sprintf(`{"machine":"node-full","folders":["/work",%q]}`, "machine://"+selfID+"/"+filepath.ToSlash(home))
	if text, isErr := run("vantaloom_session_create", args); isErr {
		t.Fatal(text)
	}
	if last := g.asked[len(g.asked)-1]; len(g.asked) != 2 || last.Machine != "" || !slices.Equal(last.Folders, []string{home}) {
		t.Fatalf("asked %+v", g.asked)
	}
}
