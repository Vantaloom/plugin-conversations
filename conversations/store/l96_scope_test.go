package store

import (
	"slices"
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// L96 SH-5: accessible_machine_ids, remote_workspaces (canonicalized from machine:// URIs), parent_node_id, and
// artifact source_node_id persist across reopen and update cleanly via replace_accessible_machine_ids / replace_remote_workspaces.
func TestL96MultiMachineScopeAndArtifactSourceNodePersist(t *testing.T) {
	root := t.TempDir()
	eng, err := OpenEngine(Options{RootDir: root, NodeID: "node-home-1"})
	if err != nil {
		t.Fatal(err)
	}
	if eng.NodeID() != "node-home-1" {
		t.Fatalf("engine node id = %q, want node-home-1", eng.NodeID())
	}

	sub := eng.Subscribe("", true)
	defer eng.Unsubscribe(sub)

	localDir := t.TempDir()
	created, err := eng.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId:       "conv-mm-1",
		Title:                "Multi-machine session",
		ParentConversationId: "conv-parent-0",
		ParentNodeId:         "node-origin-0",
		WorkspaceRoots: []string{
			localDir,
			"machine://node-linux-2/workspace/service",
		},
		AccessibleMachineIds: []string{"node-mac-3"},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-mac-3", Path: "/Users/dev/app", ReadOnly: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	delta := <-sub.Chan()
	if delta.GetNodeId() != "node-home-1" || delta.GetHeader().GetNodeId() != "node-home-1" {
		t.Fatalf("watch delta node_id = (%q, %q), want node-home-1", delta.GetNodeId(), delta.GetHeader().GetNodeId())
	}
	matchedHome, _, _, _ := eng.ListConversations(&conversationsv1.ListConversationsRequest{FilterNodeId: "node-home-1"})
	if len(matchedHome) != 1 || matchedHome[0].GetId() != "conv-mm-1" {
		t.Fatalf("FilterNodeId=node-home-1 got %d items, want conv-mm-1", len(matchedHome))
	}
	matchedOther, _, _, _ := eng.ListConversations(&conversationsv1.ListConversationsRequest{FilterNodeId: "node-other"})
	if len(matchedOther) != 0 {
		t.Fatalf("FilterNodeId=node-other got %d items, want 0", len(matchedOther))
	}
	if created.GetParentNodeId() != "node-origin-0" {
		t.Fatalf("parent_node_id = %q, want node-origin-0", created.GetParentNodeId())
	}
	if len(created.GetWorkspaceRoots()) != 1 || created.GetWorkspaceRoots()[0] != localDir {
		t.Fatalf("workspace_roots should contain only local root, got %v", created.GetWorkspaceRoots())
	}
	for _, wantMachine := range []string{"node-mac-3", "node-linux-2"} {
		if !slices.Contains(created.GetAccessibleMachineIds(), wantMachine) {
			t.Fatalf("accessible_machine_ids = %v, missing %q", created.GetAccessibleMachineIds(), wantMachine)
		}
	}
	if len(created.GetRemoteWorkspaces()) != 2 {
		t.Fatalf("remote_workspaces = %+v, want 2 mounts", created.GetRemoteWorkspaces())
	}

	art, err := eng.PutArtifact(&conversationsv1.PutArtifactRequest{
		ConversationId: "conv-mm-1",
		Name:           "remote-report.md",
		Kind:           "report",
		MimeType:       "text/markdown",
		Data:           []byte("# Remote Report\n"),
		RoundId:        "r-1",
		SourcePath:     "machine://node-linux-2/workspace/service/report.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	if art.GetSourceNodeId() != "node-linux-2" || art.GetSourcePath() != "/workspace/service/report.md" {
		t.Fatalf("artifact source = (%q, %q), want (node-linux-2, /workspace/service/report.md)", art.GetSourceNodeId(), art.GetSourcePath())
	}

	// Update remote scope via replace_* flags.
	updated, err := eng.UpdateConversation(&conversationsv1.UpdateConversationRequest{
		ConversationId:              "conv-mm-1",
		ReplaceAccessibleMachineIds: true,
		AccessibleMachineIds:        []string{"node-gpu-9"},
		ReplaceRemoteWorkspaces:     true,
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-gpu-9", Path: "/mnt/data", ReadOnly: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(updated.GetAccessibleMachineIds(), []string{"node-gpu-9"}) {
		t.Fatalf("updated accessible_machine_ids = %v", updated.GetAccessibleMachineIds())
	}

	_ = eng.Close()

	// Reopen and verify persistence on disk.
	reopened, err := OpenEngine(Options{RootDir: root, NodeID: "node-home-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	got, _, arts, err := reopened.GetConversation("conv-mm-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.GetParentNodeId() != "node-origin-0" || !slices.Equal(got.GetAccessibleMachineIds(), []string{"node-gpu-9"}) {
		t.Fatalf("reopened conversation scope lost: parent_node=%q accessible=%v", got.GetParentNodeId(), got.GetAccessibleMachineIds())
	}
	if len(got.GetRemoteWorkspaces()) != 1 || got.GetRemoteWorkspaces()[0].GetPath() != "/mnt/data" {
		t.Fatalf("reopened remote_workspaces lost: %+v", got.GetRemoteWorkspaces())
	}
	if len(arts) != 1 || arts[0].GetSourceNodeId() != "node-linux-2" {
		t.Fatalf("reopened artifact source_node_id lost: %+v", arts)
	}

	// [R6 HIGH-1] ReadOnly:true remote mounts (even if also repeated as `machine://` in WorkspaceRoots) and folder-scoped
	// RemoteWorkspaces entries without explicit AccessibleMachineIds MUST NEVER escalate into AccessibleMachineIds!
	roConv, err := reopened.CreateConversation(&conversationsv1.CreateConversationRequest{
		ConversationId: "conv-ro-only",
		Title:          "Read-Only & Scoped Remote Mounts",
		WorkspaceRoots: []string{"machine://node-ro-corpus/mnt/corpus"},
		RemoteWorkspaces: []*commonv1.MachinePath{
			{NodeId: "node-ro-corpus", Path: "/mnt/corpus", ReadOnly: true},
			{NodeId: "node-scoped-rw", Path: "/srv/sandbox", ReadOnly: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(roConv.GetAccessibleMachineIds()) != 0 {
		t.Fatalf("SECURITY BREACH [R6 HIGH-1]: ReadOnly/folder-scoped RemoteWorkspaces escalated into AccessibleMachineIds: %v", roConv.GetAccessibleMachineIds())
	}
	if len(roConv.GetRemoteWorkspaces()) != 2 {
		t.Fatalf("expected 2 RemoteWorkspaces on conv-ro-only, got %+v", roConv.GetRemoteWorkspaces())
	}
}
