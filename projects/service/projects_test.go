package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
)

// Projects: create (name and template checked and normalised, central repository made), list, rename (every session
// record follows), template replaced, pin, revision check, persisted across a restart.
func TestProjectCRUD(t *testing.T) {
	h := newHarness(t)
	for _, bad := range []*projectsv1.CreateProjectRequest{
		{Title: "   "},
		{Title: strings.Repeat("长", maxTitleRunes+1)},
		{Title: "x", Template: &projectsv1.ProjectTemplate{WorkspaceRoots: []string{"relative/dir"}}},
		{Title: "x", Template: &projectsv1.ProjectTemplate{ModelsSet: true, AllowedModelIds: []string{"ch::a"}, SubagentModelIds: []string{"ch::b"}}},
	} {
		if _, err := h.s.CreateProject(h.ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%+v: want InvalidArgument, got %v", bad, err)
		}
	}
	root := filepath.Join(t.TempDir(), "work")
	p := h.createProject("  Vantaloom   重构  ", &projectsv1.ProjectTemplate{
		WorkspaceRoots:       []string{root, root, " "},
		ModelsSet:            true,
		AllowedModelIds:      []string{"ch::a", "ch::b", "ch::a"},
		SubagentModelIds:     []string{"ch::b"},
		MachineId:            "local",
		AccessibleMachineIds: []string{"m-2", "m-2"},
	})
	if p.GetTitle() != "Vantaloom 重构" || !strings.HasPrefix(p.GetId(), "proj-") || p.GetRevision() != 1 {
		t.Fatalf("created: %+v", p)
	}
	tm := p.GetTemplate()
	if !slices.Equal(tm.GetWorkspaceRoots(), []string{root}) || !slices.Equal(tm.GetAllowedModelIds(), []string{"ch::a", "ch::b"}) ||
		tm.GetMachineId() != "" || !slices.Equal(tm.GetAccessibleMachineIds(), []string{"m-2"}) {
		t.Fatalf("template not normalised: %+v", tm)
	}
	if _, err := os.Stat(filepath.Join(h.data, "projects", p.GetId(), centralDir, "HEAD")); err != nil {
		t.Fatalf("no central repository: %v", err)
	}

	h.join("c-1", "one", p.GetId(), func(c *conversationsv1.ConversationItem) { c.ProjectTitle = p.GetTitle() })
	res, err := h.s.UpdateProject(h.ctx, connect.NewRequest(&projectsv1.UpdateProjectRequest{
		ProjectId: p.GetId(), ExpectedRevision: 2, Title: proto.String("新名字"), Pinned: proto.Bool(true),
		Template: &projectsv1.ProjectTemplate{ModelsSet: false, AllowedModelIds: []string{"ignored"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	up := res.Msg.GetProject()
	if up.GetTitle() != "新名字" || !up.GetPinned() || up.GetTemplate().GetModelsSet() || len(up.GetTemplate().GetAllowedModelIds()) != 0 || up.GetRevision() != 3 {
		t.Fatalf("updated: %+v", up)
	}
	if got := h.conv.get("c-1").GetProjectTitle(); got != "新名字" {
		t.Fatalf("a session still carries the old project name: %q", got)
	}
	if !strings.Contains(h.roster("c-1"), "# 会话名册 · 新名字") {
		t.Fatalf("roster heading not renamed:\n%s", h.roster("c-1"))
	}
	if _, err := h.s.UpdateProject(h.ctx, connect.NewRequest(&projectsv1.UpdateProjectRequest{ProjectId: p.GetId(), ExpectedRevision: 1, Pinned: proto.Bool(false)})); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale revision: %v", err)
	}
	if _, err := h.s.UpdateProject(h.ctx, connect.NewRequest(&projectsv1.UpdateProjectRequest{ProjectId: "proj-nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown project: %v", err)
	}

	again := h.open()
	list, err := again.ListProjects(h.ctx, connect.NewRequest(&projectsv1.ListProjectsRequest{}))
	if err != nil || len(list.Msg.GetProjects()) != 1 {
		t.Fatalf("after restart: %+v %v", list, err)
	}
	if got := list.Msg.GetProjects()[0]; got.GetTitle() != "新名字" || !slices.Equal(got.GetConversationIds(), []string{"c-1"}) {
		t.Fatalf("after restart: %+v", got)
	}
	var payload struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(again.ListPayload().(json.RawMessage), &payload); err != nil || len(payload.Projects) != 1 || payload.Projects[0].ID != p.GetId() {
		t.Fatalf("topic payload: %s %v", again.ListPayload(), err)
	}
}

// The roster (spec 7, 10): in every copy, read-only, rewritten at once on create / rename / delete; the index keeps
// only top-level sessions, in join order, persisted.
func TestRosterFollowsSessions(t *testing.T) {
	h := newHarness(t)
	p := h.createProject("P", nil)
	pid := p.GetId()
	h.join("c-a", "Alpha", pid)
	h.join("c-b", "Beta | two", pid, func(c *conversationsv1.ConversationItem) {
		c.RuntimeName, c.TrackMode, c.WorkspaceRoots = "Codex", "official", []string{`D:\work`}
	})
	h.join("c-sub", "sub-agent", pid, func(c *conversationsv1.ConversationItem) { c.ParentConversationId = "c-a" })
	h.join("c-other", "elsewhere", "")

	for _, id := range []string{"c-a", "c-b"} {
		r := h.roster(id)
		if !strings.Contains(r, "Alpha") || !strings.Contains(r, `Beta \| two`) || !strings.Contains(r, "官方订阅") || !strings.Contains(r, "`D:\\work`") ||
			!strings.Contains(r, "(vantaloom://sessions/c-a)") || strings.Contains(r, "sub-agent") {
			t.Fatalf("roster of %s:\n%s", id, r)
		}
		info, err := os.Stat(filepath.Join(h.copyDir(id), "SESSIONS.md"))
		if err != nil || info.Mode().Perm()&0o200 != 0 {
			t.Fatalf("the roster must be read-only: %v %v", info.Mode(), err)
		}
	}
	if _, err := os.Stat(h.copyDir("c-sub")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a sub-agent gets its copy only when it needs one: %v", err)
	}
	if _, err := os.Stat(h.copyDir("c-other")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a session outside the project got a copy: %v", err)
	}
	if got := h.s.indexOf(pid); !slices.Equal(got, []string{"c-a", "c-b"}) {
		t.Fatalf("index: %v", got)
	}

	renamed := h.conv.get("c-a")
	renamed.Title = "Alpha 2"
	h.upsert(h.conv.put(renamed))
	if r := h.roster("c-b"); !strings.Contains(r, "Alpha 2") {
		t.Fatalf("rename not in the roster:\n%s", r)
	}
	h.remove("c-b")
	if r := h.roster("c-a"); strings.Contains(r, "Beta") {
		t.Fatalf("a deleted session stays in the roster:\n%s", r)
	}
	// (The fake store leaves the deleted session's folder in place: nothing may be written into it any more.)
	if r := h.roster("c-b"); !strings.Contains(r, "Beta") {
		t.Fatalf("the roster was rewritten into a deleted session's folder:\n%s", r)
	}
	if got := h.open().projectOf(pid).ConversationIDs; !slices.Equal(got, []string{"c-a"}) {
		t.Fatalf("persisted index: %v", got)
	}

	// A restart reads the directory again: the index drops what is gone and adds what it missed.
	h.conv.put(&conversationsv1.ConversationItem{Id: "c-late", Title: "Late", ProjectId: pid})
	s2 := h.open()
	if err := s2.Reconcile(h.ctx); err != nil {
		t.Fatal(err)
	}
	if got := s2.indexOf(pid); !slices.Equal(got, []string{"c-a", "c-late"}) {
		t.Fatalf("reconciled index: %v", got)
	}
	h.s = s2
	if r := h.roster("c-late"); !strings.Contains(r, "Late") || !strings.Contains(r, "Alpha 2") {
		t.Fatalf("roster after reconcile:\n%s", r)
	}
}

// Deleting a project: keep (folder named after the project, everyone out of the project), keep temporary (top-level
// sessions also marked temporary), delete (refused while sessions remain; leftover sub-agent records leave).
func TestDeleteProjectDispositions(t *testing.T) {
	h := newHarness(t)
	del := func(pid string, d projectsv1.ProjectSessionsDisposition) (*projectsv1.DeleteProjectResponse, error) {
		res, err := h.s.DeleteProject(h.ctx, connect.NewRequest(&projectsv1.DeleteProjectRequest{ProjectId: pid, Sessions: d}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}

	keep := h.createProject("Keep me", nil)
	h.join("k-1", "one", keep.GetId())
	h.join("k-sub", "sub", keep.GetId(), func(c *conversationsv1.ConversationItem) {
		c.ParentConversationId, c.SubagentStatus = "k-1", "finished"
	})
	if _, err := del(keep.GetId(), projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_UNSPECIFIED); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("no disposition: %v", err)
	}
	out, err := del(keep.GetId(), projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_KEEP)
	if err != nil {
		t.Fatal(err)
	}
	if out.GetFolderId() == "" || h.conv.folders[0].GetName() != "Keep me" || len(out.GetConversationIds()) != 2 {
		t.Fatalf("keep: %+v folders=%v", out, h.conv.folders)
	}
	k1, sub := h.conv.get("k-1"), h.conv.get("k-sub")
	if k1.GetProjectId() != "" || k1.GetFolderId() != out.GetFolderId() || k1.GetTemporary() {
		t.Fatalf("kept session: %+v", k1)
	}
	if sub.GetProjectId() != "" || sub.GetFolderId() != "" {
		t.Fatalf("a sub-agent record leaves the project but stays with its session: %+v", sub)
	}
	if _, err := os.Stat(filepath.Join(h.data, "projects", keep.GetId())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("project folder left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.copyDir("k-1"), "SESSIONS.md")); err != nil {
		t.Fatalf("the session keeps its copy as ordinary files: %v", err)
	}

	tmp := h.createProject("Temp", nil)
	h.join("t-1", "one", tmp.GetId())
	h.join("t-2", "two", tmp.GetId(), func(c *conversationsv1.ConversationItem) { c.Archived = true })
	if _, err := del(tmp.GetId(), projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_KEEP_TEMPORARY); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t-1", "t-2"} {
		if c := h.conv.get(id); !c.GetTemporary() || c.GetProjectId() != "" || c.GetFolderId() == "" {
			t.Fatalf("temporary: %+v", c)
		}
	}

	gone := h.createProject("Gone", nil)
	h.join("g-1", "one", gone.GetId())
	h.join("g-sub", "sub", gone.GetId(), func(c *conversationsv1.ConversationItem) { c.ParentConversationId = "g-1" })
	if _, err := del(gone.GetId(), projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_DELETE); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		!strings.Contains(err.Error(), "g-1") {
		t.Fatalf("delete with a session left: %v", err)
	}
	if h.s.projectOf(gone.GetId()) == nil {
		t.Fatal("a refused delete removed the project")
	}
	h.remove("g-1") // the workbench deleted it the way a person does
	if _, err := del(gone.GetId(), projectsv1.ProjectSessionsDisposition_PROJECT_SESSIONS_DISPOSITION_DELETE); err != nil {
		t.Fatal(err)
	}
	if c := h.conv.get("g-sub"); c.GetProjectId() != "" {
		t.Fatalf("a leftover sub-agent record still names the deleted project: %+v", c)
	}
	list, _ := h.s.ListProjects(h.ctx, connect.NewRequest(&projectsv1.ListProjectsRequest{}))
	if len(list.Msg.GetProjects()) != 0 {
		t.Fatalf("projects left: %+v", list.Msg.GetProjects())
	}
}

// Storage (spec 17): one item per project folder, counted once; a folder that is no project is an orphan, cleaned.
func TestStorageUsage(t *testing.T) {
	h := newHarness(t)
	p := h.createProject("P", nil)
	h.join("c-1", "one", p.GetId())
	orphan := filepath.Join(h.data, "projects", "proj-orphan")
	if err := os.MkdirAll(filepath.Join(orphan, centralDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, centralDir, "HEAD"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	u := h.s.StorageUsage()
	res, err := u.ReportStorageUsage(h.ctx, connect.NewRequest(&storagev1.ReportStorageUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Msg.GetOwnedTopLevel(), []string{"projects"}) || len(res.Msg.GetItems()) != 2 {
		t.Fatalf("report: %+v", res.Msg)
	}
	for _, it := range res.Msg.GetItems() {
		if it.GetCategory() != CategoryProject || it.GetConversationId() != "" || it.GetFiles() == 0 {
			t.Fatalf("item: %+v", it)
		}
		if it.GetOrphan() != (filepath.Base(it.GetPath()) == "proj-orphan") {
			t.Fatalf("orphan flag: %+v", it)
		}
	}
	clean, err := u.CleanStorageOrphans(h.ctx, connect.NewRequest(&storagev1.CleanStorageOrphansRequest{}))
	if err != nil || clean.Msg.GetRemoved() != 1 {
		t.Fatalf("clean: %+v %v", clean, err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan not removed")
	}
	if _, err := os.Stat(filepath.Join(h.data, "projects", p.GetId(), projectFile)); err != nil {
		t.Fatalf("a live project was cleaned: %v", err)
	}
}

// A fork of a project session joins the project; while its folder is still being copied nothing may create that
// folder (session-files would refuse the copy). When it settles, its copy (copied from the source) is used as is and
// gets the current roster.
func TestForkJoinsWithoutTouchingItsFolderEarly(t *testing.T) {
	h := newHarness(t)
	p := h.createProject("F", nil)
	h.join("c-src", "Source", p.GetId())
	if text, ok := h.tool("c-src", "vantaloom_project_write", `{"path":"A.md","content":"a"}`); !ok {
		t.Fatal(text)
	}
	h.join("c-fork", "Fork · Source", p.GetId(), func(c *conversationsv1.ConversationItem) { c.ForkStatus = "running" })
	if _, err := os.Stat(h.files.scratchpad("c-fork")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the forking session's folder was created early: %v", err)
	}
	if !strings.Contains(h.roster("c-src"), "Fork · Source") {
		t.Fatal("the fork is not in the roster")
	}
	// session-files copies the source's folder (here: by hand), then the fork settles.
	copyTree(t, h.files.scratchpad("c-src"), h.files.scratchpad("c-fork"))
	settled := h.conv.get("c-fork")
	settled.ForkStatus = ""
	h.upsert(h.conv.put(settled))
	if text, ok := h.tool("c-fork", "vantaloom_project_status", `{}`); !ok || !strings.Contains(text, "files in your copy: A.md") || !strings.Contains(text, "up to date") {
		t.Fatalf("fork status: %s", text)
	}
	if r := h.roster("c-fork"); !strings.Contains(r, "Fork · Source") {
		t.Fatalf("the fork's copy has a stale roster:\n%s", r)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, _ := d.Info()
		return os.WriteFile(target, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}
