// Package sharedrepo is a project's shared folder as git, entirely in-process (go-git; no git binary, no subprocess,
// no transport): the central repository is a bare repository in the project's directory; every session has a working
// copy (a normal repository) in its scratchpad. Objects move between the two by copying them storer to storer;
// commits are made against the central repository and land with one compare-and-swap of its branch, so a commit is
// atomic and a copy that is not on the latest commit cannot overwrite anyone (L58).
package sharedrepo

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"vantaloom.dev/sdk/go/fsutil"
)

// RosterFile is the session roster Vantaloom writes into every copy (git-ignored, read-only; never committed).
const RosterFile = "SESSIONS.md"

var (
	// ErrInvalidPath: a path that is not a plain relative path inside the shared folder.
	ErrInvalidPath = errors.New("not a path inside the shared folder")
	// ErrRosterReadOnly: the roster is written by Vantaloom only.
	ErrRosterReadOnly = errors.New(RosterFile + " is kept by Vantaloom and is read-only")
)

// CleanPath turns what an agent wrote (relative, either slash; or absolute inside root) into the slash path inside
// the shared folder. Each segment must be a name every OS can hold; .git and the roster are refused.
func CleanPath(root, raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("%w: empty path", ErrInvalidPath)
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		if root == "" {
			return "", fmt.Errorf("%w: %q is absolute", ErrInvalidPath, raw)
		}
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: %q is outside the shared folder %s", ErrInvalidPath, raw, root)
		}
		p = rel
	}
	p = strings.ReplaceAll(p, `\`, "/")
	p = strings.TrimPrefix(p, "./")
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", fmt.Errorf("%w: %q", ErrInvalidPath, raw)
		}
		if err := fsutil.ValidateLeafName(s); err != nil {
			return "", fmt.Errorf("%w: %q has a name that cannot be a file name (%q)", ErrInvalidPath, raw, s)
		}
	}
	if strings.EqualFold(segs[0], ".git") {
		return "", fmt.Errorf("%w: %q is inside .git", ErrInvalidPath, raw)
	}
	if len(segs) == 1 && strings.EqualFold(segs[0], RosterFile) {
		return "", ErrRosterReadOnly
	}
	return strings.Join(segs, "/"), nil
}

// isRoster: the roster at the top of the shared folder (case-insensitive, Windows / macOS).
func isRoster(rel string) bool { return strings.EqualFold(rel, RosterFile) }
