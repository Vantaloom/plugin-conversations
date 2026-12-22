package sharedrepo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
)

var (
	// ErrNotACopy: the folder where a copy belongs holds something else.
	ErrNotACopy = errors.New("not a copy of this project's shared folder")
	// ErrDiverged: the copy has commits the project does not (made outside the tools).
	ErrDiverged = errors.New("the copy has commits the project does not have")
	// ErrLocalChanges: files changed in the copy outside the tools are in the way.
	ErrLocalChanges = errors.New("the copy has changes that were not committed through the tools")
)

// LocalChangesError lists the files changed outside the tools that block an update.
type LocalChangesError struct {
	Paths []string
}

func (e *LocalChangesError) Error() string {
	return fmt.Sprintf("%v: %s", ErrLocalChanges, strings.Join(e.Paths, ", "))
}

func (e *LocalChangesError) Unwrap() error { return ErrLocalChanges }

// Copy is one session's working copy of the shared folder. Not safe for concurrent use: the caller serialises per
// project.
type Copy struct {
	dir     string
	central *Central
}

// State is where a copy stands against the project (after fetching the project's commits into it).
type State struct {
	// Base: the commit the copy is on; Tip: the project's latest.
	Base, Tip plumbing.Hash
	// Ahead: commits the copy has that the project does not; Behind: the other way round.
	Ahead, Behind int
	// Dirty: files that differ from Base on disk (changed, added or deleted outside the tools), sorted.
	Dirty []string
}

// UpToDate: on the project's latest commit with nothing of its own.
func (s State) UpToDate() bool { return s.Base == s.Tip && s.Ahead == 0 }

// UpdateResult is what an update of a copy did.
type UpdateResult struct {
	From, To plumbing.Hash
	// Commits: how many commits the copy moved forward.
	Commits int
	// Changed: files written or removed in the copy.
	Changed []string
	// Discarded: files changed outside the tools that were thrown away (discard only).
	Discarded []string
}

// OpenCopy opens the copy at dir, creating it (on the project's latest commit) when dir does not exist or is empty.
func OpenCopy(dir string, central *Central) (*Copy, error) {
	cp := &Copy{dir: dir, central: central}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		repo, err := cp.open()
		if err != nil {
			return nil, err
		}
		if err := cp.checkOrigin(repo); err != nil {
			return nil, err
		}
		return cp, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("%w: %s already holds other files", ErrNotACopy, dir)
	}
	if err := cp.create(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return cp, nil
}

// Dir is the copy's folder.
func (cp *Copy) Dir() string { return cp.dir }

func (cp *Copy) open() (*git.Repository, error) {
	repo, err := git.PlainOpen(cp.dir)
	if err != nil {
		return nil, fmt.Errorf("open the copy %s: %w", cp.dir, err)
	}
	return repo, nil
}

// checkOrigin: a copy names its central repository as origin (informational: objects never travel over it).
func (cp *Copy) checkOrigin(repo *git.Repository) error {
	rem, err := repo.Remote("origin")
	if err != nil || len(rem.Config().URLs) == 0 {
		return fmt.Errorf("%w: %s has no origin", ErrNotACopy, cp.dir)
	}
	if !samePath(rem.Config().URLs[0], cp.central.dir) {
		return fmt.Errorf("%w: %s belongs to %s", ErrNotACopy, cp.dir, rem.Config().URLs[0])
	}
	return nil
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if os.PathSeparator == '\\' {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func (cp *Copy) create() error {
	repo, err := git.PlainInitWithOptions(cp.dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: Branch}})
	if err != nil {
		return fmt.Errorf("create the copy %s: %w", cp.dir, err)
	}
	if _, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{cp.central.dir}}); err != nil {
		return err
	}
	// The roster is Vantaloom's, not part of the history: ignored here so it never shows as a change.
	if err := os.WriteFile(filepath.Join(cp.dir, ".git", "info", "exclude"), []byte("/"+RosterFile+"\n"), 0o644); err != nil {
		if err := os.MkdirAll(filepath.Join(cp.dir, ".git", "info"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(cp.dir, ".git", "info", "exclude"), []byte("/"+RosterFile+"\n"), 0o644); err != nil {
			return err
		}
	}
	tip, err := cp.central.Head()
	if err != nil {
		return err
	}
	if err := cp.fetch(repo, tip); err != nil {
		return err
	}
	if err := repo.Storer.SetReference(plumbing.NewHashReference(Branch, tip)); err != nil {
		return err
	}
	w, err := repo.Worktree()
	if err != nil {
		return err
	}
	return w.Reset(&git.ResetOptions{Commit: tip, Mode: git.HardReset})
}

