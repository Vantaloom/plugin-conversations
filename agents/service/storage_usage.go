package service

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"

	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/diskusage"
)

// StorageUsage is the `storage.usage.acp-host` provider (L53):
//   - per conversation: its agent's runtime folder (acp-runtimes/<conversation>, runtime_dirs.go);
//   - leftovers of model / quota probes ("_…" folders in acp-runtimes) older than a probe can run;
//   - import-ledger entries whose conversation was deleted (imported_sessions.go);
//   - globally: Vantaloom's own installs of the agents (acp-bins/<agent>) and the host's settings (acp-host/).
//
// Cleaning re-checks everything right before deleting: a folder of a conversation in the live list, of a live
// session, touched in the last minute, or whose conversation the conversations service still has, stays.
type StorageUsage struct {
	storagev1connect.UnimplementedStorageUsageProviderServiceHandler
	h *Handler
}

func NewStorageUsage(h *Handler) *StorageUsage { return &StorageUsage{h: h} }

const (
	categoryAgentRuntime  = "agent-runtime"
	categoryProbeLeftover = "agent-probe-leftover"
	categoryImportLedger  = "import-ledger"
	categoryAgentBinaries = "agent-binaries"
	categoryAgentSettings = "agent-settings"

	// probeLeftoverAge: a probe (model list, quota) runs for seconds; an older "_" folder is a leftover.
	probeLeftoverAge = 10 * time.Minute
	// recentlyTouched: a runtime folder written this recently may belong to a conversation being created right now.
	recentlyTouched = time.Minute
)

func (u *StorageUsage) runtimesRoot() string { return filepath.Join(u.h.dataDir, "acp-runtimes") }
func (u *StorageUsage) binsRoot() string     { return u.h.acpBinsDir() }
func (u *StorageUsage) hostRoot() string     { return filepath.Join(u.h.dataDir, "acp-host") }

type runtimeFolder struct {
	name    string
	path    string
	probe   bool
	modTime time.Time
}

func (u *StorageUsage) runtimeFolders() ([]runtimeFolder, error) {
	entries, err := os.ReadDir(u.runtimesRoot())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []runtimeFolder
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		out = append(out, runtimeFolder{
			name: e.Name(), path: filepath.Join(u.runtimesRoot(), e.Name()),
			probe: strings.HasPrefix(e.Name(), "_"), modTime: info.ModTime(),
		})
	}
	return out, nil
}

// sanitizedLive maps each live conversation's runtime folder name to its id.
func sanitizedLive(ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		out[sanitizePathToken(id)] = id
	}
	return out
}

func (u *StorageUsage) ReportStorageUsage(ctx context.Context, req *connect.Request[storagev1.ReportStorageUsageRequest]) (*connect.Response[storagev1.ReportStorageUsageResponse], error) {
	folders, err := u.runtimeFolders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	live := sanitizedLive(req.Msg.GetLiveConversationIds())
	liveKnown := req.Msg.GetLiveKnown()

	bins, err := os.ReadDir(u.binsRoot())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	paths := make([]string, 0, len(folders)+len(bins)+1)
	for _, f := range folders {
		paths = append(paths, f.path)
	}
	for _, b := range bins {
		paths = append(paths, filepath.Join(u.binsRoot(), b.Name()))
	}
	paths = append(paths, u.hostRoot())
	results := diskusage.Many(ctx, paths, 4)
	for _, r := range results {
		if r.Err != nil {
			return nil, connect.NewError(connect.CodeInternal, r.Err)
		}
	}

	out := &storagev1.ReportStorageUsageResponse{OwnedTopLevel: []string{"acp-runtimes", "acp-bins", "acp-host"}}
	now := time.Now()
	for i, f := range folders {
		r := results[i]
		it := sizeItem(r)
		switch {
		case f.probe:
			if now.Sub(f.modTime) < probeLeftoverAge {
				continue // a probe running right now
			}
			it.Category, it.Orphan = categoryProbeLeftover, true
		default:
			it.Category = categoryAgentRuntime
			if id, ok := live[f.name]; ok {
				it.ConversationId = id
			} else {
				it.ConversationId = f.name
				it.Orphan = liveKnown && u.h.liveSession(f.name) == nil && now.Sub(f.modTime) >= recentlyTouched
			}
		}
		out.Items = append(out.Items, it)
	}
	for j, b := range bins {
		it := sizeItem(results[len(folders)+j])
		it.Category = categoryAgentBinaries
		if it.GetFiles() > 0 || b.IsDir() {
			out.Items = append(out.Items, it)
		}
	}
	host := sizeItem(results[len(results)-1])
	host.Category = categoryAgentSettings
	if host.GetFiles() > 0 {
		out.Items = append(out.Items, host)
	}
	if liveKnown {
		if n, size := u.h.orphanImports(req.Msg.GetLiveConversationIds()); n > 0 {
			out.Items = append(out.Items, &storagev1.StorageUsageItem{
				Category: categoryImportLedger, Orphan: true, Files: 0,
				LogicalBytes: size, AllocatedBytes: size,
				Path: filepath.Join(u.hostRoot(), "imported-sessions.json"),
			})
		}
	}
	return connect.NewResponse(out), nil
}

