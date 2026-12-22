package sharedrepo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
)

// Branch is the one branch of a shared folder.
const Branch = plumbing.Main

// committer is who every commit of the shared folder is committed by; the author is the session.
var committer = object.Signature{Name: "Vantaloom", Email: "vantaloom@localhost"}

// ErrConflict: the central repository moved on between reading its head and committing — the commit did not land.
var ErrConflict = errors.New("the project's shared folder got a new commit meanwhile")

// Author is the session a commit is made for.
type Author struct {
	Name  string
	Email string
}

// Central is a project's central repository (bare). Not safe for concurrent use: the caller serialises per project.
type Central struct {
	dir string
}

// CommitInfo is one commit, for status texts.
type CommitInfo struct {
	Hash    plumbing.Hash
	Author  string
	Email   string
	When    time.Time
	Message string
}

// InitCentral creates the central repository at dir with one empty commit on main.
func InitCentral(dir string, when time.Time) (*Central, error) {
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("shared folder repository %s already exists", dir)
	}
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{Bare: true, InitOptions: git.InitOptions{DefaultBranch: Branch}})
	if err != nil {
		return nil, fmt.Errorf("create shared folder repository: %w", err)
	}
	tree, err := buildTree(repo.Storer, nil, nil)
	if err != nil {
		return nil, err
	}
	sig := committer
	sig.When = when
	h, err := writeCommit(repo.Storer, &object.Commit{Author: sig, Committer: sig, Message: "工程共享文件夹\n", TreeHash: tree})
	if err != nil {
		return nil, err
	}
	if err := repo.Storer.SetReference(plumbing.NewHashReference(Branch, h)); err != nil {
		return nil, err
	}
	return &Central{dir: dir}, nil
}

// OpenCentral opens an existing central repository.
func OpenCentral(dir string) (*Central, error) {
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return nil, fmt.Errorf("shared folder repository %s: %w", dir, err)
	}
	return &Central{dir: dir}, nil
}

// Dir is where the central repository is.
func (c *Central) Dir() string { return c.dir }

func (c *Central) open() (*git.Repository, error) {
	repo, err := git.PlainOpen(c.dir)
	if err != nil {
		return nil, fmt.Errorf("open shared folder repository %s: %w", c.dir, err)
	}
	return repo, nil
}

// Head is the latest commit of the shared folder.
func (c *Central) Head() (plumbing.Hash, error) {
	repo, err := c.open()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	ref, err := repo.Storer.Reference(Branch)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("read the shared folder's latest commit: %w", err)
	}
	return ref.Hash(), nil
}

// Commit makes one commit of changes on top of base and moves main from base to it in one compare-and-swap.
// ErrConflict when main is no longer base; then nothing changed (the unreferenced objects are harmless).
func (c *Central) Commit(base plumbing.Hash, changes []Change, message string, author Author, when time.Time) (plumbing.Hash, error) {
	repo, err := c.open()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	cur, err := repo.Storer.Reference(Branch)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if cur.Hash() != base {
		return plumbing.ZeroHash, fmt.Errorf("%w (%s, not %s)", ErrConflict, short(cur.Hash()), short(base))
	}
	files, err := flattenCommit(repo.Storer, base)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tree, err := buildTree(repo.Storer, files, changes)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	a := object.Signature{Name: author.Name, Email: author.Email, When: when}
	cm := committer
	cm.When = when
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "Update"
	}
	h, err := writeCommit(repo.Storer, &object.Commit{Author: a, Committer: cm, Message: msg + "\n", TreeHash: tree, ParentHashes: []plumbing.Hash{base}})
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := repo.Storer.CheckAndSetReference(plumbing.NewHashReference(Branch, h), plumbing.NewHashReference(Branch, base)); err != nil {
		if errors.Is(err, storage.ErrReferenceHasChanged) {
			return plumbing.ZeroHash, ErrConflict
		}
		return plumbing.ZeroHash, fmt.Errorf("move the shared folder to the new commit: %w", err)
	}
	return h, nil
}

// Log is up to n commits from the latest, newest first (first parents).
func (c *Central) Log(n int) ([]CommitInfo, error) {
	repo, err := c.open()
	if err != nil {
		return nil, err
	}
	ref, err := repo.Storer.Reference(Branch)
	if err != nil {
		return nil, err
	}
	var out []CommitInfo
	h := ref.Hash()
	for len(out) < n && !h.IsZero() {
		cm, err := object.GetCommit(repo.Storer, h)
		if err != nil {
			return nil, err
		}
		out = append(out, CommitInfo{Hash: h, Author: cm.Author.Name, Email: cm.Author.Email, When: cm.Author.When, Message: strings.TrimSpace(cm.Message)})
		if len(cm.ParentHashes) == 0 {
			break
		}
		h = cm.ParentHashes[0]
	}
	return out, nil
}

// Count is how many commits the shared folder has.
func (c *Central) Count() (int, error) {
	repo, err := c.open()
	if err != nil {
		return 0, err
	}
	ref, err := repo.Storer.Reference(Branch)
	if err != nil {
		return 0, err
	}
	all, err := ancestors(repo.Storer, ref.Hash())
	return len(all), err
}
