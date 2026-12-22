package service

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

var (
	lineAnchorRe = regexp.MustCompile(`^(.*?)(?:#L\d+(?:-L?\d+)?|:\d+(?::\d+|-\d+)?)$`)
	winDriveRe   = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	msysDriveRe  = regexp.MustCompile(`^/([A-Za-z])(/.*)?$`)
)

func decodeFileURI(raw string) (string, bool) {
	if !strings.HasPrefix(strings.ToLower(raw), "file://") {
		return "", false
	}
	rest := raw[7:]
	if strings.HasPrefix(strings.ToLower(rest), "localhost/") {
		rest = rest[9:]
	}
	if unescaped, err := url.PathUnescape(rest); err == nil {
		rest = unescaped
	}
	if len(rest) >= 3 && rest[0] == '/' && winDriveRe.MatchString(rest[1:]) {
		rest = rest[1:]
	}
	if rest == "" {
		return "", false
	}
	return rest, true
}

func stripLineSuffixIfNotDrive(p string) string {
	if m := lineAnchorRe.FindStringSubmatch(p); len(m) == 2 && m[1] != "" {
		// Never strip a bare Windows drive prefix like "C:"
		if len(m[1]) == 2 && m[1][1] == ':' {
			return p
		}
		return m[1]
	}
	return p
}

func stripCodexHomeVar(p string) (string, bool) {
	for _, pfx := range []string{"$CODEX_HOME/", "$CODEX_HOME\\", "${CODEX_HOME}/", "${CODEX_HOME}\\"} {
		if len(p) > len(pfx) && strings.EqualFold(p[:len(pfx)], pfx) {
			return p[len(pfx):], true
		}
	}
	return p, false
}

