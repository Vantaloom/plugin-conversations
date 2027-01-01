package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	wfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1"
	"vantaloom.dev/sdk/go/acp"
)

func TestReadOnlyMountsFollowSessionHost(t *testing.T) {
	local := t.TempDir()
	sess := &managedACPSession{nodeID: "node-host", remoteMounts: []*commonv1.MachinePath{
		{NodeId: "node-host", Path: local, ReadOnly: true},
		{NodeId: "node-peer", Path: t.TempDir(), ReadOnly: true},
	}}
	if got := sess.readableDirs(); !slices.Equal(got, []string{local}) {
		t.Fatalf("local readable directories: %v", got)
	}
	sess.updateRemoteScope(nil, nil)
	if len(sess.readableDirs()) != 0 {
		t.Fatal("removed mount is still readable")
	}
}

type fakeWorkspaceFiles struct {
	mu    sync.Mutex
	calls []*wfv1.SetConversationAgentRootsRequest
}

func (f *fakeWorkspaceFiles) SetConversationAgentRoots(
	_ context.Context,
	req *connect.Request[wfv1.SetConversationAgentRootsRequest],
) (*connect.Response[wfv1.SetConversationAgentRootsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Msg)
	return connect.NewResponse(&wfv1.SetConversationAgentRootsResponse{}), nil
}

func TestManagedSessionResolvesAndLazilySyncsNativeDirs(t *testing.T) {
	fakeWF := &fakeWorkspaceFiles{}
	baseDir := t.TempDir()
	brainTemplate := filepath.Join(baseDir, "brain", acp.NativeDirACPSessionIDPlaceholder)
	resolvedBrain := filepath.Join(baseDir, "brain", "agy-123")

	host := &Handler{workspaceFiles: fakeWF}
	sess := &managedACPSession{
		host:           host,
		conversationID: "conv-l88-1",
		acpSessionID:   "agy-123",
		launchNativeDirs: []*acphostv1.AcpNativeDirSpec{{
			Path:     brainTemplate,
			Label:    "Antigravity · brain",
			ReadOnly: true,
		}},
	}

	// 1. Initial sync before directory exists on disk: readableDirs already contains it, workspace-files receives 1 call.
	sess.syncNativeDirs(context.Background())
	if !slices.Contains(sess.readableDirs(), resolvedBrain) {
		t.Fatalf("expected readableDirs to contain %q, got %v", resolvedBrain, sess.readableDirs())
	}
	if len(fakeWF.calls) != 1 || len(fakeWF.calls[0].GetRoots()) != 1 || fakeWF.calls[0].GetRoots()[0].GetPath() != resolvedBrain {
		t.Fatalf("unexpected initial SetConversationAgentRoots calls: %+v", fakeWF.calls)
	}

	// Idempotent when nothing changed on disk.
	sess.checkLazyNativeDirs()
	if len(fakeWF.calls) != 1 {
		t.Fatalf("expected no duplicate RPC when disk state unchanged, got %d", len(fakeWF.calls))
	}

	// 2. Agent creates brain/agy-123 mid-turn -> checkLazyNativeDirs triggers a fresh sync so workspace-files mounts it.
	if err := os.MkdirAll(resolvedBrain, 0o700); err != nil {
		t.Fatal(err)
	}
	sess.checkLazyNativeDirs()
	if len(fakeWF.calls) != 2 {
		t.Fatalf("expected second sync after lazy directory creation, got %d", len(fakeWF.calls))
	}

	// 3. Dynamic bridge update (e.g. Claude Code scratchpad) merges and syncs.
	claudeScratch := filepath.Join(baseDir, "claude-scratch")
	if err := os.MkdirAll(claudeScratch, 0o700); err != nil {
		t.Fatal(err)
	}
	sess.recordDynamicNativeDirs([]acp.NativeDirReport{{
		Path:     claudeScratch,
		Label:    "Claude Code · scratchpad",
		ReadOnly: true,
	}})
	if len(fakeWF.calls) != 3 || len(fakeWF.calls[2].GetRoots()) != 2 {
		t.Fatalf("expected merged 2 roots on dynamic update, got %+v", fakeWF.calls)
	}
	if !slices.Contains(sess.readableDirs(), claudeScratch) {
		t.Fatalf("expected readableDirs to contain dynamic scratchpad %q", claudeScratch)
	}
}