// fetch brings the project's commits up to tip into the copy.
func (cp *Copy) fetch(repo *git.Repository, tip plumbing.Hash) error {
	central, err := cp.central.open()
	if err != nil {
		return err
	}
	base, _ := headOf(repo)
	return transfer(central.Storer, repo.Storer, tip, base)
}

func headOf(repo *git.Repository) (plumbing.Hash, error) {
	ref, err := repo.Storer.Reference(Branch)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return ref.Hash(), nil
}

// State fetches the project's latest commits into the copy and says where the copy stands.
func (cp *Copy) State() (State, error) {
	repo, err := cp.open()
	if err != nil {
		return State{}, err
	}
	return cp.state(repo)
}

func (cp *Copy) state(repo *git.Repository) (State, error) {
	tip, err := cp.central.Head()
	if err != nil {
		return State{}, err
	}
	if err := cp.fetch(repo, tip); err != nil {
		return State{}, err
	}
	base, err := headOf(repo)
	if err != nil {
		return State{}, fmt.Errorf("read the copy's commit: %w", err)
	}
	ahead, behind, err := aheadBehind(repo.Storer, base, tip)
	if err != nil {
		return State{}, err
	}
	dirty, err := cp.dirty(repo, base)
	if err != nil {
		return State{}, err
	}
	return State{Base: base, Tip: tip, Ahead: ahead, Behind: behind, Dirty: dirty}, nil
}

