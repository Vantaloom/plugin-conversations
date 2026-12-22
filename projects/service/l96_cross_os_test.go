package service

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
)

// L96 SH-5 & SH-7: project templates accept cross-OS paths (POSIX, Windows, machine:// URIs) without host filepath.IsAbs
// rejecting foreign OS paths, persist machine_workspace_roots & owner_node_id, and emit machine-qualified deep links in SESSIONS.md.
func TestL96CrossOSProjectPathsAndRemoteSessionRosterLinks(t *testing.T) {
	h := newHarness(t)
	h.s.nodeID = "node-win-home"

	createdRes, err := h.s.CreateProject(h.ctx, connect.NewRequest(&projectsv1.CreateProjectRequest{
		Title: "Cross-OS Fleet Project",
		Template: &projectsv1.ProjectTemplate{
			WorkspaceRoots: []string{
				`D:\work\frontend`,
				`/srv/backend-linux`,
				`machine://node-linux-1/opt/worker`,
			},
			MachineWorkspaceRoots: []*commonv1.MachinePath{
				{NodeId: "node-mac-2", Path: "/Users/dev/ios-app", ReadOnly: true},
			},
			AccessibleMachineIds: []string{"node-linux-1", "node-mac-2"},
		},
	}))
	if err != nil {
		t.Fatalf("CreateProject with cross-OS paths failed: %v", err)
	}
	p := createdRes.Msg.GetProject()
	if p.GetOwnerNodeId() != "node-win-home" {
		t.Fatalf("owner_node_id = %q, want node-win-home", p.GetOwnerNodeId())
	}
	tm := p.GetTemplate()
	if len(tm.GetMachineWorkspaceRoots()) != 2 {
		t.Fatalf("machine_workspace_roots = %+v, want 2 mounts (machine:// + explicit)", tm.GetMachineWorkspaceRoots())
	}

	h.join("conv-local-1", "Local UI work", p.GetId(), func(c *conversationsv1.ConversationItem) {
		c.NodeId = "node-win-home"
	})
	h.join("conv-remote-2", "Linux GPU worker", p.GetId(), func(c *conversationsv1.ConversationItem) {
		c.NodeId = "node-linux-1"
	})
	_ = h.turnContext("conv-local-1")

	roster := h.roster("conv-local-1")
	if !strings.Contains(roster, "vantaloom://sessions/conv-local-1") {
		t.Fatalf("local session should have local deep link:\n%s", roster)
	}
	if !strings.Contains(roster, "vantaloom://machines/node-linux-1/sessions/conv-remote-2") {
		t.Fatalf("remote session should have machine-qualified deep link:\n%s", roster)
	}
}
