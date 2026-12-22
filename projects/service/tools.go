package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"

	"vantaloom.dev/plugins/conversations/projects/sharedrepo"
)

// The shared-folder tools (spec 9, 14; capability harness.capability.projects): listed only for sessions in a project
// (project_sessions_only). Reading the shared folder needs no tool — it is a folder in the session's scratchpad.
// Changing it goes only through write / edit / delete: each is one commit, made only when the session's copy is on
// the project's latest commit (else refused with how far behind it is: pull first), landed on the project with one
// compare-and-swap (a commit that loses the race fails, never overwrites). The roster is refused here, in the tool
// layer. Where the copy stands against the project (ahead / behind) is told only in these results (12-16 decision).

const pluginID = "builtin.projects"

// HarnessCapability is the tools' HarnessCapabilityService.
type HarnessCapability struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	s *Service
}

func (s *Service) Capability() *HarnessCapability { return &HarnessCapability{s: s} }

const maxFileBytes = 1 << 20

const sharedFolderIntro = "The shared folder of your Vantaloom project is a git working copy in your scratchpad (`shared/`): every " +
	"session of the project has one, all of the same project history. Read it freely with your own tools. "

type toolSpec struct {
	name, title, description, schema string
	risk                             harnessv1.CapabilityRiskLevel
}

var tools = []toolSpec{
	{
		name: "vantaloom_project_status", title: "Project Shared Folder Status",
		description: sharedFolderIntro + "This tells where it is, whether your copy is on the project's latest commit (or how many " +
			"commits behind / ahead it is), files changed in it outside these tools, its files, and the latest commits. " +
			sharedrepo.RosterFile + " there lists the project's sessions (kept by Vantaloom, read-only).",
		schema: `{"type":"object","properties":{}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
	},
	{
		name: "vantaloom_project_pull", title: "Pull Project Shared Folder",
		description: "Bring your copy of the project's shared folder to the project's latest commit. Changing a file needs an up-to-date " +
			"copy. Files changed in your copy outside the tools are kept unless the project changed them too — then nothing is " +
			"pulled; `discard_local_changes: true` throws such changes (and commits made outside the tools) away and pulls.",
		schema: `{"type":"object","properties":{"discard_local_changes":{"type":"boolean","description":"Throw away changes made in your copy outside these tools"}}}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
	{
		name: "vantaloom_project_write", title: "Write Project Shared File",
		description: sharedFolderIntro + "Create or replace one file there with `content` and commit it to the project at once " +
			"(conventions, rules, to-dos, notes, skills — Markdown mostly). Only when your copy is on the project's latest commit; " +
			"otherwise pull first. `path` is relative to the shared folder. " + sharedrepo.RosterFile + " cannot be written.",
		schema: `{"type":"object","properties":{"path":{"type":"string","description":"Relative to the shared folder, e.g. RULES.md or skills/x/SKILL.md"},"content":{"type":"string","description":"The whole new content"},"message":{"type":"string","description":"Commit message, one line"}},"required":["path","content"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
	{
		name: "vantaloom_project_edit", title: "Edit Project Shared File",
		description: "Replace `old_string` with `new_string` in one file of the project's shared folder and commit it to the project at " +
			"once. `old_string` must appear exactly once unless `replace_all`. Only when your copy is on the project's latest " +
			"commit; otherwise pull first and read the file again.",
		schema: `{"type":"object","properties":{"path":{"type":"string","description":"Relative to the shared folder"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"},"message":{"type":"string","description":"Commit message, one line"}},"required":["path","old_string","new_string"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
	{
		name: "vantaloom_project_delete", title: "Delete Project Shared File",
		description: "Delete one file of the project's shared folder and commit that to the project at once. Only when your copy is on " +
			"the project's latest commit; otherwise pull first.",
		schema: `{"type":"object","properties":{"path":{"type":"string","description":"Relative to the shared folder"},"message":{"type":"string","description":"Commit message, one line"}},"required":["path"]}`,
		risk:   harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
	},
}

func (h *HarnessCapability) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	out := make([]*harnessv1.CapabilityToolDescriptor, 0, len(tools))
	for _, t := range tools {
		readOnly := t.risk == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
		out = append(out, &harnessv1.CapabilityToolDescriptor{
			Name:                t.name,
			Title:               t.title,
			Description:         t.description,
			InputSchemaJson:     t.schema,
			RiskLevel:           t.risk,
			ReadOnly:            readOnly,
			ParallelSafe:        readOnly,
			OwnerPluginId:       pluginID,
			CrossAgent:          true,
			AlwaysLoad:          true,
			ProjectSessionsOnly: true,
		})
	}
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{PluginId: pluginID, PluginVersion: "3.0.0", Tools: out}), nil
}

func (h *HarnessCapability) InvokeCapabilityTool(ctx context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	raw := []byte(strings.TrimSpace(req.Msg.GetArgumentsJson()))
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	text, err := h.s.runTool(ctx, strings.TrimSpace(req.Msg.GetConversationId()), req.Msg.GetToolName(), raw)
	if err != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: err.Error(), IsError: true}), nil
	}
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: text}), nil
}

