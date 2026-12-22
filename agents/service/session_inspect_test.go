package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

func TestSessionToolToggleFiltersAndRefuses(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := context.Background()
	sess := fakeLiveSession(h, "c1", false)

	disabled := func(conv string) map[string]bool {
		t.Helper()
		set, err := h.disabledTools(ctx, conv)
		if err != nil {
			t.Fatal(err)
		}
		return set
	}

	res, err := h.SetSessionToolEnabled(ctx, connect.NewRequest(&acphostv1.SetSessionToolEnabledRequest{ConversationId: "c1", ToolName: "vantaloom_exec", Enabled: false}))
	if err != nil || !res.Msg.GetSessionClosed() || !sess.superseded.Load() {
		t.Fatalf("disable = %+v, %v", res, err)
	}
	if !disabled("c1")["vantaloom_exec"] || disabled("c2")["vantaloom_exec"] {
		t.Fatal("disabled set wrong")
	}
	inv := &harnessMCPInvoker{host: h}
	out, err := inv.CallTool(ctx, acp.ToolCallContext{ConversationID: "c1", ToolCallID: "t1"}, "vantaloom_exec", nil)
	if err != nil || !out.IsError {
		t.Fatalf("call to disabled tool = %+v, %v", out, err)
	}
	again, err := h.SetSessionToolEnabled(ctx, connect.NewRequest(&acphostv1.SetSessionToolEnabledRequest{ConversationId: "c1", ToolName: "vantaloom_exec", Enabled: false}))
	if err != nil || again.Msg.GetSessionClosed() {
		t.Fatalf("no-op disable = %+v, %v", again, err)
	}
	if _, err := h.SetSessionToolEnabled(ctx, connect.NewRequest(&acphostv1.SetSessionToolEnabledRequest{ConversationId: "c1", ToolName: "vantaloom_exec", Enabled: true})); err != nil {
		t.Fatal(err)
	}
	if disabled("c1")["vantaloom_exec"] {
		t.Fatal("still disabled")
	}
}

// A session whose agent is not connected lists what its agent would be offered (L2 §1, 未连接): in official
// subscription the user-addable cross-agent tools (G6), only the cross-agent tools for an external agent on a direct
// endpoint (it keeps its own work tools), everything for the Vantaloom agent and for gateway agents.
func TestDisconnectedSessionListsWhatItsAgentWouldGet(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	mountBuiltinAdapter(t, h)
	work := &harnessv1.CapabilityToolDescriptor{Name: "vantaloom_read_file"}
	cross := &harnessv1.CapabilityToolDescriptor{Name: "vantaloom_session_send", CrossAgent: true}
	cases := []struct {
		runtime, track string
		work, cross    bool
	}{
		{"claude-code", "direct", false, true},
		{"codex", "direct", false, true},
		{"antigravity", "direct", false, true},
		{"vantaloom", "direct", true, true},
		{"claude-code", "custom", true, true},
		{"claude-code", "official", false, true},
	}
	for _, c := range cases {
		scope := h.mountScopeOfRecord(context.Background(), &conversationsv1.ConversationItem{Runtime: c.runtime, TrackMode: c.track})
		if scope.offers(work) != c.work || scope.offers(cross) != c.cross {
			t.Fatalf("%s/%s offers work=%v cross=%v", c.runtime, c.track, scope.offers(work), scope.offers(cross))
		}
	}
}

// The switches live in the conversation's own folder: a fork (which copies the folder) carries them, and the old
// host-wide entry of a conversation moves into its folder.
func TestToolSwitchesLiveInTheConversationFolder(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := context.Background()

	if _, err := h.SetSessionToolEnabled(ctx, connect.NewRequest(&acphostv1.SetSessionToolEnabledRequest{ConversationId: "src", ToolName: "vantaloom_grep", Enabled: false})); err != nil {
		t.Fatal(err)
	}
	root := h.sessionFiles.(*fakeSessionFiles).root
	file := filepath.Join(root, "src", "capabilities", toolSwitchesFile)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("switches not in the conversation folder: %v", err)
	}

	// session-files forks the folder (capabilities/ included): the fork starts with the same switches.
	forkFile := filepath.Join(root, "fork", "capabilities", toolSwitchesFile)
	if err := os.MkdirAll(filepath.Dir(forkFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(forkFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if set, err := h.disabledTools(ctx, "fork"); err != nil || !set["vantaloom_grep"] {
		t.Fatalf("fork switches = %v, %v", set, err)
	}

	// An entry of the old host-wide file moves into the folder.
	if _, _, err := h.toolPrefsStore.Update(0, func(persistedToolPrefs) (persistedToolPrefs, error) {
		return persistedToolPrefs{DisabledByConversation: map[string][]string{"old": {"vantaloom_exec"}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if set, err := h.disabledTools(ctx, "old"); err != nil || !set["vantaloom_exec"] {
		t.Fatalf("moved switches = %v, %v", set, err)
	}
	if _, err := os.Stat(filepath.Join(root, "old", "capabilities", toolSwitchesFile)); err != nil {
		t.Fatalf("old entry not written to the folder: %v", err)
	}
	if left, _ := h.toolPrefsStore.Get(); len(left.DisabledByConversation) != 0 {
		t.Fatalf("old file keeps %v", left.DisabledByConversation)
	}
}

// A tool switched off leaves what the agent reports (it lists its tools at session start), but its row stays on the
// 会话数据 page, off, so it can be switched back on.
func TestSwitchedOffToolStaysListedOff(t *testing.T) {
	reported := []*acphostv1.SessionTool{
		{Name: "Read", Source: "native", Enabled: true},
		{Name: "vantaloom_exec", Source: "mcp", Enabled: true, Togglable: true},
	}
	got := withSwitchedOffTools(reported, map[string]bool{"vantaloom_web_fetch": true, "vantaloom_exec": false, "vantaloom_apply_patch": true})
	if len(got) != 4 {
		t.Fatalf("tools = %+v", got)
	}
	for i, want := range []string{"vantaloom_apply_patch", "vantaloom_web_fetch"} {
		tool := got[2+i]
		if tool.GetName() != want || tool.GetEnabled() || !tool.GetTogglable() || tool.GetSource() != "mcp" {
			t.Fatalf("switched-off row %d = %+v", i, tool)
		}
	}
	// A tool already listed is not repeated.
	again := withSwitchedOffTools([]*acphostv1.SessionTool{{Name: "vantaloom_web_fetch", Source: "mcp", Enabled: false, Togglable: true}}, map[string]bool{"vantaloom_web_fetch": true})
	if len(again) != 1 {
		t.Fatalf("repeated row: %+v", again)
	}
}
