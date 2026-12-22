package service

import (
	"context"
	"path/filepath"
	"sort"

	"connectrpc.com/connect"

	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/diskusage"
)

// StorageUsage is this plugin's `storage.usage.conversations` provider (L53). The conversations it reports are what
// storage management takes as "the conversations that exist". Folders no conversation owns are reported but never
// cleaned here: a folder whose manifest cannot be read may still be recovered.
type StorageUsage struct {
	storagev1connect.UnimplementedStorageUsageProviderServiceHandler
	h *Handler
}

func NewStorageUsage(h *Handler) *StorageUsage { return &StorageUsage{h: h} }

const (
	categoryConversationData  = "conversation-data"
	categoryConversationStray = "conversation-unreadable"
	categoryConversationIndex = "conversation-index"
)

func (s *StorageUsage) ReportStorageUsage(ctx context.Context, _ *connect.Request[storagev1.ReportStorageUsageRequest]) (*connect.Response[storagev1.ReportStorageUsageResponse], error) {
	dirs, err := s.h.eng.StorageDirs()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	ids := make([]string, 0, len(dirs.Live))
	for id := range dirs.Live {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	paths := make([]string, 0, len(ids)+len(dirs.Stray)+len(dirs.IndexPath))
	for _, id := range ids {
		paths = append(paths, dirs.Live[id])
	}
	paths = append(paths, dirs.Stray...)
	paths = append(paths, dirs.IndexPath...)

	results := diskusage.Many(ctx, paths, 4)
	out := &storagev1.ReportStorageUsageResponse{OwnedTopLevel: []string{filepath.Base(dirs.Root)}}
	var index diskusage.Size
	for i, r := range results {
		if r.Err != nil {
			return nil, connect.NewError(connect.CodeInternal, r.Err)
		}
		switch {
		case i < len(ids):
			out.Items = append(out.Items, item(ids[i], categoryConversationData, r))
		case i < len(ids)+len(dirs.Stray):
			out.Items = append(out.Items, item("", categoryConversationStray, r))
		default:
			index.Add(r.Size)
		}
	}
	if index.Files > 0 {
		out.Items = append(out.Items, item("", categoryConversationIndex, diskusage.Result{Path: dirs.Root, Size: index}))
	}
	return connect.NewResponse(out), nil
}

// CleanStorageOrphans removes nothing: see StorageUsage.
func (s *StorageUsage) CleanStorageOrphans(context.Context, *connect.Request[storagev1.CleanStorageOrphansRequest]) (*connect.Response[storagev1.CleanStorageOrphansResponse], error) {
	return connect.NewResponse(&storagev1.CleanStorageOrphansResponse{}), nil
}

func item(convID, category string, r diskusage.Result) *storagev1.StorageUsageItem {
	return &storagev1.StorageUsageItem{
		ConversationId: convID,
		Category:       category,
		LogicalBytes:   r.Size.Logical,
		AllocatedBytes: r.Size.Allocated,
		Files:          r.Size.Files,
		Path:           r.Path,
	}
}
