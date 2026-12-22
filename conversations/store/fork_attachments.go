package store

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// A fork gets its own copy of the source's session folder (downloads are hard-linked), but the copied history still
// names the source's files: an attachment's localPath is absolute. Left alone, the fork's attachments (previews, the
// paths a rebuilt context gives the agent) break as soon as the source conversation is deleted. So after the folder is
// forked, every attachment path under the source's downloads folder is re-pointed to the fork's.

// ForkedDownloads names the downloads folders of a forked conversation: the source's and the fork's own.
type ForkedDownloads struct {
	Source string
	Target string
}

// repointForkAttachments rewrites, in the fork's event segments, attachment paths under dl.Source to dl.Target.
// Lines without such a path are kept byte for byte.
func repointForkAttachments(dstDir string, dl ForkedDownloads) error {
	if strings.TrimSpace(dl.Source) == "" || strings.TrimSpace(dl.Target) == "" {
		return nil
	}
	segs, err := filepath.Glob(filepath.Join(dstDir, "events-*.jsonl"))
	if err != nil {
		return err
	}
	for _, seg := range segs {
		raw, err := os.ReadFile(seg)
		if err != nil {
			return err
		}
		out, changed, err := repointLines(raw, dl)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		tmp := seg + ".repoint"
		if err := os.WriteFile(tmp, out, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, seg); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

func repointLines(raw []byte, dl ForkedDownloads) ([]byte, bool, error) {
	var out bytes.Buffer
	changed := false
	for len(raw) > 0 {
		line := raw
		rest := []byte(nil)
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line, rest = raw[:i+1], raw[i+1:]
		}
		raw = rest
		body := bytes.TrimRight(line, "\r\n")
		if !bytes.Contains(body, []byte(`"localPath"`)) {
			out.Write(line)
			continue
		}
		fixed, ok, err := repointRecord(body, dl)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			out.Write(line)
			continue
		}
		changed = true
		out.Write(fixed)
		out.WriteByte('\n')
	}
	return out.Bytes(), changed, nil
}

// repointRecord rewrites one event record's attachments, leaving every other field as it was.
func repointRecord(body []byte, dl ForkedDownloads) ([]byte, bool, error) {
	var rec map[string]json.RawMessage
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, false, err
	}
	rawAtts, ok := rec["attachments"]
	if !ok {
		return nil, false, nil
	}
	var atts []map[string]json.RawMessage
	if err := json.Unmarshal(rawAtts, &atts); err != nil {
		return nil, false, err
	}
	changed := false
	for _, a := range atts {
		var p string
		if json.Unmarshal(a["localPath"], &p) != nil || p == "" {
			continue
		}
		if moved, ok := underFolder(p, dl.Source, dl.Target); ok {
			enc, _ := json.Marshal(moved)
			a["localPath"] = enc
			changed = true
		}
	}
	if !changed {
		return nil, false, nil
	}
	enc, err := json.Marshal(atts)
	if err != nil {
		return nil, false, err
	}
	rec["attachments"] = enc
	out, err := json.Marshal(rec)
	return out, err == nil, err
}

// underFolder re-roots path from folder `from` to folder `to` when it lies inside `from` (case-insensitive, as on
// Windows).
func underFolder(path, from, to string) (string, bool) {
	p, f := filepath.Clean(path), filepath.Clean(from)
	if len(p) <= len(f) || !strings.EqualFold(p[:len(f)], f) || !os.IsPathSeparator(p[len(f)]) {
		return "", false
	}
	return filepath.Join(filepath.Clean(to), p[len(f)+1:]), true
}
