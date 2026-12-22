package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/jev/v1/jevv1connect"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/sdk/go/config"
	fh "vantaloom.dev/sdk/go/filehistory"
)

type rollbackState struct {
	lock     sync.Mutex
	runs     sync.Map
	progress sync.Map
	scorer   jevv1connect.JevServiceClient
	scores   scoreQueue
}
type capturedRoot struct {
	scan  *fh.Scanner
	tree  *fh.Tree
	index string
}
type runCapture struct {
	id, conv, round string
	remote          bool
	started         time.Time
	finishing       sync.Mutex
	offset          int64
	trees           []capturedRoot
	task            string
	prev            fh.FileSnapshot
}

func (h *FileHistory) BindScorer(c jevv1connect.JevServiceClient) { h.rollback.scorer = c }

func (h *FileHistory) runtimeRoots(id string, user []string, remote bool) ([]string, error) {
	dir, e := h.sessions.sessionDir(id)
	if e != nil {
		return nil, e
	}
	data := filepath.Dir(h.sessions.root)
	var roots []string
	for _, path := range user {
		path = filepath.Clean(path)
		if !filepath.IsAbs(path) || path == filepath.Dir(path) || fh.IsProtectedPath(path) || insideDir(path, data) || insideDir(data, path) {
			continue
		}
		if s, e := os.Lstat(path); e == nil && s.IsDir() && s.Mode()&os.ModeSymlink == 0 {
			roots = append(roots, path)
			for _, sub := range []string{"memory", "skills", "rules"} {
				subroot := filepath.Join(path, ".vantaloom", sub)
				roots = append(roots, subroot)
			}
		}
	}
	if !remote {
		roots = append(roots, filepath.Join(dir, dirScratchpad), filepath.Join(dir, dirCapabilities, "memory"), filepath.Join(dir, dirCapabilities, "skills"),
			filepath.Join(data, "agent-memory", "agents"), filepath.Join(data, "agent-skills", "skills"), filepath.Join(data, "agent-rules"))
	}
	slices.Sort(roots)
	return slices.Compact(roots), nil
}
func (h *FileHistory) taskFile(id string) string {
	return filepath.Join(filepath.Dir(h.sessions.root), "task-mode", id+".json")
}
func taskSnapshot(l *fh.Ledger, path string) (fh.FileSnapshot, error) {
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return fh.FileSnapshot{}, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		return fh.FileSnapshot{}, errors.New("task snapshot unavailable")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return fh.FileSnapshot{}, e
	}
	v, e := l.SnapshotContent(b, true)
	v.Mode = uint32(st.Mode().Perm())
	return v, e
}
func (h *FileHistory) BeginRunSnapshot(ctx context.Context, req *connect.Request[sf.BeginRunSnapshotRequest]) (*connect.Response[sf.BeginRunSnapshotResponse], error) {
	run := req.Msg.GetRun()
	if run.GetRoundId() == "" || validConversationID(run.GetConversationId()) != nil {
		return nil, invalidArg(errors.New("missing round or conversation"))
	}
	id := run.ConversationId
	l, err := h.ledger(id)
	if err != nil {
		return nil, storeErr(err)
	}
	cap := &runCapture{id: newSnapshotID(), conv: id, round: run.RoundId, started: time.Now().UTC(), offset: l.Size(), remote: run.Remote}
	roots, err := h.runtimeRoots(id, run.Roots, run.Remote || run.TransactionId == "background")
	if err != nil {
		return nil, storeErr(err)
	}
	if !run.Remote && run.TransactionId != "background" {
		cap.task = h.taskFile(id)
		cap.prev, err = taskSnapshot(l, cap.task)
		if err != nil {
			return nil, storeErr(err)
		}
	}
	rules, err := fh.LoadRules(h.rulesPath)
	if err != nil {
		return nil, storeErr(err)
	}
	for _, root := range roots {
		if !fh.SafeScanRoot(root) {
			continue
		}
		filter, err := fh.NewFilter(rules)
		if err != nil {
			return nil, storeErr(err)
		}
		scanner, err := fh.NewScanner(h.objects, filter)
		if err != nil {
			return nil, storeErr(err)
		}
		scanner.EnableRollback(fh.TrackedFiles(ctx, root))
		index := filepath.Join(h.sessions.root, "tree-state", fh.IndexFileName(root))
		tree, err := scanner.ScanRoot(ctx, root, index)
		if err != nil {
			return nil, storeErr(err)
		}
		cap.trees = append(cap.trees, capturedRoot{scanner, tree, index})
	}
	h.rollback.runs.Store(cap.id, cap)
	return connect.NewResponse(&sf.BeginRunSnapshotResponse{SnapshotId: cap.id}), nil
}

