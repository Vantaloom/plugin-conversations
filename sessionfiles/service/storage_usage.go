package service

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/diskusage"
)

// StorageUsage is the `storage.usage.session-files` provider (L53): per conversation the scratchpad, attachments,
// file history, saved composer state and session-level capabilities; globally the snapshot object store shared by
// all conversations. A folder whose conversation no longer exists is an orphan; cleaning removes it only after the
// conversations service confirms, right before deleting, that the conversation is gone.
type StorageUsage struct {
	storagev1connect.UnimplementedStorageUsageProviderServiceHandler
	s *Store
}

func NewStorageUsage(s *Store) *StorageUsage { return &StorageUsage{s: s} }

const (
	categoryScratchpad   = "scratchpad"
	categoryDownloads    = "downloads"
	categoryFileHistory  = "file-history"
	categorySessionState = "session-state"
	categoryCapabilities = "session-capabilities"
	categoryObjects      = "snapshot-objects"
	categoryIndex        = "session-files-index"
)

// sessionFolder is one conversation's folder under sessions/<bucket>/<id>.
type sessionFolder struct {
	id  string
	dir string
}

func (s *Store) listSessionFolders() ([]sessionFolder, error) {
	buckets, err := os.ReadDir(s.sessionsRoot)
	if err != nil {
		return nil, err
	}
	var out []sessionFolder
	for _, b := range buckets {
		if !b.IsDir() {
			continue
		}
		convs, err := os.ReadDir(filepath.Join(s.sessionsRoot, b.Name()))
		if err != nil {
			return nil, err
		}
		for _, c := range convs {
			if c.IsDir() && validConversationID(c.Name()) == nil {
				out = append(out, sessionFolder{id: c.Name(), dir: filepath.Join(s.sessionsRoot, b.Name(), c.Name())})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out, nil
}

func (u *StorageUsage) ReportStorageUsage(ctx context.Context, req *connect.Request[storagev1.ReportStorageUsageRequest]) (*connect.Response[storagev1.ReportStorageUsageResponse], error) {
	folders, err := u.s.listSessionFolders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	live := make(map[string]bool, len(req.Msg.GetLiveConversationIds()))
	for _, id := range req.Msg.GetLiveConversationIds() {
		live[id] = true
	}
	orphanCheck := req.Msg.GetLiveKnown()

	// Per folder: scratchpad (whole), downloads (inside it), history, state, capabilities.
	const parts = 5
	paths := make([]string, 0, len(folders)*parts+1)
	for _, f := range folders {
		p := pathsFor(f.id, f.dir)
		paths = append(paths, p.GetScratchpad(), p.GetDownloads(), filepath.Join(f.dir, dirHistory), filepath.Join(f.dir, dirState), p.GetCapabilities())
	}
	paths = append(paths, filepath.Join(u.s.root, "objects"))
	results := diskusage.Many(ctx, paths, 4)
	for _, r := range results {
		if r.Err != nil {
			return nil, connect.NewError(connect.CodeInternal, r.Err)
		}
	}

	out := &storagev1.ReportStorageUsageResponse{OwnedTopLevel: []string{filepath.Base(u.s.root)}}
	for i, f := range folders {
		orphan := orphanCheck && !live[f.id]
		r := results[i*parts : i*parts+parts]
		scratch := r[0].Size
		down := r[1].Size
		scratch.Logical -= min(scratch.Logical, down.Logical)
		scratch.Allocated -= min(scratch.Allocated, down.Allocated)
		scratch.Files -= min(scratch.Files, down.Files)
		add := func(category string, path string, size diskusage.Size) {
			if size.Files == 0 {
				return
			}
			out.Items = append(out.Items, &storagev1.StorageUsageItem{
				ConversationId: f.id, Category: category, Orphan: orphan, Path: path,
				LogicalBytes: size.Logical, AllocatedBytes: size.Allocated, Files: size.Files,
			})
		}
		add(categoryScratchpad, r[0].Path, scratch)
		add(categoryDownloads, r[1].Path, down)
		add(categoryFileHistory, r[2].Path, r[2].Size)
		add(categorySessionState, r[3].Path, r[3].Size)
		add(categoryCapabilities, r[4].Path, r[4].Size)
	}
	objects := results[len(results)-1]
	if objects.Size.Files > 0 {
		out.Items = append(out.Items, &storagev1.StorageUsageItem{
			Category: categoryObjects, Path: objects.Path,
			LogicalBytes: objects.Size.Logical, AllocatedBytes: objects.Size.Allocated, Files: objects.Size.Files,
		})
	}
	index, err := u.indexFiles()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if index.Files > 0 {
		out.Items = append(out.Items, &storagev1.StorageUsageItem{
			Category: categoryIndex, Path: u.s.root,
			LogicalBytes: index.Logical, AllocatedBytes: index.Allocated, Files: index.Files,
		})
	}
	return connect.NewResponse(out), nil
}

// indexFiles: the plugin's own files at its root (snapshot rules…), outside sessions/ and objects/.
func (u *StorageUsage) indexFiles() (diskusage.Size, error) {
	var total diskusage.Size
	entries, err := os.ReadDir(u.s.root)
	if err != nil {
		return total, err
	}
	for _, e := range entries {
		if e.Name() == "sessions" || e.Name() == "objects" {
			continue
		}
		s, err := diskusage.OfOrEmpty(filepath.Join(u.s.root, e.Name()))
		if err != nil {
			return total, err
		}
		total.Add(s)
	}
	return total, nil
}

func (u *StorageUsage) CleanStorageOrphans(ctx context.Context, req *connect.Request[storagev1.CleanStorageOrphansRequest]) (*connect.Response[storagev1.CleanStorageOrphansResponse], error) {
	live := make(map[string]bool, len(req.Msg.GetLiveConversationIds()))
	for _, id := range req.Msg.GetLiveConversationIds() {
		live[id] = true
	}
	folders, err := u.s.listSessionFolders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &storagev1.CleanStorageOrphansResponse{}
	for _, f := range folders {
		if live[f.id] || !u.s.conversationGone(ctx, f.id) {
			continue
		}
		size, err := diskusage.OfOrEmpty(f.dir)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		u.s.cancelUploadsOf(f.id)
		if err := removeConversationFolder(f.dir); err != nil {
			return nil, storeErr(err)
		}
		if u.s.history != nil {
			u.s.history.forget(f.id)
		}
		out.Removed++
		out.FreedBytes += size.Logical
	}
	return connect.NewResponse(out), nil
}

// conversationGone: the conversations service says this conversation does not exist (NotFound). Any other answer —
// including not being able to ask — counts as "still there", so a folder is never removed by mistake.
func (s *Store) conversationGone(ctx context.Context, convID string) bool {
	if s.conv == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := s.conv.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	return connect.CodeOf(err) == connect.CodeNotFound
}
