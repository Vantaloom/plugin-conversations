//go:build linux || darwin

package service

import (
	"archive/tar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestUnpackRuntimeArtifactPOSIXUmask0077ForwardSymlinkExec(t *testing.T) {
	// Enforce restrictive umask 0077 to verify chmod 0o755 guarantees executable bits on real POSIX filesystems.
	oldMask := syscall.Umask(0o077)
	defer syscall.Umask(oldMask)

	// Place `bin/agy` symlink BEFORE `lib/agy-bin` in the tar stream, with non-executable 0o600 mode on `lib/agy-bin`
	// to prove unpackRuntimeArtifactForOS restores executable bits and creates a real POSIX symlink.
	forwardTar := writeTestTarGz(t, []testTarEntry{
		{name: "bin/agy", typeflag: tar.TypeSymlink, linkname: "../lib/agy-bin"},
		{name: "lib/agy-bin", typeflag: tar.TypeReg, body: "#!/bin/sh\necho agy-posix-1.5.29\n", mode: 0o600},
	})

	destDir := filepath.Join(t.TempDir(), "agy-umask0077")
	gotBin, err := unpackRuntimeArtifactForOS(runtime.GOOS, forwardTar, destDir, "tar.gz", "agy")
	if err != nil {
		t.Fatalf("unpackRuntimeArtifactForOS under umask 0077: %v", err)
	}

	lfi, err := os.Lstat(gotBin)
	if err != nil {
		t.Fatalf("Lstat(%q): %v", gotBin, err)
	}
	if lfi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %q to be a real POSIX symlink, got mode %v", gotBin, lfi.Mode())
	}

	targetPath := filepath.Join(destDir, "lib", "agy-bin")
	tfi, err := os.Stat(targetPath)
	if err != nil {
		t.Fatalf("Stat(%q): %v", targetPath, err)
	}
	if tfi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected target binary %q to have executable bits despite umask 0077 and 0600 tar header, got %o", targetPath, tfi.Mode().Perm())
	}

	out, err := exec.Command(gotBin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("exec unpacked symlinked binary %q failed: %v (output=%q)", gotBin, err, string(out))
	}
	if !strings.Contains(string(out), "agy-posix-1.5.29") {
		t.Fatalf("unexpected binary stdout: %q", string(out))
	}
}
