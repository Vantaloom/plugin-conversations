package service

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// fileClass is what a delivered file is, decided from its extension (and, for text kinds, from its bytes): the
// ledger's kind and mime type, and the type word of the marker the agent writes ([[artifact:<type> …]]: image / video /
// file — the three the workbench's inline parser knows for a snapshot).
type fileClass struct {
	kind   string
	mime   string
	marker string
}

var classByExt = map[string]fileClass{}

func register(kind, marker string, mimes map[string]string) {
	for ext, mime := range mimes {
		classByExt[ext] = fileClass{kind: kind, mime: mime, marker: marker}
	}
}

func init() {
	register("image", "image", map[string]string{
		"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp",
		"bmp": "image/bmp", "avif": "image/avif", "ico": "image/x-icon", "svg": "image/svg+xml",
	})
	register("video", "video", map[string]string{
		"mp4": "video/mp4", "webm": "video/webm", "mov": "video/quicktime", "m4v": "video/x-m4v", "mkv": "video/x-matroska",
		// Formats a browser often cannot play are still video: the player says why it cannot and offers the system
		// player, instead of a plain file card (L70). Not "ts" — that is TypeScript.
		"avi": "video/x-msvideo", "wmv": "video/x-ms-wmv", "flv": "video/x-flv", "ogv": "video/ogg", "3gp": "video/3gpp",
		"mpg": "video/mpeg", "mpeg": "video/mpeg",
	})
	register("html", "file", map[string]string{"html": "text/html", "htm": "text/html"})
	register("report", "file", map[string]string{"md": "text/markdown", "markdown": "text/markdown"})
	register("table", "file", map[string]string{"csv": "text/csv", "tsv": "text/tab-separated-values"})
	register("text", "file", map[string]string{"txt": "text/plain", "log": "text/plain"})
	register("code", "file", map[string]string{
		"json": "application/json", "jsonl": "application/json", "yaml": "application/yaml", "yml": "application/yaml",
		"toml": "application/toml", "xml": "application/xml", "js": "text/javascript", "mjs": "text/javascript",
		"cjs": "text/javascript", "jsx": "text/javascript", "ts": "text/plain", "tsx": "text/plain", "css": "text/css",
		"scss": "text/plain", "less": "text/plain", "go": "text/plain", "py": "text/plain", "rs": "text/plain",
		"java": "text/plain", "kt": "text/plain", "c": "text/plain", "h": "text/plain", "cc": "text/plain",
		"cpp": "text/plain", "hpp": "text/plain", "cs": "text/plain", "swift": "text/plain", "rb": "text/plain",
		"php": "text/plain", "lua": "text/plain", "sh": "text/plain", "bash": "text/plain", "ps1": "text/plain",
		"bat": "text/plain", "sql": "text/plain", "vue": "text/plain", "svelte": "text/plain", "proto": "text/plain",
		"ini": "text/plain", "env": "text/plain", "diff": "text/plain", "patch": "text/plain",
	})
	register("file", "file", map[string]string{
		"pdf": "application/pdf", "zip": "application/zip", "gz": "application/gzip", "tar": "application/x-tar",
		"7z": "application/x-7z-compressed", "mp3": "audio/mpeg", "wav": "audio/wav", "ogg": "audio/ogg",
		"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	})
}

// textKinds are kinds whose bytes must be text: a file named .md that is not UTF-8 is delivered as a plain file.
var textKinds = map[string]bool{"html": true, "report": true, "table": true, "text": true, "code": true}

func hasKnownArtifactExt(name string) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	if ext == "" {
		return false
	}
	_, ok := classByExt[ext]
	return ok
}

// classify names a delivered file's kind, mime type and marker type.
func classify(name string, data []byte) fileClass {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	c, ok := classByExt[ext]
	if !ok {
		if utf8.Valid(data) && !containsNUL(data) {
			return fileClass{kind: "text", mime: "text/plain", marker: "file"}
		}
		return fileClass{kind: "file", mime: "application/octet-stream", marker: "file"}
	}
	if textKinds[c.kind] && !utf8.Valid(data) {
		return fileClass{kind: "file", mime: "application/octet-stream", marker: "file"}
	}
	return c
}

func containsNUL(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}
