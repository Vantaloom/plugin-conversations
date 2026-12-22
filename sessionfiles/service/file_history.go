package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
)

// File history: every conversation keeps an append-only ledger (history/mutations.jsonl in its folder) of what its
// tools and commands changed; before / after contents live in one shared object store (sha256-addressed, zstd), so
// a fork's copied ledger keeps pointing at the same objects. Which files a command snapshot looks at is decided by
// the rules data file (snapshot-rules.json), editable in the plugin settings.

const ledgerFileName = "mutations.jsonl"

// FileHistory is the FileHistoryService handler.
type FileHistory struct {
	session_filesv1connect.UnimplementedFileHistoryServiceHandler

	rollback  rollbackState
	sessions  *Store
	objects   *filehistory.ObjectStore
	rulesPath string

	mu        sync.Mutex
	ledgers   map[string]*filehistory.Ledger // conversation id → ledger (one instance so appends serialize)
	snapshots map[string]*commandSnapshot
}

// NewFileHistory opens the shared object store and seeds the rules data file when missing.
func NewFileHistory(sessions *Store) (*FileHistory, error) {
	objects, err := filehistory.OpenObjectStore(filepath.Join(sessions.root, "objects"))
	if err != nil {
		return nil, err
	}
	h := &FileHistory{
		sessions:  sessions,
		objects:   objects,
		rulesPath: filepath.Join(sessions.root, "snapshot-rules.json"),
		ledgers:   map[string]*filehistory.Ledger{},
		snapshots: map[string]*commandSnapshot{},
	}
	if _, err := filehistory.LoadRules(h.rulesPath); err != nil {
		// A broken rules file is reported where it matters (command snapshots, the settings page), not hidden here.
		log.Printf("[session-files] snapshot rules: %v", err)
	}
	sessions.history = h
	return h, nil
}

// ledger returns the conversation's ledger, creating the session folder if needed.
func (h *FileHistory) ledger(convID string) (*filehistory.Ledger, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l, ok := h.ledgers[convID]; ok {
		return l, nil
	}
	dir, err := h.sessions.sessionDir(convID)
	if err != nil {
		return nil, err
	}
	if _, err := h.sessions.ensureSession(convID); err != nil {
		return nil, err
	}
	l, err := filehistory.OpenLedger(filepath.Join(dir, dirHistory, ledgerFileName), h.objects)
	if err != nil {
		return nil, err
	}
	h.ledgers[convID] = l
	return l, nil
}

// existingLedger opens the ledger only if the conversation has one (reads never create folders).
func (h *FileHistory) existingLedger(convID string) (*filehistory.Ledger, bool, error) {
	dir, err := h.sessions.sessionDir(convID)
	if err != nil {
		return nil, false, err
	}
	if _, err := os.Stat(filepath.Join(dir, dirHistory, ledgerFileName)); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	l, err := h.ledger(convID)
	return l, err == nil, err
}

// forget drops the cached ledger of a deleted conversation.
func (h *FileHistory) forget(convID string) {
	h.mu.Lock()
	delete(h.ledgers, convID)
	h.mu.Unlock()
}

func historyMachineID(targetFileNodeID string) (machineID string, protoNodeID string) {
	trimmed := strings.TrimSpace(targetFileNodeID)
	if trimmed == "" || trimmed == "local" {
		return filehistory.LocalMachineID, ""
	}
	return trimmed, trimmed
}