func (u *StorageUsage) CleanStorageOrphans(ctx context.Context, req *connect.Request[storagev1.CleanStorageOrphansRequest]) (*connect.Response[storagev1.CleanStorageOrphansResponse], error) {
	folders, err := u.runtimeFolders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	live := sanitizedLive(req.Msg.GetLiveConversationIds())
	out := &storagev1.CleanStorageOrphansResponse{}
	now := time.Now()
	var errs []error
	for _, f := range folders {
		switch {
		case f.probe:
			if now.Sub(f.modTime) < probeLeftoverAge {
				continue
			}
		default:
			if _, ok := live[f.name]; ok || u.h.liveSession(f.name) != nil || now.Sub(f.modTime) < recentlyTouched {
				continue
			}
			// Ask the conversations service once more; anything but "it does not exist" keeps the folder.
			if _, exists, err := u.h.conversationOf(ctx, f.name); err != nil || exists {
				continue
			}
		}
		size, err := diskusage.OfOrEmpty(f.path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := removeRuntimeDir(f.path); err != nil {
			errs = append(errs, err)
			continue
		}
		out.Removed++
		out.FreedBytes += size.Logical
	}
	n, freed, err := u.h.removeOrphanImports(ctx, req.Msg.GetLiveConversationIds())
	if err != nil {
		errs = append(errs, err)
	}
	out.Removed += uint32(n)
	out.FreedBytes += freed
	if len(errs) > 0 {
		return nil, connect.NewError(connect.CodeInternal, errors.Join(errs...))
	}
	return connect.NewResponse(out), nil
}

func sizeItem(r diskusage.Result) *storagev1.StorageUsageItem {
	return &storagev1.StorageUsageItem{
		LogicalBytes: r.Size.Logical, AllocatedBytes: r.Size.Allocated, Files: r.Size.Files, Path: r.Path,
	}
}

// orphanImports counts the import-ledger entries whose conversation is not in the live list, and the bytes they take
// in the ledger.
func (h *Handler) orphanImports(liveIDs []string) (int, uint64) {
	if h.importedSessions == nil {
		return 0, 0
	}
	live := make(map[string]bool, len(liveIDs))
	for _, id := range liveIDs {
		live[id] = true
	}
	st, _ := h.importedSessions.Get()
	var n int
	var size uint64
	for key, rec := range st.ByKey {
		if rec.Done && !live[rec.ConversationID] {
			n++
			size += ledgerEntrySize(key, rec)
		}
	}
	return n, size
}

// removeOrphanImports drops the ledger entries of conversations that are neither in the live list nor known to the
// conversations service. Entries of an import still in progress (not Done) are left to the import itself.
func (h *Handler) removeOrphanImports(ctx context.Context, liveIDs []string) (int, uint64, error) {
	if h.importedSessions == nil {
		return 0, 0, nil
	}
	live := make(map[string]bool, len(liveIDs))
	for _, id := range liveIDs {
		live[id] = true
	}
	st, _ := h.importedSessions.Get()
	gone := map[string]bool{}
	for _, rec := range st.ByKey {
		if !rec.Done || live[rec.ConversationID] || gone[rec.ConversationID] {
			continue
		}
		if _, exists, err := h.conversationOf(ctx, rec.ConversationID); err == nil && !exists {
			gone[rec.ConversationID] = true
		}
	}
	if len(gone) == 0 {
		return 0, 0, nil
	}
	var n int
	var freed uint64
	_, _, err := h.importedSessions.Update(0, func(cur persistedImportedSessions) (persistedImportedSessions, error) {
		next := maps.Clone(cur.ByKey)
		n, freed = 0, 0
		for key, rec := range next {
			if rec.Done && gone[rec.ConversationID] {
				freed += ledgerEntrySize(key, rec)
				delete(next, key)
				n++
			}
		}
		return persistedImportedSessions{ByKey: next}, nil
	})
	if err != nil {
		return 0, 0, err
	}
	return n, freed, nil
}

// forgetImportsOf drops the ledger entries of a conversation being deleted.
func (h *Handler) forgetImportsOf(convID string) error {
	if h.importedSessions == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	st, _ := h.importedSessions.Get()
	var keys []string
	for key, rec := range st.ByKey {
		if rec.ConversationID == convID {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	_, _, err := h.importedSessions.Update(0, func(cur persistedImportedSessions) (persistedImportedSessions, error) {
		next := maps.Clone(cur.ByKey)
		for _, k := range keys {
			if next[k].ConversationID == convID {
				delete(next, k)
			}
		}
		return persistedImportedSessions{ByKey: next}, nil
	})
	return err
}

func ledgerEntrySize(key string, rec importedSessionRecord) uint64 {
	raw, _ := json.Marshal(map[string]importedSessionRecord{key: rec})
	return uint64(len(raw))
}
