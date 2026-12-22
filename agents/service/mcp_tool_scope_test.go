package service

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/sdk/go/acp"
)

// scopeHarness lists one workspace tool and one cross-agent (orchestration) tool.
type scopeHarness struct {
	harnessv1connect.HarnessServiceClient
	called []string
}

func (s *scopeHarness) ListCapabilityTools(context.Context, *connect.Request[harnessv1.ListCapabilityToolsRequest]) (*connect.Response[harnessv1.ListCapabilityToolsResponse], error) {
	return connect.NewResponse(&harnessv1.ListCapabilityToolsResponse{Tools: []*harnessv1.CapabilityToolDescriptor{
		{Name: "vantaloom_read_file", InputSchemaJson: `{"type":"object"}`},
		{Name: "vantaloom_session_send", InputSchemaJson: `{"type":"object"}`, CrossAgent: true},
	}}), nil
}

func (s *scopeHarness) CallCapabilityTool(_ context.Context, req *connect.Request[harnessv1.CallCapabilityToolRequest]) (*connect.Response[harnessv1.CallCapabilityToolResponse], error) {
	s.called = append(s.called, req.Msg.GetToolName())
	return connect.NewResponse(&harnessv1.CallCapabilityToolResponse{ContentText: "ok"}), nil
}

func TestMountScopeOffers(t *testing.T) {
	work := &harnessv1.CapabilityToolDescriptor{Name: "vantaloom_read_file"}
	cross := &harnessv1.CapabilityToolDescriptor{Name: "vantaloom_session_send", CrossAgent: true}
	cases := []struct {
		scope       mountScope
		work, cross bool
	}{
		{mountScope{}, true, true},                      // Vantaloom agent, gateway
		{mountScope{crossAgentOnly: true}, false, true}, // direct endpoint keeps the agent's own work tools
		{mountScope{none: true}, false, false},          // official subscription
		// H2: Codex on a direct endpoint also lists the file tools (handed over only for a model without apply_patch).
		{mountScope{crossAgentOnly: true, extra: map[string]bool{"vantaloom_read_file": true}}, true, true},
	}
	for _, c := range cases {
		if c.scope.offers(work) != c.work || c.scope.offers(cross) != c.cross {
			t.Fatalf("%+v offers work=%v cross=%v", c.scope, c.scope.offers(work), c.scope.offers(cross))
		}
	}
}

func TestMCPMountListsAndCallsOnlyWhatTheScopeOffers(t *testing.T) {
	stub := &scopeHarness{}
	h, err := NewHandler(t.TempDir(), Options{HarnessClient: stub, SessionFiles: testSessionFiles(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	inv := &harnessMCPInvoker{host: h}
	h.setMountScope("srv-direct", mountScope{crossAgentOnly: true})
	h.setMountScope("srv-gateway", mountScope{})
	names := func(serverID string) string {
		specs, err := inv.ListTools(context.Background(), acp.ToolCallContext{ServerID: serverID, ConversationID: "conv-1"})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range specs {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names("srv-direct"); got != "vantaloom_session_send" {
		t.Fatalf("direct endpoint lists %q", got)
	}
	if got := names("srv-gateway"); got != "vantaloom_read_file,vantaloom_session_send" {
		t.Fatalf("gateway lists %q", got)
	}
	if got := names("srv-unknown"); got != "" {
		t.Fatalf("an unbound server lists %q", got)
	}

	res, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv-direct", ConversationID: "conv-1"}, "vantaloom_read_file", nil)
	if err == nil && !res.IsError {
		t.Fatalf("calling a tool the direct endpoint does not offer must be refused: %+v", res)
	}
	if _, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv-direct", ConversationID: "conv-1"}, "vantaloom_session_send", nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(stub.called, ",") != "vantaloom_session_send" {
		t.Fatalf("harness calls %v", stub.called)
	}
	h.dropMountScope("srv-direct")
	if got := names("srv-direct"); got != "" {
		t.Fatalf("after unbind the server lists %q", got)
	}

	// E5: an agent keeping its own read tool on the gateway (Antigravity) gets the rest of the mount, not the twin.
	h.setMountScope("srv-keep", mountScope{omit: omitSet([]string{"vantaloom_read_file"})})
	if got := names("srv-keep"); got != "vantaloom_session_send" {
		t.Fatalf("keep-native gateway lists %q", got)
	}
	if _, err := inv.CallTool(context.Background(), acp.ToolCallContext{ServerID: "srv-keep", ConversationID: "conv-1"}, "vantaloom_read_file", nil); err == nil {
		t.Fatal("calling an omitted tool must be refused")
	}
	if strings.Join(stub.called, ",") != "vantaloom_session_send" {
		t.Fatalf("an omitted tool reached the harness: %v", stub.called)
	}
}

func TestSessionIDIsToldOnceInTheAppendedPrompt(t *testing.T) {
	out := decorateContractWithSessionID("base contract", "conv-123", false)
	if !strings.Contains(out, "[Session] Your Vantaloom session id is conv-123.") || !strings.HasPrefix(out, "base contract") {
		t.Fatalf("decorated: %q", out)
	}
	if again := decorateContractWithSessionID(out, "conv-123", false); again != out {
		t.Fatal("decorating twice must not repeat the line")
	}
	if official := decorateContractWithSessionID("", "conv-123", true); official != "" {
		t.Fatalf("official subscription prompt must stay untouched, got %q", official)
	}
}

// G5 / G6: the official-subscription mount offers what a user could add as an MCP server themselves — orchestration,
// the browser (now cross-agent everywhere) — and not memory, MCP install or Vantaloom's work tools.
func TestOfficialMountScope(t *testing.T) {
	scope := mountScope{official: true}
	tool := func(name string, cross bool) *harnessv1.CapabilityToolDescriptor {
		return &harnessv1.CapabilityToolDescriptor{Name: name, CrossAgent: cross}
	}
	for _, td := range []*harnessv1.CapabilityToolDescriptor{
		tool("vantaloom_session_send", true), tool("vantaloom_browser_open", true), tool("vantaloom_wait", true),
	} {
		if !scope.offers(td) {
			t.Fatalf("official mount should offer %s", td.GetName())
		}
	}
	for _, td := range []*harnessv1.CapabilityToolDescriptor{
		tool("vantaloom_update_memory", true), tool("vantaloom_install_mcp_server", true), tool("vantaloom_exec", false),
	} {
		if scope.offers(td) {
			t.Fatalf("official mount must not offer %s", td.GetName())
		}
	}
	if (mountScope{crossAgentOnly: true}).offers(tool("vantaloom_browser_open", true)) == false {
		t.Fatal("a direct endpoint now has the browser too")
	}
	// H11: the launch plan's extra tools are listed in the official subscription too (the web reader for an agent
	// without one), and only those.
	withReader := mountScope{official: true, extra: omitSet([]string{"vantaloom_web_read"})}
	if !withReader.offers(tool("vantaloom_web_read", false)) || withReader.offers(tool("vantaloom_web_search", false)) {
		t.Fatal("official mount extra tools")
	}
}