// dirty lists the files whose content on disk differs from base (by content, not by timestamps): changed, added and
// deleted. .git and the roster are not the history's.
func (cp *Copy) dirty(repo *git.Repository, base plumbing.Hash) ([]string, error) {
	committed, err := flattenCommit(repo.Storer, base)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	err = filepath.WalkDir(cp.dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(cp.dir, path)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if isRoster(rel) || !d.Type().IsRegular() {
			return nil
		}
		seen[rel] = true
		e, ok := committed[rel]
		if !ok {
			out = append(out, rel)
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if blobHash(data) != e.hash {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("look at the copy %s: %w", cp.dir, err)
	}
	for p := range committed {
		if !seen[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Update moves the copy to the project's latest commit. Files changed outside the tools stay as they are unless an
// incoming change touches them (then LocalChangesError, nothing changes); a copy with commits of its own cannot move
// (ErrDiverged). discard throws local changes and commits away instead.
func (cp *Copy) Update(discard bool) (UpdateResult, error) {
	repo, err := cp.open()
	if err != nil {
		return UpdateResult{}, err
	}
	st, err := cp.state(repo)
	if err != nil {
		return UpdateResult{}, err
	}
	return cp.moveTo(repo, st, st.Tip, discard, nil)
}

// Landed moves the copy onto a commit the tools just made from its own base: the files the commit wrote are written
// as committed even when they had changes of their own (the agent asked for exactly that content).
func (cp *Copy) Landed(commit plumbing.Hash, paths []string) (UpdateResult, error) {
	repo, err := cp.open()
	if err != nil {
		return UpdateResult{}, err
	}
	st, err := cp.state(repo)
	if err != nil {
		return UpdateResult{}, err
	}
	force := map[string]bool{}
	for _, p := range paths {
		force[p] = true
	}
	return cp.moveTo(repo, st, commit, false, force)
}

func (cp *Copy) moveTo(repo *git.Repository, st State, to plumbing.Hash, discard bool, force map[string]bool) (UpdateResult, error) {
	res := UpdateResult{From: st.Base, To: to}
	if st.Base == to && (!discard || len(st.Dirty) == 0) {
		return res, nil
	}
	w, err := repo.Worktree()
	if err != nil {
		return res, err
	}
	if discard {
		if err := repo.Storer.SetReference(plumbing.NewHashReference(Branch, to)); err != nil {
			return res, err
		}
		// go-git's hard reset also removes ignored files: the roster is put back as it was.
		roster := filepath.Join(cp.dir, RosterFile)
		saved, rosterErr := os.ReadFile(roster)
		if err := w.Reset(&git.ResetOptions{Commit: to, Mode: git.HardReset}); err != nil {
			return res, fmt.Errorf("reset the copy: %w", err)
		}
		if rosterErr == nil {
			if _, err := os.Stat(roster); errors.Is(err, fs.ErrNotExist) {
				if err := os.WriteFile(roster, saved, 0o444); err != nil {
					return res, err
				}
			}
		}
		left, err := cp.dirty(repo, to)
		if err != nil {
			return res, err
		}
		for _, p := range left { // untracked files a hard reset leaves behind
			if err := os.Remove(filepath.Join(cp.dir, filepath.FromSlash(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return res, err
			}
		}
		res.Discarded = st.Dirty
		_, behind, _ := aheadBehind(repo.Storer, st.Base, to)
		res.Commits = behind
		return res, nil
	}
	if st.Ahead > 0 {
		return res, fmt.Errorf("%w (%d)", ErrDiverged, st.Ahead)
	}
	from, err := flattenCommit(repo.Storer, st.Base)
	if err != nil {
		return res, err
	}
	next, err := flattenCommit(repo.Storer, to)
	if err != nil {
		return res, err
	}
	var changed []string
	for p, e := range next {
		if old, ok := from[p]; !ok || old.hash != e.hash {
			changed = append(changed, p)
		}
	}
	for p := range from {
		if _, ok := next[p]; !ok {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	dirty := map[string]bool{}
	for _, p := range st.Dirty {
		dirty[p] = true
	}
	var blocked []string
	for _, p := range changed {
		if dirty[p] && !force[p] {
			blocked = append(blocked, p)
		}
	}
	if len(blocked) > 0 {
		return res, &LocalChangesError{Paths: blocked}
	}
	for _, p := range changed {
		abs := filepath.Join(cp.dir, filepath.FromSlash(p))
		e, keep := next[p]
		if !keep {
			if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return res, err
			}
			removeEmptyParents(cp.dir, filepath.Dir(abs))
			continue
		}
		data, err := readBlob(repo.Storer, e.hash)
		if err != nil {
			return res, err
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return res, err
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			return res, err
		}
	}
	// The index follows the commit; files changed outside the tools stay changed on disk.
	if err := w.Reset(&git.ResetOptions{Commit: to, Mode: git.MixedReset}); err != nil {
		return res, fmt.Errorf("move the copy to %s: %w", short(to), err)
	}
	_, behind, _ := aheadBehind(repo.Storer, st.Base, to)
	res.Commits = behind
	res.Changed = changed
	return res, nil
}

// removeEmptyParents removes now-empty folders from dir up to (not including) root.
func removeEmptyParents(root, dir string) {
	for {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return
		}
		if os.Remove(dir) != nil { // not empty (or gone)
			return
		}
		dir = filepath.Dir(dir)
	}
}

// Committed reads a file as the copy's commit has it (ok = false when that commit has no such file).
func (cp *Copy) Committed(path string) (data []byte, ok bool, err error) {
	repo, err := cp.open()
	if err != nil {
		return nil, false, err
	}
	base, err := headOf(repo)
	if err != nil {
		return nil, false, err
	}
	files, err := flattenCommit(repo.Storer, base)
	if err != nil {
		return nil, false, err
	}
	e, found := files[path]
	if !found {
		return nil, false, nil
	}
	data, err = readBlob(repo.Storer, e.hash)
	return data, err == nil, err
}

// Files lists the files of the copy's commit, sorted.
func (cp *Copy) Files() ([]string, error) {
	repo, err := cp.open()
	if err != nil {
		return nil, err
	}
	base, err := headOf(repo)
	if err != nil {
		return nil, err
	}
	files, err := flattenCommit(repo.Storer, base)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}
