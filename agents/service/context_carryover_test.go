package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

// forkTreeConvs serves GetConversation from a fixed set of headers.
type forkTreeConvs struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	byID map[string]*conversationsv1.ConversationItem
}

func (f *forkTreeConvs) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	c, ok := f.byID[req.Msg.GetConversationId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{Conversation: c}), nil
}

func newCarryoverHost(t *testing.T, convs map[string]*conversationsv1.ConversationItem) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(&forkTreeConvs{byID: convs})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h, err := NewHandler(t.TempDir(), Options{
		SessionFiles: testSessionFiles(t),
		ConvClient:   conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func forkOf(id, source string) *conversationsv1.ConversationItem {
	c := &conversationsv1.ConversationItem{Id: id}
	if source != "" {
		c.ForkSpecJson = `{"sourceConversationId":"` + source + `"}`
	}
	return c
}

func TestContextCarryoverListsTheSourceAgentsFiles(t *testing.T) {
	h := newCarryoverHost(t, map[string]*conversationsv1.ConversationItem{
		"src":  forkOf("src", ""),
		"fork": forkOf("fork", "src"),
	})
	h.rememberContextSources("src", "claude-code", []*acphostv1.AgentContextSource{
		{Kind: "memory", Scope: "auto", Path: `C:\u\.claude\projects\p\memory\MEMORY.md`},
		{Kind: "instructions", Scope: "project", Path: `D:\repo\CLAUDE.md`},
		{Kind: "instructions", Scope: "project"}, // no path: nothing to point at
	})
	ctx := context.Background()
	gw := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY

	round, err := h.contextCarryoverRound(ctx, "fork", "codex", gw)
	if err != nil || round == nil || len(round.GetItems()) != 1 || round.GetItems()[0].GetKind() != "user" {
		t.Fatalf("round = %+v, %v", round, err)
	}
	text := round.GetItems()[0].GetText()
	ci := strings.Index(text, `D:\repo\CLAUDE.md`)
	mi := strings.Index(text, `MEMORY.md`)
	if !strings.Contains(text, "claude-code") || ci < 0 || mi < 0 || ci > mi {
		t.Fatalf("note (instructions first, then memory):\n%s", text)
	}

	if r, _ := h.contextCarryoverRound(ctx, "fork", "claude-code", gw); r != nil {
		t.Fatal("same agent: nothing to carry")
	}
	if r, _ := h.contextCarryoverRound(ctx, "fork", "codex", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION); r != nil {
		t.Fatal("official subscription: history goes in untouched")
	}
	if r, _ := h.contextCarryoverRound(ctx, "src", "codex", gw); r != nil {
		t.Fatal("not a fork: nothing to carry")
	}
}

func TestContextCarryoverWalksForkAncestry(t *testing.T) {
	h := newCarryoverHost(t, map[string]*conversationsv1.ConversationItem{
		"a": forkOf("a", ""),
		"b": forkOf("b", "a"),
		"c": forkOf("c", "b"),
	})
	h.rememberContextSources("a", "claude-code", []*acphostv1.AgentContextSource{{Kind: "instructions", Path: `D:\repo\CLAUDE.md`}})
	h.rememberContextSources("b", "codex", []*acphostv1.AgentContextSource{{Kind: "instructions", Path: `D:\repo\AGENTS.md`}})

	round, err := h.contextCarryoverRound(context.Background(), "c", "antigravity", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT)
	if err != nil || round == nil {
		t.Fatalf("round = %v, %v", round, err)
	}
	text := round.GetItems()[0].GetText()
	if !strings.Contains(text, "CLAUDE.md") || !strings.Contains(text, "AGENTS.md") || !strings.Contains(text, "codex, claude-code") {
		t.Fatalf("note:\n%s", text)
	}
	// Forked back onto Codex: Codex's own files are not news, Claude Code's are.
	back, _ := h.contextCarryoverRound(context.Background(), "c", "codex", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY)
	if back == nil || strings.Contains(back.GetItems()[0].GetText(), "AGENTS.md") {
		t.Fatalf("back onto codex: %v", back)
	}
}

func TestInspectContextListKeepsUnknownApart(t *testing.T) {
	if got := contextListFromReport(nil); got.GetKnown() || len(got.GetItems()) != 0 {
		t.Fatalf("unreported = %+v", got)
	}
	got := contextListFromReport(&acp.InspectContextList{Items: []acp.InspectContextItem{}})
	if !got.GetKnown() || len(got.GetItems()) != 0 {
		t.Fatalf("reported none = %+v", got)
	}
}
