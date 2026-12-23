// Package workfolder resolves the folders a conversation may use. The agent host, the tool bus and the orchestration
// tools all have to agree on when two paths are the same folder; it belongs to none of them.
package workfolder

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"vantaloom.dev/sdk/go/harness"
)

// Resolve is the folder a path on this machine names: absolute, without `..`, links followed, spelled the way the disk
// spells it. A path that is not an existing folder is an error.
func Resolve(path string) (string, error) {
	p := harness.SanitizeIncomingAgentPath(path, "", nil)
	if p == "" {
		return "", errors.New("the path is empty")
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("folder %q is not an absolute path", path)
	}
	dir, err := followLinks(filepath.Clean(p))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("folder %q does not exist", path)
	}
	if err != nil {
		return "", fmt.Errorf("folder %q: %w", path, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("folder %q: %w", path, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is a file, not a folder", path)
	}
	return dir, nil
}

// maxJunctions is how many junctions one path may lead through (they can point at each other).
const maxJunctions = 40

// followLinks is EvalSymlinks for paths that also lead through Windows directory junctions, which Go does not follow.
func followLinks(path string) (string, error) {
	for range maxJunctions {
		if target, found := throughJunction(path); found {
			path = target
			continue
		}
		dir, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
		if _, found := throughJunction(dir); !found {
			return dir, nil
		}
		path = dir
	}
	return "", errors.New("too many links")
}

// throughJunction replaces the first junction on the path by where it leads. A mounted volume has no path of its own and
// stays.
func throughJunction(dir string) (string, bool) {
	at := filepath.VolumeName(dir) + string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(dir, at), string(filepath.Separator))
	for i, part := range parts {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if err != nil || info.Mode()&fs.ModeIrregular == 0 {
			continue
		}
		if target, err := os.Readlink(at); err == nil && filepath.IsAbs(target) && !strings.HasPrefix(target, `\\?\`) {
			return filepath.Join(append([]string{target}, parts[i+1:]...)...), true
		}
	}
	return "", false
}

// Same reports whether two paths on this machine are spelled alike as far as its file system cares.
func Same(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Contains: dir is one of the folders.
func Contains(folders []string, dir string) bool {
	return slices.ContainsFunc(folders, func(f string) bool { return Same(f, dir) })
}

// Within: the resolved folder dir is one of the folders or lies in one. A folder that is gone holds nothing.
func Within(folders []string, dir string) bool {
	return slices.ContainsFunc(folders, func(f string) bool {
		root, err := Resolve(f)
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(root, dir)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
}