func (h *FileHistory) FinishRunSnapshot(ctx context.Context, req *connect.Request[sf.FinishRunSnapshotRequest]) (*connect.Response[sf.FinishRunSnapshotResponse], error) {
	id := req.Msg.SnapshotId
	v, ok := h.rollback.runs.Load(id)
	if !ok {
		return nil, invalidArg(errors.New("unknown run snapshot"))
	}
	cap := v.(*runCapture)
	if !cap.finishing.TryLock() {
		return nil, invalidArg(errors.New("snapshot already finishing"))
	}
	defer h.rollback.runs.Delete(id)
	l, err := h.ledger(cap.conv)
	if err != nil {
		return nil, storeErr(err)
	}
	var changes []fh.MutationChange
	seen := map[string]bool{}
	excluded := 0
	capped := false
	for _, root := range cap.trees {
		if !fh.SafeScanRoot(root.tree.Root) {
			capped = true
			continue
		}
		after, e := root.scan.ScanRoot(ctx, root.tree.Root, root.index)
		if e != nil {
			return nil, storeErr(e)
		}
		diffs, e := root.scan.DiffTrees(root.tree, after)
		if e != nil {
			return nil, storeErr(e)
		}
		incomplete := root.tree.Capped || after.Capped
		capped = capped || incomplete
		excluded += after.Excluded
		for _, c := range diffs {
			if incomplete && c.Kind != "modified" || seen[c.Path] {
				continue
			}
			changes = append(changes, c)
			seen[c.Path] = true
		}
	}
	var direct []fh.MutationRecord
	err = l.StreamChanges(ctx, cap.offset, func(row *fh.RollbackRecord) error {
		if row.RunID != cap.round {
			return nil
		}
		r := fh.MutationRecord{}
		for _, c := range row.Changes {
			if seen[c.Path] {
				r.Changes = append(r.Changes, fh.MutationChange{MachineID: c.MachineID, Path: c.Path, Before: c.Before, After: c.After})
			}
		}
		if len(r.Changes) > 0 {
			direct = append(direct, r)
		}
		return nil
	}, nil)
	if err != nil {
		return nil, storeErr(err)
	}
	changes = fh.FilterRunDiffChanges(changes, direct)
	count := len(changes)
	if cap.task != "" {
		now, err := taskSnapshot(l, cap.task)
		if err != nil {
			return nil, storeErr(err)
		}
		if cap.prev.SHA256 != now.SHA256 || cap.prev.Exists != now.Exists {
			kind := "modified"
			if !cap.prev.Exists {
				kind = "created"
			} else if !now.Exists {
				kind = "deleted"
			}
			task := fh.MutationRecord{RunID: cap.round, RunStartedAt: &cap.started, ToolName: "task-mode", Operation: "task", Status: "done", Changes: []fh.MutationChange{{MachineID: "local", Path: cap.task, Kind: kind, Before: cap.prev, After: now}}}
			if e := l.Append(&task); e != nil {
				return nil, storeErr(e)
			}
			count++
		}
	}
	if len(changes) > 0 || capped {
		r := fh.BuildRunDiffRecord(cap.round, cap.started, capped, changes)
		if e := l.Append(&r); e != nil {
			return nil, storeErr(e)
		}
	}
	meta := struct {
		Incomplete bool
		Excluded   int
	}{capped, excluded}
	b, _ := json.Marshal(meta)
	if e := config.WriteFileAtomic(filepath.Join(filepath.Dir(l.Path()), "scope-summary.json"), b, 0600); e != nil {
		return nil, storeErr(e)
	}
	if !cap.remote && len(changes) > 0 {
		go h.queueScores(changes)
	}
	return connect.NewResponse(&sf.FinishRunSnapshotResponse{Changed: uint32(count), Incomplete: capped}), nil
}
func (h *FileHistory) CancelRunSnapshot(ctx context.Context, r *connect.Request[sf.CancelRunSnapshotRequest]) (*connect.Response[sf.CancelRunSnapshotResponse], error) {
	// Cancellation of a prompt does not roll back disk writes.
	_, e := h.FinishRunSnapshot(ctx, connect.NewRequest(&sf.FinishRunSnapshotRequest{SnapshotId: r.Msg.SnapshotId}))
	if e != nil {
		return nil, e
	}
	return connect.NewResponse(&sf.CancelRunSnapshotResponse{}), nil
}
func (h *FileHistory) collectRollbackObjects(into map[string]bool) error {
	var active bool
	h.rollback.runs.Range(func(_, v any) bool { active = true; return false })
	if active {
		return errors.New("run snapshot active; defer collection")
	}
	indices, e := filepath.Glob(filepath.Join(h.sessions.root, "tree-state", "*.json"))
	if e != nil {
		return e
	}
	for _, path := range indices {
		if err := fh.ReadIndexObjectSHAs(path, into); err != nil {
			return err
		}
	}
	for _, name := range []string{"undo-state.json", "rollback-pending.json"} {
		paths, e := filepath.Glob(filepath.Join(h.sessions.sessionsRoot, "*", "*", dirHistory, name))
		if e != nil {
			return e
		}
		for _, p := range paths {
			if err := fh.CollectRollbackRefs(p, into); err != nil {
				return err
			}
		}
	}
	return nil
}
