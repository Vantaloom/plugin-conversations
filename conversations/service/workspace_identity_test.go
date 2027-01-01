package service_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func TestConversationWorkspaceIdentity(t *testing.T) {
	ctx := context.Background()
	const selfID = "node-x99"
	const selfHub = "11111111111111111111111111111111"
	const unknownHub = "22222222222222222222222222222222"
	const peer = "node-peer"
	const peerHub = "33333333333333333333333333333333"
	opts := store.Options{RootDir: t.TempDir(), NodeID: selfID}
	root := filepath.Join(t.TempDir(), "FactLoom")
	readOnly := filepath.Join(root, "archive")
	grants := []string{selfHub, unknownHub}
	workspace := &commonv1.MachinePath{NodeId: selfHub, Path: root}
	seed, err := store.OpenEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"legacy", "remove-root"} {
		_, err = seed.CreateConversation(&conversationsv1.CreateConversationRequest{
			ConversationId:       id,
			RemoteWorkspaces:     []*commonv1.MachinePath{workspace, {NodeId: peer, Path: root}},
			AccessibleMachineIds: grants,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest := filepath.Join(seed.ConvDir("legacy"), "manifest.json")
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}

	var lookups atomic.Int32
	opts.HubRoutes = func() map[string]string {
		lookups.Add(1)
		return map[string]string{selfHub: selfID, peerHub: peer}
	}
	_, rpc, closeRPC := setupTestServer(t, opts)
	defer closeRPC()

	assertLegacyScope := func(c *conversationsv1.ConversationItem, roots ...string) {
		t.Helper()
		mounts := c.GetRemoteWorkspaces()
		if !slices.Equal(c.GetWorkspaceRoots(), roots) || !slices.Equal(c.GetAccessibleMachineIds(), []string{unknownHub}) ||
			len(mounts) != 1 || mounts[0].GetNodeId() != peer || mounts[0].GetPath() != root {
			t.Fatalf("unexpected workspace scope: roots=%v mounts=%v grants=%v", c.GetWorkspaceRoots(), mounts, c.GetAccessibleMachineIds())
		}
	}
	got, err := rpc.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{ConversationId: "legacy"}))
	if err != nil {
		t.Fatal(err)
	}
	assertLegacyScope(got.Msg.GetConversation(), root)
	listed, err := rpc.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.GetItems()) != 2 || lookups.Load() != 2 {
		t.Fatalf("want one fleet lookup per RPC, got %d lookups, %d items", lookups.Load(), len(listed.Msg.GetItems()))
	}
	for _, item := range listed.Msg.GetItems() {
		assertLegacyScope(item, root)
	}
	after, err := os.ReadFile(manifest)
	if err != nil || !slices.Equal(before, after) {
		t.Fatalf("read rewrote the legacy manifest: %v", err)
	}

	removed, err := rpc.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		ConversationId:        "remove-root",
		ReplaceWorkspaceRoots: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	assertLegacyScope(removed.Msg.GetConversation())

	created, err := rpc.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: "new",
		WorkspaceRoots: []string{node.FormatWorkspaceURI(selfHub, root), node.FormatWorkspaceURI(selfHub, readOnly)},
		RemoteWorkspaces: []*commonv1.MachinePath{
			workspace,
			{NodeId: selfHub, Path: readOnly, ReadOnly: true, Label: "archive"},
			{NodeId: unknownHub, Path: root, ReadOnly: true},
		},
		AccessibleMachineIds: grants,
	}))
	if err != nil {
		t.Fatal(err)
	}
	c := created.Msg.GetConversation()
	mounts := c.GetRemoteWorkspaces()
	if !slices.Equal(c.GetWorkspaceRoots(), []string{root}) || !slices.Equal(c.GetAccessibleMachineIds(), []string{unknownHub}) ||
		len(mounts) != 2 || mounts[0].GetNodeId() != selfID || mounts[0].GetPath() != readOnly || !mounts[0].GetReadOnly() || mounts[0].GetLabel() != "archive" ||
		mounts[1].GetNodeId() != unknownHub || !mounts[1].GetReadOnly() {
		t.Fatalf("new session lost workspace scope: %v", c)
	}

	restricted, err := rpc.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId: "restricted",
		WorkspaceRoots: []string{node.FormatWorkspaceURI(peerHub, root), root},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: peer, Path: root, ReadOnly: true},
			{NodeId: selfHub, Path: root, ReadOnly: true},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	view := restricted.Msg.GetConversation()
	if len(view.GetWorkspaceRoots()) != 0 || len(view.GetAccessibleMachineIds()) != 0 || len(view.GetRemoteWorkspaces()) != 2 {
		t.Fatalf("duplicate aliases granted write or full-machine access: %v", view)
	}

	forked, err := rpc.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{SourceConversationId: "legacy"}))
	if err != nil {
		t.Fatal(err)
	}
	assertLegacyScope(forked.Msg.GetConversation(), root)

	cutoff := lookups.Load()
	_, err = rpc.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		WorkspaceRoots: []string{root},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: peer, Path: root},
		},
	}))
	if err != nil || lookups.Load() != cutoff {
		t.Fatalf("ordinary workspace should require no fleet lookup, got %d new lookups: %v", lookups.Load()-cutoff, err)
	}

	updated, err := rpc.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		ConversationId: "new", ReplaceWorkspaceRoots: true, ReplaceRemoteWorkspaces: true, ReplaceAccessibleMachineIds: true,
		RemoteWorkspaces: []*commonv1.MachinePath{
			workspace,
			{NodeId: peerHub, Path: root, Label: "studio"},
			{NodeId: peer, Path: root, ReadOnly: true},
		},
		AccessibleMachineIds: []string{peerHub, selfHub, peer},
	}))
	if err != nil {
		t.Fatal(err)
	}
	c = updated.Msg.GetConversation()
	mounts = c.GetRemoteWorkspaces()
	if !slices.Equal(c.GetWorkspaceRoots(), []string{root}) || !slices.Equal(c.GetAccessibleMachineIds(), []string{peer}) ||
		len(mounts) != 1 || mounts[0].GetNodeId() != peer || !mounts[0].GetReadOnly() || mounts[0].GetLabel() != "studio" {
		t.Fatalf("update lost remote scope: %v", c)
	}

	watchCtx, stopWatching := context.WithCancel(ctx)
	defer stopWatching()
	watch, err := rpc.WatchConversations(watchCtx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if !watch.Receive() {
		t.Fatal(watch.Err())
	}
	sent, err := rpc.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: "legacy", Text: "continue",
	}))
	if err != nil {
		t.Fatal(err)
	}
	assertLegacyScope(sent.Msg.GetConversation(), root)
	deltaResult := make(chan *conversationsv1.WatchConversationsResponse, 1)
	go func() {
		for watch.Receive() {
			if msg := watch.Msg(); msg.GetConversationId() == "legacy" && msg.GetConversation() != nil {
				deltaResult <- msg
				return
			}
		}
	}()
	select {
	case delta := <-deltaResult:
		assertLegacyScope(delta.GetConversation(), root)
	case <-time.After(2 * time.Second):
		t.Fatal("no resolved conversation on watch stream")
	}

	// The write is stable even for a caller with no LoomNet provider.
	opts.HubRoutes = nil
	reopened, err := store.OpenEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reloaded, _, _, err := reopened.GetConversation("remove-root")
	if err != nil {
		t.Fatal(err)
	}
	assertLegacyScope(reloaded)
}