func normalizePosixTempRel(p string) (string, bool) {
	slash := strings.ReplaceAll(p, `\`, "/")
	for _, pfx := range []string{"/private/tmp/", "/var/tmp/", "/tmp/"} {
		if strings.HasPrefix(slash, pfx) {
			rest := strings.TrimLeft(slash[len(pfx):], "/")
			return rest, rest != ""
		}
	}
	return "", false
}

func joinSafeUnderForOS(goos, base, rel string) (string, bool) {
	sep := "/"
	if goos == "windows" || strings.Contains(base, `\`) || winDriveRe.MatchString(base) {
		sep = `\`
	}
	trimmedBase := strings.TrimRight(base, `/\`)
	if trimmedBase == "" {
		return "", false
	}
	parts := strings.FieldsFunc(trimmedBase, func(r rune) bool { return r == '/' || r == '\\' })
	leadingSlash := strings.HasPrefix(trimmedBase, "/") && sep == "/"
	leadingUNC := strings.HasPrefix(trimmedBase, `\\`)
	minLen := 0
	if len(parts) > 0 && len(parts[0]) == 2 && parts[0][1] == ':' {
		minLen = 1
	} else if leadingUNC && len(parts) >= 2 {
		minLen = 2
	}
	for _, piece := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if piece == "." || piece == "" {
			continue
		}
		if piece == ".." {
			if len(parts) <= minLen {
				return "", false
			}
			parts = parts[:len(parts)-1]
			continue
		}
		parts = append(parts, piece)
	}
	if minLen == 1 && len(parts) == 1 {
		return parts[0] + sep, true
	}
	joined := strings.Join(parts, sep)
	if leadingUNC {
		return `\\` + joined, true
	}
	if leadingSlash {
		return "/" + joined, true
	}
	return joined, true
}

func baseLeafOf(dir string) string {
	trimmed := strings.TrimRight(dir, `/\`)
	idx := max(strings.LastIndexByte(trimmed, '/'), strings.LastIndexByte(trimmed, '\\'))
	if idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

// deliverableCandidatesForOS produces the ordered list of candidate absolute paths for `vantaloom_deliver_artifact`,
// matching the workbench's `fileRefCandidates` rules across Windows and POSIX.
func deliverableCandidatesForOS(
	raw string,
	workspaceRoots []string,
	agentDirs []string,
	goos string,
	homeDir string,
	tempDir string,
) ([]string, bool, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return nil, false, errors.New("path is required")
	}
	if fromURI, ok := decodeFileURI(p); ok {
		p = fromURI
	}
	p = stripLineSuffixIfNotDrive(p)
	p, _ = stripCodexHomeVar(p)

	addUnique := func(list []string, candidate string) []string {
		if candidate == "" {
			return list
		}
		if !slices.ContainsFunc(list, func(existing string) bool {
			if goos == "windows" {
				return strings.EqualFold(existing, candidate)
			}
			return existing == candidate
		}) {
			list = append(list, candidate)
		}
		return list
	}

	// 1. Home-relative `~/...`
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if strings.TrimSpace(homeDir) == "" {
			return nil, true, fmt.Errorf("cannot resolve %q: home directory is unknown", raw)
		}
		rel := strings.TrimLeft(p[1:], `/\`)
		if joined, ok := joinSafeUnderForOS(goos, homeDir, rel); ok {
			return []string{joined}, true, nil
		}
		return nil, true, fmt.Errorf("cannot resolve %q", raw)
	}

	// 2. Windows drive or UNC path
	if winDriveRe.MatchString(p) || strings.HasPrefix(p, `\\`) {
		if goos == "windows" {
			return []string{filepath.Clean(strings.ReplaceAll(p, "/", `\`))}, true, nil
		}
		return []string{p}, true, nil
	}

	// 3. Leading `/` path: native POSIX absolute path, or POSIX-style path written on Windows (`/c/...`, `/tmp/...`).
	if strings.HasPrefix(p, "/") {
		if goos != "windows" {
			return []string{path.Clean(p)}, true, nil
		}
		// Windows host: MSYS `/c/Users/...` -> `C:\Users\...`
		if m := msysDriveRe.FindStringSubmatch(p); len(m) == 3 {
			drive := strings.ToUpper(m[1]) + `:\`
			rel := strings.TrimLeft(m[2], "/")
			if joined, ok := joinSafeUnderForOS("windows", drive, rel); ok {
				return []string{joined}, true, nil
			}
		}
		// Windows host: `/tmp/...` -> `%TEMP%\...`, then fallback to conversation scratchpad & agent dirs.
		if tmpRel, ok := normalizePosixTempRel(p); ok {
			var out []string
			if strings.TrimSpace(tempDir) != "" {
				if joined, jOK := joinSafeUnderForOS("windows", tempDir, tmpRel); jOK {
					out = addUnique(out, joined)
				}
			}
			for _, r := range append(slices.Clone(workspaceRoots), agentDirs...) {
				if strings.TrimSpace(r) == "" {
					continue
				}
				if joined, jOK := joinSafeUnderForOS("windows", r, tmpRel); jOK {
					out = addUnique(out, joined)
				}
			}
			return out, true, nil
		}
		return []string{filepath.Clean(p)}, true, nil
	}

	// 4. Relative path: user workspace roots & Vantaloom scratchpad first, then agent native directories.
	var roots []string
	for _, r := range workspaceRoots {
		if t := strings.TrimSpace(r); t != "" {
			roots = addUnique(roots, t)
		}
	}
	var native []string
	for _, d := range agentDirs {
		if t := strings.TrimSpace(d); t != "" {
			native = addUnique(native, t)
		}
	}
	if len(roots) == 0 && len(native) == 0 {
		return nil, false, fmt.Errorf("%q is relative and this conversation has no workspace folder: give an absolute path", raw)
	}

	var out []string
	for _, r := range roots {
		if joined, ok := joinSafeUnderForOS(goos, r, p); ok {
			out = addUnique(out, joined)
		}
	}
	normSlash := strings.ReplaceAll(p, `\`, "/")
	firstSeg, restRel, hasSlash := strings.Cut(normSlash, "/")
	for _, d := range native {
		if joined, ok := joinSafeUnderForOS(goos, d, p); ok {
			out = addUnique(out, joined)
		}
		if hasSlash && restRel != "" && strings.EqualFold(firstSeg, baseLeafOf(d)) {
			if joined, ok := joinSafeUnderForOS(goos, d, restRel); ok {
				out = addUnique(out, joined)
			}
		}
	}
	if len(out) == 0 {
		return nil, false, fmt.Errorf("path %q escapes workspace roots", raw)
	}
	return out, false, nil
}

func resolveDeliverablePath(raw, primaryRoot string, workspaceRoots, readableDirs []string) (string, error) {
	roots := slices.Clone(workspaceRoots)
	if len(roots) == 0 && strings.TrimSpace(primaryRoot) != "" {
		roots = []string{strings.TrimSpace(primaryRoot)}
	}
	home, _ := os.UserHomeDir()
	candidates, _, err := deliverableCandidatesForOS(raw, roots, readableDirs, runtime.GOOS, home, os.TempDir())
	if err != nil {
		return "", err
	}
	for _, c := range candidates {
		if _, stErr := os.Stat(c); stErr == nil {
			return filepath.Clean(c), nil
		}
	}
	return filepath.Clean(candidates[0]), nil
}