func baseNameAnyOS(p string) string {
	trimmed := strings.TrimRight(p, `/\`)
	idx := max(strings.LastIndexByte(trimmed, '/'), strings.LastIndexByte(trimmed, '\\'))
	if idx >= 0 {
		return trimmed[idx+1:]
	}
	return filepath.Base(p)
}

func (h *FileHistory) RecordFileWrite(_ context.Context, req *connect.Request[sessionfilesv1.RecordFileWriteRequest]) (*connect.Response[sessionfilesv1.RecordFileWriteResponse], error) {
	m := req.Msg
	path := strings.TrimSpace(m.GetPath())
	machineID, protoNodeID := historyMachineID(m.GetTargetFileNodeId())
	if protoNodeID == "" {
		if !filepath.IsAbs(path) {
			return nil, invalidArg(fmt.Errorf("session-files: record write: path must be absolute, got %q", path))
		}
	} else if !node.IsAbsAnyOS(path) {
		return nil, invalidArg(fmt.Errorf("session-files: record write: path must be absolute, got %q", path))
	}
	if !m.GetBeforeExists() && !m.GetAfterExists() {
		return nil, invalidArg(errors.New("session-files: record write: neither side exists"))
	}
	var before, after []byte
	if m.GetBeforeExists() {
		before = m.GetBefore()
	}
	if m.GetAfterExists() {
		after = m.GetAfter()
	}
	diff, additions, deletions := filehistory.UnifiedDiff(baseNameAnyOS(path), before, after)
	kind := changeKind(m.GetBeforeExists(), m.GetAfterExists())
	change := &sessionfilesv1.FileChange{
		Path: path, Kind: kind, UnifiedDiff: diff, Additions: uint32(additions), Deletions: uint32(deletions),
		NodeId: protoNodeID,
	}
	if m.GetBeforeExists() && m.GetAfterExists() && string(before) == string(after) {
		return connect.NewResponse(&sessionfilesv1.RecordFileWriteResponse{Change: change}), nil // nothing changed
	}
	ledger, err := h.ledger(m.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	beforeSnap, err := snapshotSide(ledger, before, m.GetBeforeExists())
	if err != nil {
		return nil, storeErr(err)
	}
	afterSnap, err := snapshotSide(ledger, after, m.GetAfterExists())
	if err != nil {
		return nil, storeErr(err)
	}
	if protoNodeID == "" {
		if info, statErr := os.Stat(path); statErr == nil && m.GetAfterExists() {
			afterSnap.Mode = uint32(info.Mode().Perm())
			afterSnap.ModifiedAt = info.ModTime().UTC()
		}
	}
	record := &filehistory.MutationRecord{
		RunID:     m.GetRoundId(),
		CallID:    m.GetToolCallId(),
		ToolName:  m.GetToolName(),
		Operation: kind,
		Status:    "completed",
		Changes: []filehistory.MutationChange{{
			MachineID: machineID,
			Path:      path,
			Kind:      kind,
			Before:    beforeSnap,
			After:     afterSnap,
			Diff:      diff,
			Additions: additions,
			Deletions: deletions,
		}},
	}
	if err := ledger.Append(record); err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.RecordFileWriteResponse{MutationId: record.ID, Change: change}), nil
}

// snapshotSide stores one side's content. Contents over the object size limit keep only their fingerprint (the
// snapshot says so with Unsaved): the change is still recorded and diffed, it just cannot be restored.
func snapshotSide(ledger *filehistory.Ledger, data []byte, exists bool) (filehistory.FileSnapshot, error) {
	if !exists {
		return filehistory.FileSnapshot{}, nil
	}
	snap, err := ledger.SnapshotContent(data, true)
	if errors.Is(err, filehistory.ErrObjectTooLarge) {
		return ledger.SnapshotContent(data, false)
	}
	return snap, err
}

func changeKind(beforeExists, afterExists bool) string {
	switch {
	case !beforeExists:
		return "created"
	case !afterExists:
		return "deleted"
	default:
		return "modified"
	}
}

func (h *FileHistory) ListFileVersions(_ context.Context, req *connect.Request[sessionfilesv1.ListFileVersionsRequest]) (*connect.Response[sessionfilesv1.ListFileVersionsResponse], error) {
	m := req.Msg
	ledger, ok, err := h.existingLedger(m.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	out := &sessionfilesv1.ListFileVersionsResponse{}
	if !ok {
		return connect.NewResponse(out), nil
	}
	machineID, protoNodeID := historyMachineID(m.GetTargetFileNodeId())
	versions, err := ledger.FileVersions(machineID, m.GetPath())
	if err != nil {
		return nil, storeErr(err)
	}
	tools := map[string]string{}
	if len(versions) > 0 {
		records, err := ledger.Records()
		if err != nil {
			return nil, storeErr(err)
		}
		for _, r := range records {
			tools[r.ID] = r.ToolName
		}
	}
	for _, v := range versions {
		out.Versions = append(out.Versions, &sessionfilesv1.FileVersion{
			Id:              v.ID,
			MutationId:      v.MutationID,
			State:           v.State,
			Kind:            v.Kind,
			CreatedAtUnixMs: v.CreatedAt.UnixMilli(),
			Additions:       uint32(v.Additions),
			Deletions:       uint32(v.Deletions),
			Size:            v.Size,
			ToolName:        tools[v.MutationID],
			ConversationId:  m.GetConversationId(),
			NodeId:          protoNodeID,
		})
	}
	return connect.NewResponse(out), nil
}

func (h *FileHistory) ReadFileVersion(_ context.Context, req *connect.Request[sessionfilesv1.ReadFileVersionRequest]) (*connect.Response[sessionfilesv1.ReadFileVersionResponse], error) {
	m := req.Msg
	ledger, ok, err := h.existingLedger(m.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("session-files: this conversation has no file history"))
	}
	machineID, _ := historyMachineID(m.GetTargetFileNodeId())
	vc, err := ledger.VersionContent(m.GetMutationId(), m.GetState(), machineID, m.GetPath())
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.ReadFileVersionResponse{
		Encoding: vc.Encoding, Content: vc.Content, Truncated: vc.Truncated, Size: vc.Size, MimeType: vc.MimeType,
	}), nil
}

func (h *FileHistory) ListMutations(_ context.Context, req *connect.Request[sessionfilesv1.ListMutationsRequest]) (*connect.Response[sessionfilesv1.ListMutationsResponse], error) {
	m := req.Msg
	ledger, ok, err := h.existingLedger(m.GetConversationId())
	if err != nil {
		return nil, storeErr(err)
	}
	out := &sessionfilesv1.ListMutationsResponse{}
	if !ok {
		return connect.NewResponse(out), nil
	}
	records, err := ledger.Records()
	if err != nil {
		return nil, storeErr(err)
	}
	round := strings.TrimSpace(m.GetRoundId())
	for _, r := range records {
		if round != "" && r.RunID != round {
			continue
		}
		fm := &sessionfilesv1.FileMutation{
			Id: r.ID, ToolCallId: r.CallID, ToolName: r.ToolName, RoundId: r.RunID, CreatedAtUnixMs: r.CreatedAt.UnixMilli(),
		}
		for _, c := range r.Changes {
			if c.Before.IsDir || c.After.IsDir {
				continue
			}
			nodeID := c.MachineID
			if nodeID == filehistory.LocalMachineID {
				nodeID = ""
			}
			fm.Changes = append(fm.Changes, &sessionfilesv1.FileChange{
				Path: c.Path, Kind: c.Kind, UnifiedDiff: c.Diff, Additions: uint32(c.Additions), Deletions: uint32(c.Deletions),
				NodeId: nodeID,
			})
		}
		out.Mutations = append(out.Mutations, fm)
	}
	return connect.NewResponse(out), nil
}

func (h *FileHistory) GetSnapshotRules(_ context.Context, _ *connect.Request[sessionfilesv1.GetSnapshotRulesRequest]) (*connect.Response[sessionfilesv1.GetSnapshotRulesResponse], error) {
	rules, err := filehistory.LoadRules(h.rulesPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	data, err := filehistory.MarshalRules(rules)
	if err != nil {
		return nil, storeErr(err)
	}
	defaults, err := filehistory.MarshalRules(filehistory.DefaultRules())
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.GetSnapshotRulesResponse{
		RulesJson: string(data), DefaultRulesJson: string(defaults), Path: h.rulesPath,
	}), nil
}

func (h *FileHistory) SaveSnapshotRules(_ context.Context, req *connect.Request[sessionfilesv1.SaveSnapshotRulesRequest]) (*connect.Response[sessionfilesv1.SaveSnapshotRulesResponse], error) {
	rules, err := filehistory.ParseRules([]byte(req.Msg.GetRulesJson()))
	if err != nil {
		return nil, invalidArg(err)
	}
	if err := filehistory.SaveRules(h.rulesPath, rules); err != nil {
		return nil, storeErr(err)
	}
	data, err := filehistory.MarshalRules(rules)
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&sessionfilesv1.SaveSnapshotRulesResponse{RulesJson: string(data)}), nil
}

// referencedObjects is every object any conversation's ledger points at. An unreadable ledger fails the whole
// collection so GC deletes nothing rather than something still in use.
func (h *FileHistory) referencedObjects() (map[string]bool, error) {
	ledgers, err := filepath.Glob(filepath.Join(h.sessions.sessionsRoot, "*", "*", dirHistory, ledgerFileName))
	if err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	for _, p := range ledgers {
		l, err := filehistory.OpenLedger(p, h.objects)
		if err != nil {
			return nil, err
		}
		if err := l.CollectObjectSHAs(refs); err != nil {
			return nil, err
		}
	}
	if err := h.collectRollbackObjects(refs); err != nil {
		return nil, err
	}
	return refs, nil
}

// collectGarbage removes objects no ledger references any more (older than the grace period).
func (h *FileHistory) collectGarbage() (filehistory.GCResult, error) {
	return filehistory.GC(h.objects, h.referencedObjects, filehistory.DefaultGCGrace)
}

// RunGC collects garbage a minute after start and then once a day, until ctx ends.
func (h *FileHistory) RunGC(ctx context.Context) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if res, err := h.collectGarbage(); err != nil {
			log.Printf("[session-files] object gc: %v", err)
		} else if res.Objects > 0 {
			log.Printf("[session-files] object gc: removed %d objects (%d bytes)", res.Objects, res.Bytes)
		}
		timer.Reset(24 * time.Hour)
	}
}
