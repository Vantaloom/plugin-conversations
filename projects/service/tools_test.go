package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func mustContain(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Fatalf("%s: %q not in:\n%s", what, w, text)
		}
	}
}

func readCopy(t *testing.T, h *harness, id, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.copyDir(id), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The shared-folder tools between two sessions of one project (spec 9, 13, 14; 12-16): an up-to-date copy edits
// directly; a copy behind is refused with how far behind it is; pull, then edit; a pull that would overwrite a change
// made outside the tools fails and says so; the roster cannot be written; a session outside a project has no tools.
func TestSharedFolderTools(t *testing.T) {
	h := newHarness(t)
	p := h.createProject("Shared", nil)
	h.join("c-a", "Alpha", p.GetId())
	h.join("c-b", "Beta", p.GetId())
	h.join("c-x", "Outside", "")

	text, ok := h.tool("c-a", "vantaloom_project_status", `{}`)
	if !ok {
		t.Fatal(text)
	}
	mustContain(t, "status", text, `project: "Shared"`, h.copyDir("c-a"), "your copy is up to date with the project", "files in your copy: none yet", "SESSIONS.md")

	text, ok = h.tool("c-a", "vantaloom_project_write", `{"path":"RULES.md","content":"# Rules\n- be brief\n","message":"Start the rules"}`)
	if !ok {
		t.Fatal(text)
	}
	mustContain(t, "write", text, `committed`, `project "Shared": Start the rules`, "your copy is up to date with the project (2 commits in all)")
	if readCopy(t, h, "c-a", "RULES.md") != "# Rules\n- be brief\n" {
		t.Fatal("the writing session's copy does not have the file")
	}

	// B is behind: refused, with how far behind (told only to the agent, here).
	text, ok = h.tool("c-b", "vantaloom_project_edit", `{"path":"RULES.md","old_string":"brief","new_string":"kind"}`)
	if ok {
		t.Fatalf("an edit from a copy behind the project went through: %s", text)
	}
	mustContain(t, "behind refusal", text, "refused: your copy is 1 commits behind the project", `by "Alpha": Start the rules`, "vantaloom_project_pull")
	text, _ = h.tool("c-b", "vantaloom_project_status", `{}`)
	mustContain(t, "status behind", text, "your copy is 1 commits behind the project", "files in your copy: none yet", `"Alpha": Start the rules`)

	text, ok = h.tool("c-b", "vantaloom_project_pull", `{}`)
	if !ok {
		t.Fatal(text)
	}
	mustContain(t, "pull", text, "pulled 1 commits", "changed RULES.md", "your copy is up to date with the project")
	text, ok = h.tool("c-b", "vantaloom_project_edit", `{"path":"RULES.md","old_string":"brief","new_string":"kind"}`)
	if !ok {
		t.Fatal(text)
	}
	mustContain(t, "edit after pull", text, "Update RULES.md")
	if readCopy(t, h, "c-b", "RULES.md") != "# Rules\n- be kind\n" {
		t.Fatal("edit not in the copy")
	}

	// Now A is behind.
	if text, ok = h.tool("c-a", "vantaloom_project_delete", `{"path":"RULES.md"}`); ok {
		t.Fatalf("a delete from a copy behind went through: %s", text)
	}
	mustContain(t, "A behind", text, "1 commits behind", `by "Beta"`)

	// A changes RULES.md by hand (not through the tools); the project changes it too: the pull fails, nothing lost.
	if err := os.WriteFile(filepath.Join(h.copyDir("c-a"), "RULES.md"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	text, ok = h.tool("c-a", "vantaloom_project_pull", `{}`)
	if ok {
		t.Fatalf("a pull overwrote a local change: %s", text)
	}
	mustContain(t, "conflict", text, "not pulled: RULES.md changed in your copy outside these tools", "discard_local_changes")
	if readCopy(t, h, "c-a", "RULES.md") != "local edit" {
		t.Fatal("the local change was overwritten")
	}
	text, ok = h.tool("c-a", "vantaloom_project_pull", `{"discard_local_changes":true}`)
	if !ok {
		t.Fatal(text)
	}
	mustContain(t, "discard", text, "dropped local changes: RULES.md", "up to date")
	if readCopy(t, h, "c-a", "RULES.md") != "# Rules\n- be kind\n" {
		t.Fatal("discard did not bring the project's version")
	}

	// An edit of a file changed by hand is refused; a whole-file write replaces it.
	if err := os.WriteFile(filepath.Join(h.copyDir("c-a"), "RULES.md"), []byte("again by hand"), 0o644); err != nil {
		t.Fatal(err)
	}
	if text, ok = h.tool("c-a", "vantaloom_project_edit", `{"path":"RULES.md","old_string":"kind","new_string":"x"}`); ok {
		t.Fatalf("edit of a hand-changed file: %s", text)
	}
	mustContain(t, "dirty edit", text, "not made through these tools")
	if text, ok = h.tool("c-a", "vantaloom_project_write", `{"path":"skills\\tidy\\SKILL.md","content":"tidy up"}`); !ok {
		t.Fatal(text)
	}
	mustContain(t, "nested write", text, "Add skills/tidy/SKILL.md")

	// The roster is the system's: refused in the tool layer, whatever the spelling.
	for _, args := range []string{`{"path":"SESSIONS.md","content":"x"}`, `{"path":"./sessions.md","content":"x"}`} {
		if text, ok = h.tool("c-b", "vantaloom_project_write", args); ok {
			t.Fatalf("roster written: %s", text)
		}
		mustContain(t, "roster", text, "SESSIONS.md is kept by Vantaloom and is read-only")
	}
	if text, ok = h.tool("c-b", "vantaloom_project_delete", `{"path":"SESSIONS.md"}`); ok || !strings.Contains(text, "read-only") {
		t.Fatalf("roster delete: %s", text)
	}
	if text, ok = h.tool("c-b", "vantaloom_project_write", `{"path":"../escape.md","content":"x"}`); ok || !strings.Contains(text, "not a path inside the shared folder") {
		t.Fatalf("escape: %s", text)
	}

	if text, ok = h.tool("c-x", "vantaloom_project_status", `{}`); ok || !strings.Contains(text, "not in a Vantaloom project") {
		t.Fatalf("a session outside a project: %s", text)
	}
}

// 12-16: a copy is brought up to date when its session's agent starts working — at the turn context (before the
// prompt) and when the session starts running — and an inactive copy does not follow commits.
func TestCopyUpdatedWhenAgentBecomesActive(t *testing.T) {
	h := newHarness(t)
	p := h.createProject("Active", nil)
	h.join("c-a", "Alpha", p.GetId())
	h.join("c-b", "Beta", p.GetId())
	h.join("c-c", "Gamma", p.GetId())
	if err := h.s.Reconcile(h.ctx); err != nil {
		t.Fatal(err)
	}
	if text, ok := h.tool("c-a", "vantaloom_project_write", `{"path":"TODO.md","content":"- ship"}`); !ok {
		t.Fatal(text)
	}
	if _, err := os.Stat(filepath.Join(h.copyDir("c-b"), "TODO.md")); !os.IsNotExist(err) {
		t.Fatal("an inactive copy followed a commit")
	}

	tc := h.turnContext("c-b")
	if readCopy(t, h, "c-b", "TODO.md") != "- ship" {
		t.Fatal("the turn context did not bring the copy up to date")
	}
	mustContain(t, "turn context", tc.GetText(), "<vantaloom_project>", `project "Active"`, h.copyDir("c-b"), "SESSIONS.md", "vantaloom_project_")
	if tc.GetFingerprint() == "" || len(tc.GetReadableDirs()) != 1 || tc.GetReadableDirs()[0] != h.copyDir("c-b") {
		t.Fatalf("turn context: %+v", tc)
	}
	if strings.Contains(tc.GetText(), "behind") {
		t.Fatal("ahead / behind is told only in the tools")
	}

	// Gamma starts running (official agents get no turn context): its copy follows.
	running := h.conv.get("c-c")
	running.Running = true
	h.upsert(h.conv.put(running))
	if readCopy(t, h, "c-c", "TODO.md") != "- ship" {
		t.Fatal("starting to run did not bring the copy up to date")
	}

	if out := h.turnContext("c-outside"); out.GetFingerprint() != "" || !strings.Contains(out.GetText(), "no longer in a Vantaloom project") {
		t.Fatalf("a session outside a project: %+v", out)
	}
}

func TestToolsAreProjectSessionsOnly(t *testing.T) {
	h := newHarness(t)
	res, err := h.s.Capability().DescribeCapabilities(context.Background(), connect.NewRequest(&harnessv1.DescribeCapabilitiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.GetTools()) != 5 {
		t.Fatalf("tools: %d", len(res.Msg.GetTools()))
	}
	for _, td := range res.Msg.GetTools() {
		if !td.GetProjectSessionsOnly() || !td.GetCrossAgent() || !strings.HasPrefix(td.GetName(), "vantaloom_project_") {
			t.Errorf("%+v", td)
		}
		ro := td.GetName() == "vantaloom_project_status"
		if td.GetReadOnly() != ro || (td.GetRiskLevel() == harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY) != ro {
			t.Errorf("%s risk %v", td.GetName(), td.GetRiskLevel())
		}
	}
	// Through the capability: errors come back as an error result.
	h.join("c-a", "Alpha", h.createProject("P", nil).GetId(), func(*conversationsv1.ConversationItem) {})
	out, err := h.s.Capability().InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: "c-a", ToolName: "vantaloom_project_write", ArgumentsJson: `{"path":"SESSIONS.md","content":"x"}`,
	}))
	if err != nil || !out.Msg.GetIsError() {
		t.Fatalf("%+v %v", out, err)
	}
}
