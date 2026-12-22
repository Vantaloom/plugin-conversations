package service

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Unpacking a downloaded agent package into a staging folder (zip / tar.gz / a raw executable), refusing entries
// and links that would escape it.

func detectArchiveFormat(filename string) string {
	lower := strings.ToLower(strings.TrimSpace(filename))
	if q := strings.IndexAny(lower, "?#"); q >= 0 {
		lower = lower[:q]
	}
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(lower, ".zip"):
		return "zip"
	default:
		return "raw"
	}
}

// InstallDownloadedRuntime unpacks a file downloaded by `builtin.downloads` into a sibling staging directory first,

func unpackRuntimeArtifact(srcFile, destDir, archiveFmt, canonicalBin string) (string, error) {
	return unpackRuntimeArtifactForOS(runtime.GOOS, srcFile, destDir, archiveFmt, canonicalBin)
}

func isPathWithinDir(rootDir, targetPath string) bool {
	cleanRoot := filepath.Clean(rootDir)
	cleanTarget := filepath.Clean(targetPath)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

type deferredArchiveLink struct {
	entryName  string
	outPath    string
	linkTarget string
	isHardLink bool
}

var nonExecutableSidecarExts = map[string]bool{
	".sig": true, ".asc": true, ".sha256": true, ".sha512": true, ".md5": true,
	".txt": true, ".md": true, ".json": true, ".toml": true, ".yaml": true, ".yml": true,
	".1": true, ".man": true, ".pdb": true, ".map": true, ".plist": true, ".xml": true,
}

func isSidecarNonExecutable(baseLower string) bool {
	ext := strings.ToLower(filepath.Ext(baseLower))
	return nonExecutableSidecarExts[ext]
}

func materializeDeferredLinks(goos, cleanDest string, links []deferredArchiveLink) ([]string, error) {
	var created []string
	for _, lnk := range links {
		targetRaw := strings.TrimSpace(lnk.linkTarget)
		if targetRaw == "" {
			return nil, fmt.Errorf("archive link %q has empty target", lnk.entryName)
		}
		var resolvedTarget string
		if lnk.isHardLink {
			if strings.HasPrefix(targetRaw, "/") || filepath.IsAbs(targetRaw) {
				return nil, fmt.Errorf("archive contains unsafe absolute hardlink %q -> %q", lnk.entryName, targetRaw)
			}
			resolvedTarget = filepath.Join(cleanDest, filepath.Clean(filepath.FromSlash(targetRaw)))
		} else {
			if strings.HasPrefix(targetRaw, "/") || filepath.IsAbs(targetRaw) {
				return nil, fmt.Errorf("archive contains unsafe absolute symlink %q -> %q", lnk.entryName, targetRaw)
			}
			resolvedTarget = filepath.Join(filepath.Dir(lnk.outPath), filepath.FromSlash(targetRaw))
		}
		if !isPathWithinDir(cleanDest, resolvedTarget) {
			kind := "symlink"
			if lnk.isHardLink {
				kind = "hardlink"
			}
			return nil, fmt.Errorf("archive contains escaping %s %q -> %q", kind, lnk.entryName, targetRaw)
		}
		if err := os.MkdirAll(filepath.Dir(lnk.outPath), 0o755); err != nil {
			return nil, err
		}
		_ = os.Remove(lnk.outPath)
		if lnk.isHardLink {
			if err := os.Link(resolvedTarget, lnk.outPath); err != nil {
				raw, rErr := os.ReadFile(resolvedTarget)
				if rErr != nil {
					return nil, err
				}
				if wErr := os.WriteFile(lnk.outPath, raw, 0o755); wErr != nil {
					return nil, wErr
				}
			}
			created = append(created, lnk.outPath)
			continue
		}
		if err := os.Symlink(filepath.FromSlash(targetRaw), lnk.outPath); err != nil {
			if goos == "windows" {
				// Phase-2 fallback: all regular files are already extracted on disk regardless of tar/zip entry ordering!
				raw, rErr := os.ReadFile(resolvedTarget)
				if rErr != nil {
					return nil, fmt.Errorf("windows symlink fallback for %q -> %q: %w", lnk.entryName, targetRaw, rErr)
				}
				if wErr := os.WriteFile(lnk.outPath, raw, 0o755); wErr != nil {
					return nil, wErr
				}
				_ = os.Chmod(lnk.outPath, 0o755)
			} else {
				return nil, err
			}
		}
		created = append(created, lnk.outPath)
	}
	return created, nil
}

func unpackRuntimeArtifactForOS(goos, srcFile, destDir, archiveFmt, canonicalBin string) (string, error) {
	var extractedFiles []string
	var deferredLinks []deferredArchiveLink
	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return "", err
	}

	switch archiveFmt {
	case "zip":
		zr, err := zip.OpenReader(srcFile)
		if err != nil {
			return "", err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if strings.TrimSpace(f.Name) == "" || strings.HasPrefix(f.Name, "/") || filepath.IsAbs(f.Name) {
				continue
			}
			rel := filepath.Clean(filepath.FromSlash(f.Name))
			outPath := filepath.Join(cleanDest, rel)
			if !isPathWithinDir(cleanDest, outPath) {
				continue
			}
			if f.FileInfo().IsDir() {
				_ = os.MkdirAll(outPath, 0o755)
				continue
			}
			if f.Mode()&os.ModeSymlink != 0 {
				rc, err := f.Open()
				if err != nil {
					return "", err
				}
				linkBytes, rErr := io.ReadAll(io.LimitReader(rc, 4096))
				_ = rc.Close()
				if rErr != nil {
					return "", rErr
				}
				deferredLinks = append(deferredLinks, deferredArchiveLink{
					entryName:  f.Name,
					outPath:    outPath,
					linkTarget: strings.TrimSpace(string(linkBytes)),
				})
				continue
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return "", err
			}
			rc, err := f.Open()
			if err != nil {
				return "", err
			}
			outF, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				_ = rc.Close()
				return "", err
			}
			_, copyErr := io.Copy(outF, io.LimitReader(rc, 512<<20))
			_ = outF.Close()
			_ = rc.Close()
			if copyErr != nil {
				return "", copyErr
			}
			_ = os.Chmod(outPath, 0o755)
			extractedFiles = append(extractedFiles, outPath)
		}

	case "tar.gz":
		inF, err := os.Open(srcFile)
		if err != nil {
			return "", err
		}
		defer inF.Close()
		gz, err := gzip.NewReader(inF)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(hdr.Name) == "" || strings.HasPrefix(hdr.Name, "/") || filepath.IsAbs(hdr.Name) {
				continue
			}
			rel := filepath.Clean(filepath.FromSlash(hdr.Name))
			outPath := filepath.Join(cleanDest, rel)
			if !isPathWithinDir(cleanDest, outPath) {
				continue
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				_ = os.MkdirAll(outPath, 0o755)
			case tar.TypeReg, tar.TypeRegA:
				if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
					return "", err
				}
				mode := os.FileMode(hdr.Mode & 0o777)
				if mode == 0 || (hdr.Mode&0o111) != 0 {
					mode = 0o755
				}
				outF, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
				if err != nil {
					return "", err
				}
				_, copyErr := io.Copy(outF, io.LimitReader(tr, 512<<20))
				_ = outF.Close()
				if copyErr != nil {
					return "", copyErr
				}
				_ = os.Chmod(outPath, mode)
				extractedFiles = append(extractedFiles, outPath)
			case tar.TypeSymlink:
				deferredLinks = append(deferredLinks, deferredArchiveLink{
					entryName:  hdr.Name,
					outPath:    outPath,
					linkTarget: hdr.Linkname,
				})
			case tar.TypeLink:
				deferredLinks = append(deferredLinks, deferredArchiveLink{
					entryName:  hdr.Name,
					outPath:    outPath,
					linkTarget: hdr.Linkname,
					isHardLink: true,
				})
			}
		}

	default:
		outPath := filepath.Join(cleanDest, filepath.Base(canonicalBin))
		inF, err := os.Open(srcFile)
		if err != nil {
			return "", err
		}
		defer inF.Close()
		outF, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(outF, io.LimitReader(inF, 512<<20))
		_ = outF.Close()
		if copyErr != nil {
			return "", copyErr
		}
		_ = os.Chmod(outPath, 0o755)
		return outPath, nil
	}

	if len(deferredLinks) > 0 {
		linkedFiles, err := materializeDeferredLinks(goos, cleanDest, deferredLinks)
		if err != nil {
			return "", err
		}
		extractedFiles = append(extractedFiles, linkedFiles...)
	}

	wantSubpath := filepath.Clean(filepath.FromSlash(canonicalBin))
	wantBase := strings.ToLower(filepath.Base(wantSubpath))
	wantStem := strings.TrimSuffix(wantBase, ".exe")

	var exactSubpathMatch, exactBaseMatch, stemMatch string
	for _, p := range extractedFiles {
		rel, rErr := filepath.Rel(cleanDest, p)
		if rErr == nil {
			if goos == "windows" && strings.EqualFold(rel, wantSubpath) || (goos != "windows" && rel == wantSubpath) {
				exactSubpathMatch = p
				break
			}
		}
		base := strings.ToLower(filepath.Base(p))
		if base == wantBase && exactBaseMatch == "" {
			exactBaseMatch = p
		} else if stemMatch == "" && strings.HasPrefix(base, wantStem) && !isSidecarNonExecutable(base) && (goos != "windows" || strings.HasSuffix(base, ".exe")) {
			stemMatch = p
		}
	}

	bestMatch := exactSubpathMatch
	if bestMatch == "" {
		bestMatch = exactBaseMatch
	}
	if bestMatch == "" {
		bestMatch = stemMatch
	}
	if bestMatch == "" && len(extractedFiles) == 1 {
		if !isSidecarNonExecutable(strings.ToLower(filepath.Base(extractedFiles[0]))) {
			bestMatch = extractedFiles[0]
		}
	}
	if bestMatch == "" {
		return "", fmt.Errorf("archive unpacked into %s, but executable %q was not found", cleanDest, canonicalBin)
	}

	// Keep multi-file bundle layouts (`bin/<exe>` + `lib/...`) in-place so `$ORIGIN/../lib`, `@executable_path/../lib`,
	// and Node wrapper relative paths remain intact! Only normalize the filename in-place inside its own directory
	// when a target-triple binary name (e.g. `codex-aarch64-apple-darwin`) needs to be renamed to `codex`.
	targetInSameDir := filepath.Join(filepath.Dir(bestMatch), filepath.Base(wantSubpath))
	sameLeaf := filepath.Clean(bestMatch) == filepath.Clean(targetInSameDir)
	if goos == "windows" {
		sameLeaf = strings.EqualFold(filepath.Clean(bestMatch), filepath.Clean(targetInSameDir))
	}
	if !sameLeaf {
		if err := os.Rename(bestMatch, targetInSameDir); err == nil {
			_ = os.Chmod(targetInSameDir, 0o755)
			return targetInSameDir, nil
		}
	}
	_ = os.Chmod(bestMatch, 0o755)
	return bestMatch, nil
}