// toolSession is the calling session in its project, with its copy open (the project lock is held).
type toolSession struct {
	m    *member
	p    *projectRecord
	c    *sharedrepo.Central
	cp   *sharedrepo.Copy
	st   sharedrepo.State
	last []sharedrepo.CommitInfo
}

func (s *Service) runTool(ctx context.Context, convID, name string, raw []byte) (string, error) {
	if !slices.ContainsFunc(tools, func(t toolSpec) bool { return t.name == name }) {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	if convID == "" {
		return "", errors.New("this tool works only inside a Vantaloom session")
	}
	m, err := s.memberFor(ctx, convID)
	if err != nil {
		return "", fmt.Errorf("read this session: %w", err)
	}
	if m == nil {
		return "", errors.New("this session is not in a Vantaloom project: the project tools work only in a project's sessions")
	}
	if !s.hasProject(m.ProjectID) {
		return "", fmt.Errorf("this session's project %s no longer exists", m.ProjectID)
	}
	if !m.settled(s.nodeID) {
		return "", errors.New("this session's folder is not ready yet (it is still being forked, or it is on another machine)")
	}
	var text string
	s.withProject(m.ProjectID, func() {
		var ts *toolSession
		if ts, err = s.openToolSession(ctx, m); err != nil {
			return
		}
		switch name {
		case "vantaloom_project_status":
			text, err = ts.status()
		case "vantaloom_project_pull":
			text, err = s.pull(ts, raw)
		case "vantaloom_project_write", "vantaloom_project_edit", "vantaloom_project_delete":
			text, err = s.change(ts, name, raw)
		}
	})
	return text, err
}

func (s *Service) openToolSession(ctx context.Context, m *member) (*toolSession, error) {
	p := s.projectOf(m.ProjectID)
	if p == nil {
		return nil, fmt.Errorf("this session's project %s no longer exists", m.ProjectID)
	}
	c, err := s.central(p.ID)
	if err != nil {
		return nil, err
	}
	cp, err := s.copyFor(ctx, p.ID, m.ID, true)
	if err != nil {
		return nil, fmt.Errorf("your copy of the shared folder: %w", err)
	}
	st, err := cp.State()
	if err != nil {
		return nil, err
	}
	last, err := c.Log(1)
	if err != nil {
		return nil, err
	}
	return &toolSession{m: m, p: p, c: c, cp: cp, st: st, last: last}, nil
}

// standing is where the copy stands, in one line (ahead / behind are told only here, 12-16).
func (ts *toolSession) standing() string {
	st := ts.st
	switch {
	case st.Ahead > 0 && st.Behind > 0:
		return fmt.Sprintf("your copy is %d commits behind the project and has %d commits of its own (made outside these tools)", st.Behind, st.Ahead)
	case st.Ahead > 0:
		return fmt.Sprintf("your copy has %d commits the project does not (made outside these tools)", st.Ahead)
	case st.Behind > 0:
		return fmt.Sprintf("your copy is %d commits behind the project (it is on %s; the latest is %s)", st.Behind, shortHash(st.Base.String()), ts.latest())
	}
	return fmt.Sprintf("your copy is up to date with the project (commit %s)", shortHash(st.Tip.String()))
}

func (ts *toolSession) latest() string {
	if len(ts.last) == 0 {
		return shortHash(ts.st.Tip.String())
	}
	l := ts.last[0]
	return fmt.Sprintf("%s by %q: %s", shortHash(l.Hash.String()), l.Author, firstLine(l.Message))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func (ts *toolSession) status() (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "project: %q (%s)\n", ts.p.Title, ts.p.ID)
	fmt.Fprintf(&b, "shared folder (your copy): %s\n", ts.cp.Dir())
	fmt.Fprintf(&b, "%s\n", ts.standing())
	if len(ts.st.Dirty) > 0 {
		fmt.Fprintf(&b, "changed in your copy outside these tools (not shared): %s\n", strings.Join(ts.st.Dirty, ", "))
	}
	files, err := ts.cp.Files()
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		b.WriteString("files in your copy: none yet\n")
	} else {
		fmt.Fprintf(&b, "files in your copy: %s\n", strings.Join(files, ", "))
	}
	fmt.Fprintf(&b, "%s: the project's sessions, kept by Vantaloom (read-only)\n", sharedrepo.RosterFile)
	log, err := ts.c.Log(8)
	if err != nil {
		return "", err
	}
	b.WriteString("latest commits:\n")
	for _, l := range log {
		fmt.Fprintf(&b, "  %s %s %q: %s\n", shortHash(l.Hash.String()), l.When.Local().Format("2006-01-02 15:04"), l.Author, firstLine(l.Message))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (s *Service) pull(ts *toolSession, raw []byte) (string, error) {
	var p struct {
		Discard bool `json:"discard_local_changes"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	res, err := ts.cp.Update(p.Discard)
	var lc *sharedrepo.LocalChangesError
	switch {
	case errors.As(err, &lc):
		return "", fmt.Errorf("not pulled: %s changed in your copy outside these tools, and the project changed them too. "+
			"Run vantaloom_project_pull with discard_local_changes: true to drop your local changes (they are not shared), then pull", strings.Join(lc.Paths, ", "))
	case errors.Is(err, sharedrepo.ErrDiverged):
		return "", fmt.Errorf("not pulled: %s. Changes to the shared folder go only through these tools; "+
			"run vantaloom_project_pull with discard_local_changes: true to drop them", ts.standing())
	case err != nil:
		return "", err
	}
	if ts.st, err = ts.cp.State(); err != nil {
		return "", err
	}
	var b strings.Builder
	switch {
	case res.Commits > 0:
		fmt.Fprintf(&b, "pulled %d commits (%s → %s)", res.Commits, shortHash(res.From.String()), shortHash(res.To.String()))
		if len(res.Changed) > 0 {
			fmt.Fprintf(&b, ": changed %s", strings.Join(res.Changed, ", "))
		}
		b.WriteString("\n")
	case len(res.Discarded) == 0:
		b.WriteString("already up to date\n")
	}
	if len(res.Discarded) > 0 {
		fmt.Fprintf(&b, "dropped local changes: %s\n", strings.Join(res.Discarded, ", "))
	}
	b.WriteString(ts.standing())
	if len(ts.st.Dirty) > 0 {
		fmt.Fprintf(&b, "\nstill changed in your copy outside these tools (not shared): %s", strings.Join(ts.st.Dirty, ", "))
	}
	return b.String(), nil
}

type changeArgs struct {
	Path       string  `json:"path"`
	Content    *string `json:"content"`
	OldString  string  `json:"old_string"`
	NewString  string  `json:"new_string"`
	ReplaceAll bool    `json:"replace_all"`
	Message    string  `json:"message"`
}

// change is write / edit / delete: refused unless the copy is exactly on the project's latest commit, then one commit
// landed on the project, then the copy follows.
func (s *Service) change(ts *toolSession, name string, raw []byte) (string, error) {
	var a changeArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	path, err := sharedrepo.CleanPath(ts.cp.Dir(), a.Path)
	if err != nil {
		return "", fmt.Errorf("refused: %w", err)
	}
	st := ts.st
	if st.Ahead > 0 {
		return "", fmt.Errorf("refused: %s. Changes to the shared folder go only through these tools; run vantaloom_project_pull "+
			"with discard_local_changes: true to drop them, then make your change", ts.standing())
	}
	if st.Behind > 0 {
		return "", fmt.Errorf("refused: %s. Pull first with vantaloom_project_pull, read the file again, then make your change", ts.standing())
	}
	committed, exists, err := ts.cp.Committed(path)
	if err != nil {
		return "", err
	}
	var change sharedrepo.Change
	verb := "Update"
	switch name {
	case "vantaloom_project_write":
		if a.Content == nil {
			return "", errors.New("content is required (it may be empty)")
		}
		if len(*a.Content) > maxFileBytes {
			return "", fmt.Errorf("content too large: %d bytes, the limit is %d", len(*a.Content), maxFileBytes)
		}
		if exists && string(committed) == *a.Content {
			return fmt.Sprintf("%s already has exactly this content: nothing to commit\n%s", path, ts.standing()), nil
		}
		if !exists {
			verb = "Add"
		}
		change = sharedrepo.Change{Path: path, Content: []byte(*a.Content)}
	case "vantaloom_project_edit":
		if !exists {
			return "", fmt.Errorf("%s is not in the shared folder (create it with vantaloom_project_write)", path)
		}
		if slices.Contains(st.Dirty, path) {
			return "", fmt.Errorf("refused: %s has changes in your copy that were not made through these tools. Drop them with "+
				"vantaloom_project_pull (discard_local_changes: true) and edit again, or replace the whole file with vantaloom_project_write", path)
		}
		if a.OldString == "" || a.OldString == a.NewString {
			return "", errors.New("old_string must be non-empty and differ from new_string")
		}
		if !utf8.Valid(committed) {
			return "", fmt.Errorf("%s is not text", path)
		}
		text := string(committed)
		n := strings.Count(text, a.OldString)
		switch {
		case n == 0:
			return "", fmt.Errorf("old_string not found in %s", path)
		case n > 1 && !a.ReplaceAll:
			return "", fmt.Errorf("old_string appears %d times in %s: give more context to make it unique, or replace_all: true", n, path)
		}
		if a.ReplaceAll {
			text = strings.ReplaceAll(text, a.OldString, a.NewString)
		} else {
			text = strings.Replace(text, a.OldString, a.NewString, 1)
		}
		if len(text) > maxFileBytes {
			return "", fmt.Errorf("the edited file would be %d bytes, the limit is %d", len(text), maxFileBytes)
		}
		change = sharedrepo.Change{Path: path, Content: []byte(text)}
	case "vantaloom_project_delete":
		if !exists {
			return "", fmt.Errorf("%s is not in the shared folder", path)
		}
		verb = "Delete"
		change = sharedrepo.Change{Path: path, Delete: true}
	}
	msg := firstLine(a.Message)
	if msg == "" {
		msg = verb + " " + path
	}
	author := sharedrepo.Author{Name: ts.m.Title, Email: ts.m.ID + "@session.vantaloom"}
	if strings.TrimSpace(author.Name) == "" {
		author.Name = ts.m.ID
	}
	hash, err := ts.c.Commit(st.Base, []sharedrepo.Change{change}, msg+"\n\nSession: "+ts.m.ID, author, s.now())
	if errors.Is(err, sharedrepo.ErrConflict) {
		return "", fmt.Errorf("not committed: %v. Pull with vantaloom_project_pull, read the file again, and make your change again", err)
	}
	if err != nil {
		return "", err
	}
	total, _ := ts.c.Count()
	if _, err := ts.cp.Landed(hash, []string{path}); err != nil {
		return "", fmt.Errorf("committed %s to the project, but your copy could not follow (%v): pull with vantaloom_project_pull", shortHash(hash.String()), err)
	}
	return fmt.Sprintf("committed %s to project %q: %s\nyour copy is up to date with the project (%d commits in all)", shortHash(hash.String()), ts.p.Title, msg, total), nil
}
