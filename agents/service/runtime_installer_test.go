package service

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testTarEntry struct {
	name     string
	typeflag byte
	body     string
	linkname string
	mode     int64
}

func writeTestTarGz(t *testing.T, entries []testTarEntry) string {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o755
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     mode,
			Size:     int64(len(e.body)),
			Linkname: e.linkname,
		}
		if e.typeflag == tar.TypeSymlink || e.typeflag == tar.TypeLink || e.typeflag == tar.TypeDir {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return archivePath
}

func TestUnpackRuntimeArtifactTarGzDarwinCodexAndAntigravity(t *testing.T) {
	// 1. OpenAI Codex single-file macOS/Linux tarball packs `codex-aarch64-apple-darwin` -> normalized in place to `codex`
	codexTar := writeTestTarGz(t, []testTarEntry{
		{name: "codex-aarch64-apple-darwin", typeflag: tar.TypeReg, body: "#!/bin/sh\necho codex-cli\n", mode: 0o755},
	})
	destCodex := filepath.Join(t.TempDir(), "codex-bin")
	if err := os.MkdirAll(destCodex, 0o755); err != nil {
		t.Fatal(err)
	}
	gotCodex, err := unpackRuntimeArtifactForOS("darwin", codexTar, destCodex, "tar.gz", "codex")
	if err != nil {
		t.Fatalf("unpack codex darwin tar.gz: %v", err)
	}
	if filepath.Base(gotCodex) != "codex" {
		t.Fatalf("expected normalized binary name 'codex', got %q", gotCodex)
	}
	if _, dupErr := os.Stat(filepath.Join(destCodex, "codex-aarch64-apple-darwin")); !os.IsNotExist(dupErr) {
		t.Fatalf("expected triple-suffixed file to be renamed in-place, not duplicated")
	}

	// 2. Google Antigravity macOS/Linux tarball packs `antigravity`
	agyTar := writeTestTarGz(t, []testTarEntry{
		{name: "antigravity", typeflag: tar.TypeReg, body: "#!/bin/sh\necho agy 1.5.29\n", mode: 0o755},
	})
	destAgy := filepath.Join(t.TempDir(), "agy-bin")
	if err := os.MkdirAll(destAgy, 0o755); err != nil {
		t.Fatal(err)
	}
	gotAgy, err := unpackRuntimeArtifactForOS("linux", agyTar, destAgy, "tar.gz", "antigravity")
	if err != nil {
		t.Fatalf("unpack antigravity linux tar.gz: %v", err)
	}
	rawAgy, err := os.ReadFile(gotAgy)
	if err != nil || !strings.Contains(string(rawAgy), "agy 1.5.29") {
		t.Fatalf("unexpected unpacked antigravity content: %q (%v)", string(rawAgy), err)
	}
}

