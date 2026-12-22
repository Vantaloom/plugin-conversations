package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/sdk/go/filehistory"
)

// Command snapshots: a command judged to edit files (sed -i, redirects into a file, Set-Content, …) gets its
// workspace roots snapshotted before and after; the difference is recorded like a tool's write. Snapshots hold file
// contents in memory between Begin and Finish, so abandoned ones expire.

const commandSnapshotTTL = 2 * time.Hour

type commandSnapshot struct {
	convID           string
	callID           string
	command          string
	roundID          string
	targetFileNodeID string
	filter           *filehistory.Filter
	before           []*filehistory.RootSnapshot
	started          time.Time
}

func newSnapshotID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "snap-" + hex.EncodeToString(b[:])
}

func (h *FileHistory) BeginCommandSnapshot(ctx context.Context, req *connect.Request[sessionfilesv1.BeginCommandSnapshotRequest]) (*connect.Response[sessionfilesv1.BeginCommandSnapshotResponse], error) {
	m := req.Msg
	if !filehistory.CommandIsEditClass(m.GetCommand()) {
		return connect.NewResponse(&sessionfilesv1.BeginCommandSnapshotResponse{}), nil
	}
	if err := validConversationID(m.GetConversationId()); err != nil {
		return nil, invalidArg(err)
	}
	roots, err := snapshotRoots(m.GetRoots())
	if err != nil {
		return nil, invalidArg(err)
	}
	rules, err := filehistory.LoadRules(h.rulesPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	filter, err := filehistory.NewFilter(rules)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	snap := &commandSnapshot{
		convID: m.GetConversationId(), callID: m.GetToolCallId(), command: m.GetCommand(), roundID: m.GetRoundId(),
		targetFileNodeID: strings.TrimSpace(m.GetTargetFileNodeId()),
		filter:           filter, started: time.Now(),
	}
	for _, root := range roots {
		rs, err := filehistory.SnapshotRoot(ctx, root, filter, filehistory.DefaultCommandSnapshotMaxFiles)
		if err != nil {
			return nil, storeErr(fmt.Errorf("snapshot %s: %w", root, err))
		}
		snap.before = append(snap.before, rs)
	}
	id := newSnapshotID()
	h.mu.Lock()
	for k, s := range h.snapshots {
		if time.Since(s.started) > commandSnapshotTTL {
			delete(h.snapshots, k)
		}
	}
	h.snapshots[id] = snap
	h.mu.Unlock()
	return connect.NewResponse(&sessionfilesv1.BeginCommandSnapshotResponse{EditClass: true, SnapshotId: id}), nil
}

// snapshotRoots keeps existing absolute directories, deduplicated, dropping any nested inside another.
func snapshotRoots(in []string) ([]string, error) {
	var roots []string
	for _, r := range in {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if !filepath.IsAbs(r) {
			return nil, fmt.Errorf("session-files: snapshot root must be absolute, got %q", r)
		}
		info, err := os.Stat(r)
		if err != nil || !info.IsDir() {
			continue // a root that is gone has nothing to snapshot
		}
		roots = append(roots, filepath.Clean(r))
	}
	slices.Sort(roots)
	roots = slices.Compact(roots)
	out := roots[:0]
	for _, r := range roots {
		nested := false
		for _, kept := range out {
			if rel, err := filepath.Rel(kept, r); err == nil && !strings.HasPrefix(rel, "..") {
				nested = true
				break
			}
		}
		if !nested {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("session-files: no existing root to snapshot")
	}
	return out, nil
}

func (h *FileHistory) takeSnapshot(id string) (*commandSnapshot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.snapshots[id]
	delete(h.snapshots, id)
	return s, ok
}

func (h *FileHistory) FinishCommandSnapshot(ctx context.Context, req *connect.Request[sessionfilesv1.FinishCommandSnapshotRequest]) (*connect.Response[sessionfilesv1.FinishCommandSnapshotResponse], error) {
	snap, ok := h.takeSnapshot(req.Msg.GetSnapshotId())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session-files: command snapshot %q not found (expired?)", req.Msg.GetSnapshotId()))
	}
	ledger, err := h.ledger(snap.convID)
	if err != nil {
		return nil, storeErr(err)
	}
	out := &sessionfilesv1.FinishCommandSnapshotResponse{}
	var changes []filehistory.MutationChange
	for _, before := range snap.before {
		after, err := filehistory.SnapshotRoot(ctx, before.Root, snap.filter, filehistory.DefaultCommandSnapshotMaxFiles)
		if err != nil {
			return nil, storeErr(fmt.Errorf("snapshot %s: %w", before.Root, err))
		}
		diffs, err := filehistory.DiffSnapshots(ledger, before, after, filehistory.SnapshotDiffOptions{SaveContent: true})
		if err != nil {
			return nil, storeErr(err)
		}
		capped := before.Capped || after.Capped
		if capped {
			out.Capped = true
		}
		machineID, _ := historyMachineID(snap.targetFileNodeID)
		for _, c := range diffs {
			// An incomplete snapshot cannot tell a created / deleted file from one it did not see.
			if capped && c.Kind != "modified" {
				continue
			}
			c.MachineID = machineID
			changes = append(changes, c)
		}
	}
	if len(changes) == 0 {
		return connect.NewResponse(out), nil
	}
	started := snap.started.UTC()
	record := &filehistory.MutationRecord{
		RunID:        snap.roundID,
		CallID:       snap.callID,
		ToolName:     req.Msg.GetToolName(),
		Operation:    "command",
		Status:       "completed",
		Arguments:    map[string]any{"command": snap.command},
		Changes:      changes,
		RunStartedAt: &started,
	}
	if err := ledger.Append(record); err != nil {
		return nil, storeErr(err)
	}
	out.MutationId = record.ID
	_, protoNodeID := historyMachineID(snap.targetFileNodeID)
	for _, c := range changes {
		out.Changes = append(out.Changes, &sessionfilesv1.FileChange{
			Path: c.Path, Kind: c.Kind, UnifiedDiff: c.Diff, Additions: uint32(c.Additions), Deletions: uint32(c.Deletions),
			NodeId: protoNodeID,
		})
	}
	return connect.NewResponse(out), nil
}

func (h *FileHistory) CancelCommandSnapshot(_ context.Context, req *connect.Request[sessionfilesv1.CancelCommandSnapshotRequest]) (*connect.Response[sessionfilesv1.CancelCommandSnapshotResponse], error) {
	h.takeSnapshot(req.Msg.GetSnapshotId())
	return connect.NewResponse(&sessionfilesv1.CancelCommandSnapshotResponse{}), nil
}
