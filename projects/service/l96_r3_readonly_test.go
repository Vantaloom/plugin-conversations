package service

import (
	"slices"
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
)

func TestL96R3ReadOnlyMachineMountsDoNotEscalateAccessibleMachineIDs(t *testing.T) {
	rec, err := templateFromProto(&projectsv1.ProjectTemplate{
		// Even when `WorkspaceRoots` ALSO repeats the `machine://` URI before `MachineWorkspaceRoots`,
		// `ReadOnly: true` MUST win and MUST NOT leak `node-ro-corpus` into `AccessibleMachineIDs`!
		WorkspaceRoots: []string{"machine://node-ro-corpus/mnt/corpus"},
		MachineWorkspaceRoots: []*commonv1.MachinePath{
			{NodeId: "node-ro-corpus", Path: "/mnt/corpus", ReadOnly: true},
			{NodeId: "node-rw-worker", Path: "/srv/worker", ReadOnly: false},
		},
	})
	if err != nil {
		t.Fatalf("templateFromProto failed: %v", err)
	}
	if len(rec.MachineWorkspaceRoots) != 2 {
		t.Fatalf("expected 2 machine workspace roots, got %+v", rec.MachineWorkspaceRoots)
	}
	for _, mr := range rec.MachineWorkspaceRoots {
		if mr.NodeID == "node-ro-corpus" && !mr.ReadOnly {
			t.Fatalf("SECURITY [HIGH-2]: WorkspaceRoots machine:// entry stripped ReadOnly:true from MachineWorkspaceRoots: %+v", mr)
		}
	}
	if slices.Contains(rec.AccessibleMachineIDs, "node-ro-corpus") {
		t.Fatalf("SECURITY [HIGH-1]: ReadOnly:true MachinePath escalated node-ro-corpus into AccessibleMachineIDs: %v", rec.AccessibleMachineIDs)
	}
	if !slices.Contains(rec.AccessibleMachineIDs, "node-rw-worker") {
		t.Fatalf("expected writable MachinePath node-rw-worker in AccessibleMachineIDs, got %v", rec.AccessibleMachineIDs)
	}
}
