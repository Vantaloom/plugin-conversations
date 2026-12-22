package sharedrepo

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
)

func newCentral(t *testing.T) *Central {
	t.Helper()
	c, err := InitCentral(filepath.Join(t.TempDir(), "shared.git"), time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func openCopy(t *testing.T, c *Central) *Copy {
	t.Helper()
	cp, err := OpenCopy(filepath.Join(t.TempDir(), "scratchpad", "shared"), c)
	if err != nil {
		t.Fatal(err)
	}
	return cp
}

func state(t *testing.T, cp *Copy) State {
	t.Helper()
	st, err := cp.State()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func readFile(t *testing.T, cp *Copy, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cp.Dir(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// commit lands changes from the copy's own base the way the tools do: central first, then the copy follows.
func commit(t *testing.T, c *Central, cp *Copy, changes ...Change) {
	t.Helper()
	st := state(t, cp)
	h, err := c.Commit(st.Base, changes, "edit", Author{Name: "s", Email: "s@vantaloom.session"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, ch := range changes {
		paths = append(paths, ch.Path)
	}
	if _, err := cp.Landed(h, paths); err != nil {
		t.Fatal(err)
	}
}

func TestCopiesShareCommitsAndCountBehind(t *testing.T) {
	c := newCentral(t)
	a, b := openCopy(t, c), openCopy(t, c)
	if st := state(t, a); !st.UpToDate() || len(st.Dirty) != 0 {
		t.Fatalf("a fresh copy: %+v", st)
	}

	commit(t, c, a, Change{Path: "RULES.md", Content: []byte("# rules\n")}, Change{Path: "skills/x/SKILL.md", Content: []byte("skill")})
	commit(t, c, a, Change{Path: "TODO.md", Content: []byte("- one\n")})
	if got := readFile(t, a, "skills/x/SKILL.md"); got != "skill" {
		t.Fatalf("a nested file: %q", got)
	}
	if st := state(t, a); !st.UpToDate() || len(st.Dirty) != 0 {
		t.Fatalf("the committing copy follows its commits: %+v", st)
	}
	st := state(t, b)
	if st.Behind != 2 || st.Ahead != 0 {
		t.Fatalf("the other copy should be 2 behind: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(b.Dir(), "RULES.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an inactive copy does not follow commits by itself: %v", err)
	}

	res, err := b.Update(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 2 || !slices.Equal(res.Changed, []string{"RULES.md", "TODO.md", "skills/x/SKILL.md"}) {
		t.Fatalf("update: %+v", res)
	}
	if st := state(t, b); !st.UpToDate() || len(st.Dirty) != 0 || readFile(t, b, "TODO.md") != "- one\n" {
		t.Fatalf("after update: %+v", st)
	}
	n, err := c.Count()
	if err != nil || n != 3 {
		t.Fatalf("commits: %d %v", n, err)
	}

	commit(t, c, b, Change{Path: "skills/x/SKILL.md", Delete: true})
	if _, err := os.Stat(filepath.Join(b.Dir(), "skills")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a delete leaves no empty folder behind: %v", err)
	}
	if res, err := a.Update(false); err != nil || !slices.Equal(res.Changed, []string{"skills/x/SKILL.md"}) {
		t.Fatalf("a follows the delete: %+v %v", res, err)
	}
	log, err := c.Log(10)
	if err != nil || len(log) != 4 || log[0].Author != "s" || log[3].Author != "Vantaloom" {
		t.Fatalf("log: %+v %v", log, err)
	}
}

// A commit from a stale base never lands (compare-and-swap on the branch).
func TestCommitFromStaleBaseConflicts(t *testing.T) {
	c := newCentral(t)
	a, b := openCopy(t, c), openCopy(t, c)
	stale := state(t, b).Base
	commit(t, c, a, Change{Path: "A.md", Content: []byte("a")})
	tip, _ := c.Head()
	_, err := c.Commit(stale, []Change{{Path: "A.md", Content: []byte("b")}}, "late", Author{Name: "b"}, time.Now())
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected a conflict, got %v", err)
	}
	if now, _ := c.Head(); now != tip {
		t.Fatal("a conflicting commit moved the branch")
	}
	if _, err := c.Commit(tip, []Change{{Path: "nope.md", Delete: true}}, "x", Author{Name: "b"}, time.Now()); !errors.Is(err, ErrNoSuchFile) {
		t.Fatalf("deleting a missing file: %v", err)
	}
}

// Files changed outside the tools: kept through an update that does not touch them; an update that would overwrite
// one fails and changes nothing; discard throws them away (untracked ones too). The roster never counts.
func TestUpdateKeepsOrRefusesLocalChanges(t *testing.T) {
	c := newCentral(t)
	a, b := openCopy(t, c), openCopy(t, c)
	commit(t, c, a, Change{Path: "A.md", Content: []byte("a1")}, Change{Path: "B.md", Content: []byte("b1")})
	if _, err := b.Update(false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dir(), RosterFile), []byte("roster"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dir(), "B.md"), []byte("b-local"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := state(t, b); !slices.Equal(st.Dirty, []string{"B.md"}) {
		t.Fatalf("dirty: %+v", st)
	}

	commit(t, c, a, Change{Path: "A.md", Content: []byte("a2")})
	if res, err := b.Update(false); err != nil || !slices.Equal(res.Changed, []string{"A.md"}) {
		t.Fatalf("an update past an untouched local change: %+v %v", res, err)
	}
	if readFile(t, b, "B.md") != "b-local" || readFile(t, b, "A.md") != "a2" {
		t.Fatal("the local change or the update got lost")
	}

	commit(t, c, a, Change{Path: "B.md", Content: []byte("b2")})
	_, err := b.Update(false)
	var lc *LocalChangesError
	if !errors.As(err, &lc) || !slices.Equal(lc.Paths, []string{"B.md"}) {
		t.Fatalf("expected a local-changes conflict on B.md, got %v", err)
	}
	if st := state(t, b); st.Behind != 1 || readFile(t, b, "B.md") != "b-local" {
		t.Fatalf("a refused update changed something: %+v", st)
	}

	if err := os.WriteFile(filepath.Join(b.Dir(), "stray.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := b.Update(true)
	if err != nil || !slices.Equal(res.Discarded, []string{"B.md", "stray.md"}) {
		t.Fatalf("discard: %+v %v", res, err)
	}
	if st := state(t, b); !st.UpToDate() || len(st.Dirty) != 0 || readFile(t, b, "B.md") != "b2" {
		t.Fatalf("after discard: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(b.Dir(), "stray.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("discard left an untracked file")
	}
	if readFile(t, b, RosterFile) != "roster" {
		t.Fatal("the roster is not the history's to discard")
	}
}

// A copy with commits of its own (someone ran git in it) does not move unless asked to discard them.
func TestDivergedCopy(t *testing.T) {
	c := newCentral(t)
	a, b := openCopy(t, c), openCopy(t, c)
	repo, err := git.PlainOpen(b.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dir(), "own.md"), []byte("own"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, _ := repo.Worktree()
	if _, err := w.Add("own.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Commit("own", &git.CommitOptions{Author: &committer}); err != nil {
		t.Fatal(err)
	}
	commit(t, c, a, Change{Path: "A.md", Content: []byte("a")})
	st := state(t, b)
	if st.Ahead != 1 || st.Behind != 1 {
		t.Fatalf("diverged: %+v", st)
	}
	if _, err := b.Update(false); !errors.Is(err, ErrDiverged) {
		t.Fatalf("expected ErrDiverged, got %v", err)
	}
	if _, err := b.Update(true); err != nil {
		t.Fatal(err)
	}
	if st := state(t, b); !st.UpToDate() || len(st.Dirty) != 0 {
		t.Fatalf("after discarding its own commit: %+v", st)
	}
}

func TestOpenCopyRefusesForeignFolders(t *testing.T) {
	c1, c2 := newCentral(t), newCentral(t)
	cp := openCopy(t, c1)
	if _, err := OpenCopy(cp.Dir(), c2); !errors.Is(err, ErrNotACopy) {
		t.Fatalf("a copy of another project: %v", err)
	}
	busy := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(busy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(busy, "mine.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCopy(busy, c1); !errors.Is(err, ErrNotACopy) {
		t.Fatalf("a folder with other files: %v", err)
	}
	if again, err := OpenCopy(cp.Dir(), c1); err != nil || again.Dir() != cp.Dir() {
		t.Fatalf("reopen: %v", err)
	}
}

func TestCleanPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "shared")
	ok := map[string]string{
		"RULES.md":                          "RULES.md",
		`skills\x\SKILL.md`:                 "skills/x/SKILL.md",
		"./notes/a.md":                      "notes/a.md",
		filepath.Join(root, "docs", "b.md"): "docs/b.md",
	}
	for in, want := range ok {
		if got, err := CleanPath(root, in); err != nil || got != want {
			t.Errorf("%q → %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "../x.md", "a/../../x", ".git/config", ".GIT/HEAD", "a//b", "con.md", "a:b", filepath.Join(filepath.Dir(root), "x.md")} {
		if _, err := CleanPath(root, in); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%q: want ErrInvalidPath, got %v", in, err)
		}
	}
	for _, in := range []string{"SESSIONS.md", "sessions.md", "./SESSIONS.md"} {
		if _, err := CleanPath(root, in); !errors.Is(err, ErrRosterReadOnly) {
			t.Errorf("%q: want ErrRosterReadOnly, got %v", in, err)
		}
	}
	if got, err := CleanPath(root, "notes/SESSIONS.md"); err != nil || got != "notes/SESSIONS.md" {
		t.Errorf("a SESSIONS.md below the top is an ordinary file: %q %v", got, err)
	}
}
