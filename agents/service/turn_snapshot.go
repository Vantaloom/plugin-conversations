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
	handles map[string]string
}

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
	f.handles = map[string]string{}
	roots := rollbackRoots(t.reqSnap.WorkspaceRoots, t.reqSnap.RemoteWorkspaces)
	for n, dirs := range roots {
		budget := 30 * time.Second
		if n != node.LocalID {
			budget = 6 * time.Second
		}
		ctx, cancel := context.WithTimeout(node.WithTargetNode(t.promptCtx, n), budget)
		res, err := s.host.historyClient.BeginRunSnapshot(ctx, connect.NewRequest(&sf.BeginRunSnapshotRequest{Run: &sf.RunSnapshot{ConversationId: s.conversationID, RoundId: t.roundID, Roots: dirs, Remote: n != node.LocalID}}))
		cancel()
		if err != nil {
			log.Printf("[rollback] incomplete baseline %s %s: %v", n, t.roundID, err)
			continue
		}
		f.handles[n] = res.Msg.SnapshotId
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
	for n, id := range f.handles {
		ctx, cancel := context.WithTimeout(node.WithTargetNode(context.Background(), n), 45*time.Second)
		_, err := s.host.historyClient.FinishRunSnapshot(ctx, connect.NewRequest(&sf.FinishRunSnapshotRequest{SnapshotId: id}))
		cancel()
		if err != nil {
			log.Printf("[rollback] incomplete snapshot %s %s: %v", n, t.roundID, err)
		}
	}
}