func TestUnpackRuntimeArtifactTarGzSafeAndEscapingSymlinks(t *testing.T) {
	// P0-08.1: Forward relative symlink where `bin/cli` appears BEFORE `lib/runtime-bin` in the tar stream!
	forwardTar := writeTestTarGz(t, []testTarEntry{
		{name: "bin/cli", typeflag: tar.TypeSymlink, linkname: "../lib/runtime-bin"},
		{name: "lib/runtime-bin", typeflag: tar.TypeReg, body: "ELF-BIN-FORWARD", mode: 0o755},
	})
	destSafe := filepath.Join(t.TempDir(), "safe")
	gotSafe, err := unpackRuntimeArtifactForOS("windows", forwardTar, destSafe, "tar.gz", "cli")
	if err != nil {
		t.Fatalf("expected forward internal relative symlink to unpack cleanly, got %v", err)
	}
	if raw, err := os.ReadFile(gotSafe); err != nil || string(raw) != "ELF-BIN-FORWARD" {
		t.Fatalf("expected symlinked/copied cli content 'ELF-BIN-FORWARD', got %q (%v)", string(raw), err)
	}

	// Escaping relative symlink (`../../outside-secret`) MUST be rejected!
	escapeTar := writeTestTarGz(t, []testTarEntry{
		{name: "bin/cli", typeflag: tar.TypeSymlink, linkname: "../../outside-secret"},
	})
	destEscape := filepath.Join(t.TempDir(), "escape")
	if _, err := unpackRuntimeArtifactForOS("linux", escapeTar, destEscape, "tar.gz", "cli"); err == nil || !strings.Contains(err.Error(), "escaping symlink") {
		t.Fatalf("expected escaping symlink to be rejected, got err=%v", err)
	}

	// Absolute symlink (`/etc/passwd`) MUST be rejected!
	absTar := writeTestTarGz(t, []testTarEntry{
		{name: "bin/cli", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
	})
	destAbs := filepath.Join(t.TempDir(), "abs")
	if _, err := unpackRuntimeArtifactForOS("darwin", absTar, destAbs, "tar.gz", "cli"); err == nil || !strings.Contains(err.Error(), "unsafe absolute symlink") {
		t.Fatalf("expected absolute symlink to be rejected, got err=%v", err)
	}
}

func TestUnpackRuntimeArtifactPreservesSubdirLayoutAndIgnoresSidecars(t *testing.T) {
	// P0-08.3: Multi-file bundle with `bin/codex-aarch64-apple-darwin.sig` sidecar BEFORE binary and `lib/libhelper.dylib`.
	// Must ignore `.sig` sidecar and keep binary inside `bin/codex` (not hoisted to destDir root where `../lib` breaks).
	bundleTar := writeTestTarGz(t, []testTarEntry{
		{name: "bin/codex-aarch64-apple-darwin.sig", typeflag: tar.TypeReg, body: "SIGNATURE-BYTES", mode: 0o644},
		{name: "bin/codex-aarch64-apple-darwin.sha256", typeflag: tar.TypeReg, body: "deadbeef", mode: 0o644},
		{name: "lib/libhelper.dylib", typeflag: tar.TypeReg, body: "DYLIB", mode: 0o644},
		{name: "bin/codex-aarch64-apple-darwin", typeflag: tar.TypeReg, body: "#!/bin/sh\necho real-codex\n", mode: 0o755},
	})
	destDir := filepath.Join(t.TempDir(), "bundle")
	gotBin, err := unpackRuntimeArtifactForOS("darwin", bundleTar, destDir, "tar.gz", "codex")
	if err != nil {
		t.Fatalf("unpack bundle: %v", err)
	}
	wantBin := filepath.Join(destDir, "bin", "codex")
	if gotBin != wantBin {
		t.Fatalf("expected binary preserved in bin/ subdir (%q), got %q", wantBin, gotBin)
	}
	raw, err := os.ReadFile(gotBin)
	if err != nil || !strings.Contains(string(raw), "real-codex") {
		t.Fatalf("expected real-codex binary content, got %q (%v)", string(raw), err)
	}
}

func TestUnpackRuntimeArtifactZipSymlinkAndEscapingReject(t *testing.T) {
	writeZip := func(linkTarget string) string {
		zipPath := filepath.Join(t.TempDir(), "bundle.zip")
		zf, err := os.Create(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(zf)

		// Symlink entry FIRST (forward link)
		symHdr := &zip.FileHeader{Name: "bin/agy"}
		symHdr.SetMode(os.ModeSymlink | 0o777)
		sw, err := zw.CreateHeader(symHdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sw.Write([]byte(linkTarget)); err != nil {
			t.Fatal(err)
		}

		// Target regular file SECOND
		regHdr := &zip.FileHeader{Name: "resources/agy-bin"}
		regHdr.SetMode(0o755)
		rw, err := zw.CreateHeader(regHdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rw.Write([]byte("AGY-ZIP-BINARY")); err != nil {
			t.Fatal(err)
		}

		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := zf.Close(); err != nil {
			t.Fatal(err)
		}
		return zipPath
	}

	safeZip := writeZip("../resources/agy-bin")
	gotSafe, err := unpackRuntimeArtifactForOS("windows", safeZip, filepath.Join(t.TempDir(), "zipsafe"), "zip", "agy")
	if err != nil {
		t.Fatalf("unpack safe zip symlink: %v", err)
	}
	if raw, err := os.ReadFile(gotSafe); err != nil || string(raw) != "AGY-ZIP-BINARY" {
		t.Fatalf("expected AGY-ZIP-BINARY from zip symlink, got %q (%v)", string(raw), err)
	}

	escapeZip := writeZip("../../../etc/shadow")
	if _, err := unpackRuntimeArtifactForOS("darwin", escapeZip, filepath.Join(t.TempDir(), "zipescape"), "zip", "agy"); err == nil || !strings.Contains(err.Error(), "escaping symlink") {
		t.Fatalf("expected escaping zip symlink to fail closed, got %v", err)
	}
}

// L40: pi's release tarballs hold a `pi/` folder — the executable `pi/pi` next to its assets (themes, the image
// wasm, package.json). The adapter names `pi/pi`; the assets stay beside it and no `pi…`-named asset is taken for it.
func TestUnpackRuntimeArtifactPiReleaseLayout(t *testing.T) {
	archive := writeTestTarGz(t, []testTarEntry{
		{name: "pi/", typeflag: tar.TypeDir},
		{name: "pi/package.json", typeflag: tar.TypeReg, body: `{"name":"pi"}`, mode: 0o644},
		{name: "pi/photon_rs_bg.wasm", typeflag: tar.TypeReg, body: "WASM", mode: 0o644},
		{name: "pi/theme/dark.json", typeflag: tar.TypeReg, body: "{}", mode: 0o644},
		{name: "pi/pi-helper.txt", typeflag: tar.TypeReg, body: "not the binary", mode: 0o644},
		{name: "pi/pi", typeflag: tar.TypeReg, body: "#!/bin/sh\necho real-pi\n", mode: 0o755},
	})
	dest := filepath.Join(t.TempDir(), "pi-bins")
	got, err := unpackRuntimeArtifactForOS("linux", archive, dest, "tar.gz", "pi/pi")
	if err != nil {
		t.Fatalf("unpack: %v", err)
	}
	if want := filepath.Join(dest, "pi", "pi"); got != want {
		t.Fatalf("binary %q, want %q", got, want)
	}
	for _, asset := range []string{"package.json", "photon_rs_bg.wasm", filepath.Join("theme", "dark.json")} {
		if _, err := os.Stat(filepath.Join(dest, "pi", asset)); err != nil {
			t.Fatalf("asset %s not kept beside the binary: %v", asset, err)
		}
	}
}
