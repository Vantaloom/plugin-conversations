package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"connectrpc.com/connect"

	storagev1 "vantaloom.dev/proto/gen/vantaloom/storage/v1"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/diskusage"
)

// StorageUsage is `storage.usage.projects` (spec 17): one global item per project — its folder (record and the
// central repository of the shared folder), counted once for the project, never per session. A session's copy of the
// shared folder is a file of that session (in its scratchpad) and counts there. A folder that is no project (a
// creation cut short, a delete that could not remove everything) is an orphan; cleaning removes it.
type StorageUsage struct {
	storagev1connect.UnimplementedStorageUsageProviderServiceHandler
	s *Service
}

func (s *Service) StorageUsage() *StorageUsage { return &StorageUsage{s: s} }

// CategoryProject is the storage category of a project's folder.
const CategoryProject = "project-shared"

type projectFolder struct {
	dir  string
	live bool
}

func (u *StorageUsage) folders() ([]projectFolder, error) {
	entries, err := os.ReadDir(u.s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	var out []projectFolder
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		out = append(out, projectFolder{dir: filepath.Join(u.s.root, e.Name()), live: u.s.projects[e.Name()] != nil || u.s.creating[e.Name()]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out, nil
}

func (u *StorageUsage) ReportStorageUsage(ctx context.Context, _ *connect.Request[storagev1.ReportStorageUsageRequest]) (*connect.Response[storagev1.ReportStorageUsageResponse], error) {
	folders, err := u.folders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	paths := make([]string, len(folders))
	for i, f := range folders {
		paths[i] = f.dir
	}
	out := &storagev1.ReportStorageUsageResponse{OwnedTopLevel: []string{filepath.Base(u.s.root)}}
	for i, r := range diskusage.Many(ctx, paths, 2) {
		if r.Err != nil {
			return nil, connect.NewError(connect.CodeInternal, r.Err)
		}
		if r.Size.Files == 0 && folders[i].live {
			continue
		}
		out.Items = append(out.Items, &storagev1.StorageUsageItem{
			Category: CategoryProject, Path: r.Path, Orphan: !folders[i].live,
			LogicalBytes: r.Size.Logical, AllocatedBytes: r.Size.Allocated, Files: r.Size.Files,
		})
	}
	return connect.NewResponse(out), nil
}

func (u *StorageUsage) CleanStorageOrphans(context.Context, *connect.Request[storagev1.CleanStorageOrphansRequest]) (*connect.Response[storagev1.CleanStorageOrphansResponse], error) {
	folders, err := u.folders()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &storagev1.CleanStorageOrphansResponse{}
	for _, f := range folders {
		if f.live {
			continue
		}
		size, err := diskusage.OfOrEmpty(f.dir)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		// Checked again under the lock: a project created meanwhile is never removed.
		u.s.mu.Lock()
		live := u.s.projects[filepath.Base(f.dir)] != nil || u.s.creating[filepath.Base(f.dir)]
		u.s.mu.Unlock()
		if live {
			continue
		}
		if err := os.RemoveAll(f.dir); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		out.Removed++
		out.FreedBytes += size.Logical
	}
	return connect.NewResponse(out), nil
}
