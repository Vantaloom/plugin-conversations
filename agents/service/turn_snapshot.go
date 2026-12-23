package service

import (
	"connectrpc.com/connect"
	"context"
	"log"
	"sync"
	"time"
	common "vantaloom.dev/proto/gen/vantaloom/common/v1"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/sdk/go/node"
)

type turnFileSnapshot struct {
	mu      sync.Mutex
	closed  bool
	handles []snapshotHandle
}

type snapshotHandle struct{ node, id string }

// addedFolderSnapshot tells the file history that only the folders named are to be covered: the scratchpad and the
// session's own files are in the turn's first snapshot already.
const addedFolderSnapshot = "background"

func rollbackRoots(local []string, remote []*common.MachinePath) map[string][]string {
	out := map[string][]string{node.LocalID: local}
	for _, m := range remote {
		if !m.ReadOnly && m.NodeId != "" && m.NodeId != node.LocalID && m.Path != "" {
			out[m.NodeId] = append(out[m.NodeId], m.Path)
		}
	}
	return out
}
func (s *managedACPSession) startFileSnapshot(t *turnState) {
	if t == nil || t.reqSnap == nil || s.host == nil || s.host.historyClient == nil || t.roundID == "" {
		return
	}
	f := &t.fileSnapshot
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	s.beginSnapshotsLocked(t, rollbackRoots(t.reqSnap.WorkspaceRoots, t.reqSnap.RemoteWorkspaces), "")
}

// snapshotAddedFolders brings folders the agent was given in the middle of the turn under the turn's rollback, as they
// are before its first change there.
func (s *managedACPSession) snapshotAddedFolders(local []string, mounts []*common.MachinePath) {
	s.mu.Lock()
	t := s.activeTurn
	s.mu.Unlock()
	if t == nil || s.host == nil || s.host.historyClient == nil || t.roundID == "" {
		return
	}
	roots := rollbackRoots(local, mounts)
	if len(local) == 0 {
		delete(roots, node.LocalID)
	}
	f := &t.fileSnapshot
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		s.beginSnapshotsLocked(t, roots, addedFolderSnapshot)
	}
}

// beginSnapshotsLocked: t.fileSnapshot.mu held.
func (s *managedACPSession) beginSnapshotsLocked(t *turnState, roots map[string][]string, transaction string) {
	for n, dirs := range roots {
		budget := 30 * time.Second
		if n != node.LocalID {
			budget = 6 * time.Second
		}
		ctx, cancel := context.WithTimeout(node.WithTargetNode(t.promptCtx, n), budget)
		res, err := s.host.historyClient.BeginRunSnapshot(ctx, connect.NewRequest(&sf.BeginRunSnapshotRequest{Run: &sf.RunSnapshot{
			ConversationId: s.conversationID, RoundId: t.roundID, Roots: dirs, Remote: n != node.LocalID, TransactionId: transaction,
		}}))
		cancel()
		if err != nil {
			log.Printf("[rollback] incomplete baseline %s %s: %v", n, t.roundID, err)
			continue
		}
		t.fileSnapshot.handles = append(t.fileSnapshot.handles, snapshotHandle{node: n, id: res.Msg.SnapshotId})
	}
}

func (s *managedACPSession) finishFileSnapshot(t *turnState) {
	if t == nil {
		return
	}
	f := &t.fileSnapshot
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.closed = true
	for _, snap := range f.handles {
		ctx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), snap.node), 45*time.Second)
		_, err := s.host.historyClient.FinishRunSnapshot(ctx, connect.NewRequest(&sf.FinishRunSnapshotRequest{SnapshotId: snap.id}))
		cancel()
		if err != nil {
			log.Printf("[rollback] incomplete snapshot %s %s: %v", snap.node, t.roundID, err)
		}
	}
}
