package sharedrepo

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// fileEntry is one file of a tree, by its full slash path.
type fileEntry struct {
	mode filemode.FileMode
	hash plumbing.Hash
}

// flattenCommit lists every file of a commit's tree (zero hash = no commit = no files).
func flattenCommit(s storer.EncodedObjectStorer, commit plumbing.Hash) (map[string]fileEntry, error) {
	out := map[string]fileEntry{}
	if commit.IsZero() {
		return out, nil
	}
	c, err := object.GetCommit(s, commit)
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", short(commit), err)
	}
	t, err := object.GetTree(s, c.TreeHash)
	if err != nil {
		return nil, fmt.Errorf("read tree of %s: %w", short(commit), err)
	}
	err = t.Files().ForEach(func(f *object.File) error {
		out[f.Name] = fileEntry{mode: f.Mode, hash: f.Hash}
		return nil
	})
	return out, err
}

// readBlob reads a blob's bytes.
func readBlob(s storer.EncodedObjectStorer, h plumbing.Hash) ([]byte, error) {
	b, err := object.GetBlob(s, h)
	if err != nil {
		return nil, err
	}
	r, err := b.Reader()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// writeBlob stores bytes as a blob.
func writeBlob(s storer.EncodedObjectStorer, data []byte) (plumbing.Hash, error) {
	obj := s.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	obj.SetSize(int64(len(data)))
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return plumbing.ZeroHash, err
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}

// blobHash is the hash git gives these bytes as a blob (no storing).
func blobHash(data []byte) plumbing.Hash {
	return plumbing.ComputeHash(plumbing.BlobObject, data)
}

// dirNode is one folder while a tree is rebuilt from a flat file list.
type dirNode struct {
	files map[string]fileEntry
	dirs  map[string]*dirNode
}

func newDirNode() *dirNode {
	return &dirNode{files: map[string]fileEntry{}, dirs: map[string]*dirNode{}}
}

func (n *dirNode) put(path string, e fileEntry) error {
	segs := strings.Split(path, "/")
	cur := n
	for i, seg := range segs {
		if i == len(segs)-1 {
			if _, isDir := cur.dirs[seg]; isDir {
				return fmt.Errorf("%q is a folder in the shared folder, not a file", strings.Join(segs[:i+1], "/"))
			}
			cur.files[seg] = e
			return nil
		}
		if _, isFile := cur.files[seg]; isFile {
			return fmt.Errorf("%q is a file in the shared folder, not a folder", strings.Join(segs[:i+1], "/"))
		}
		next := cur.dirs[seg]
		if next == nil {
			next = newDirNode()
			cur.dirs[seg] = next
		}
		cur = next
	}
	return nil
}

// write stores the folder (and everything below it) as tree objects; empty folders vanish (git has none).
func (n *dirNode) write(s storer.EncodedObjectStorer) (plumbing.Hash, bool, error) {
	var entries []object.TreeEntry
	for name, f := range n.files {
		entries = append(entries, object.TreeEntry{Name: name, Mode: f.mode, Hash: f.hash})
	}
	for name, d := range n.dirs {
		h, nonEmpty, err := d.write(s)
		if err != nil {
			return plumbing.ZeroHash, false, err
		}
		if nonEmpty {
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
		}
	}
	// git's order: by name, a folder compared as if its name ended in "/".
	sort.Slice(entries, func(i, j int) bool { return treeSortKey(entries[i]) < treeSortKey(entries[j]) })
	t := &object.Tree{Entries: entries}
	obj := s.NewEncodedObject()
	if err := t.Encode(obj); err != nil {
		return plumbing.ZeroHash, false, err
	}
	h, err := s.SetEncodedObject(obj)
	return h, len(entries) > 0, err
}

func treeSortKey(e object.TreeEntry) string {
	if e.Mode == filemode.Dir {
		return e.Name + "/"
	}
	return e.Name
}

// Change is one file a commit writes or deletes (slash path inside the shared folder, from CleanPath).
type Change struct {
	Path    string
	Content []byte
	Delete  bool
}

// ErrNoSuchFile: a delete (or edit) of a file the commit's base does not have.
var ErrNoSuchFile = errors.New("no such file in the shared folder")

// buildTree writes the tree of base's files with changes applied and returns its hash.
func buildTree(s storer.EncodedObjectStorer, base map[string]fileEntry, changes []Change) (plumbing.Hash, error) {
	files := make(map[string]fileEntry, len(base)+len(changes))
	for p, e := range base {
		files[p] = e
	}
	for _, c := range changes {
		if c.Delete {
			if _, ok := files[c.Path]; !ok {
				return plumbing.ZeroHash, fmt.Errorf("%w: %s", ErrNoSuchFile, c.Path)
			}
			delete(files, c.Path)
			continue
		}
		h, err := writeBlob(s, c.Content)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		files[c.Path] = fileEntry{mode: filemode.Regular, hash: h}
	}
	root := newDirNode()
	for p, e := range files {
		if err := root.put(p, e); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	h, _, err := root.write(s)
	return h, err
}

// writeCommit stores a commit object.
func writeCommit(s storer.EncodedObjectStorer, c *object.Commit) (plumbing.Hash, error) {
	obj := s.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}

// short is the 7-character abbreviation of a commit.
func short(h plumbing.Hash) string {
	s := h.String()
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
