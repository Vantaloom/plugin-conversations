package store

import (
	"os"
	"path/filepath"
)

// StorageDirs is what storage usage (L53) reports for the conversation store: the folder of every conversation that
// exists, folders under the store no conversation owns (an unreadable manifest, a delete that failed half-way — kept
// as possibly recoverable, never offered for cleaning), and the store's own index files.
type StorageDirs struct {
	Live      map[string]string
	Stray     []string
	IndexPath []string
	Root      string
}

// StorageDirs lists the store's folders for storage usage.
func (e *Engine) StorageDirs() (StorageDirs, error) {
	out := StorageDirs{Live: map[string]string{}, Root: e.rootDir}
	e.dirMu.RLock()
	for id, ce := range e.entries {
		ce.mu.RLock()
		deleted := ce.deleted
		ce.mu.RUnlock()
		if !deleted {
			out.Live[id] = ce.dir
		}
	}
	e.dirMu.RUnlock()

	owned := make(map[string]bool, len(out.Live))
	for _, dir := range out.Live {
		owned[filepath.Clean(dir)] = true
	}
	buckets, err := os.ReadDir(e.convsDir)
	if err != nil && !os.IsNotExist(err) {
		return out, err
	}
	for _, b := range buckets {
		if !b.IsDir() {
			out.Stray = append(out.Stray, filepath.Join(e.convsDir, b.Name()))
			continue
		}
		bPath := filepath.Join(e.convsDir, b.Name())
		children, err := os.ReadDir(bPath)
		if err != nil {
			return out, err
		}
		for _, ch := range children {
			p := filepath.Join(bPath, ch.Name())
			if !owned[filepath.Clean(p)] {
				out.Stray = append(out.Stray, p)
			}
		}
	}

	rootEntries, err := os.ReadDir(e.rootDir)
	if err != nil {
		return out, err
	}
	for _, re := range rootEntries {
		p := filepath.Join(e.rootDir, re.Name())
		if filepath.Clean(p) != filepath.Clean(e.convsDir) {
			out.IndexPath = append(out.IndexPath, p)
		}
	}
	return out, nil
}
