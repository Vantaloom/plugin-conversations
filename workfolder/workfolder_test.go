package workfolder

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// linkTo makes link lead to dir: a symlink, or on Windows, where those need a privilege, a junction.
func linkTo(t *testing.T, dir, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, dir).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v: %s", err, out)
		}
		return
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
}

func TestResolveNamesOneFolderOneWay(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := mkdir(t, base, "Project")
	mkdir(t, base, "other")
	spellings := []string{
		want,
		want + string(filepath.Separator),
		filepath.Join(base, "other") + string(filepath.Separator) + ".." + string(filepath.Separator) + "Project",
	}
	if runtime.GOOS == "windows" {
		spellings = append(spellings, strings.ToUpper(want), strings.ToLower(want), filepath.ToSlash(want), "/"+filepath.ToSlash(want))
	}
	for _, s := range spellings {
		if got, err := Resolve(s); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", s, got, err, want)
		}
	}
	sub := mkdir(t, want, "sub")
	link, again := filepath.Join(base, "link"), filepath.Join(base, "again")
	linkTo(t, want, link)
	linkTo(t, link, again)
	for path, want := range map[string]string{link: want, again: want, filepath.Join(again, "sub"): sub} {
		if got, err := Resolve(path); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestResolveRefusesWhatIsNoFolder(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "a.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"":                             "empty",
		"some/where":                   "not an absolute path",
		filepath.Join(base, "missing"): "does not exist",
		file:                           "a file, not a folder",
	} {
		if _, err := Resolve(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Resolve(%q): %v, want %q", path, err, want)
		}
	}
}

func TestWithinFollowsLinksAndNames(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := mkdir(t, base, "root")
	inside := mkdir(t, root, "a", "..b")
	outside := mkdir(t, base, "root-2")
	if !Within([]string{root}, root) || !Within([]string{root}, inside) {
		t.Error("the folder itself and what lies in it are within")
	}
	if Within([]string{root}, outside) || Within([]string{root}, base) || Within([]string{filepath.Join(base, "gone")}, outside) {
		t.Error("a sibling with the same prefix, the parent, and a folder that is gone are not")
	}
	link := filepath.Join(root, "link")
	linkTo(t, outside, link)
	if dir, err := Resolve(link); err != nil || Within([]string{root}, dir) {
		t.Errorf("a link out of the folder leads outside: %q, %v", dir, err)
	}
}
