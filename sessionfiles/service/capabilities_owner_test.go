package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

type parentsConvStore struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	parents map[string]string
}

func (p parentsConvStore) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	id := req.Msg.GetConversationId()
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: &conversationsv1.ConversationItem{Id: id, ParentConversationId: p.parents[id]},
	}), nil
}

// G8: a sub-agent (and its own sub-agent) resolves capabilities/ to the top conversation's, live; its scratchpad stays
// its own; a top conversation keeps its own capabilities/.
func TestSubagentUsesItsCallersCapabilities(t *testing.T) {
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(parentsConvStore{parents: map[string]string{
		"c-child": "c-top", "c-grandchild": "c-child",
	}})
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, err := NewStore(t.TempDir(), conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(id string) *sessionfilesv1.SessionPaths {
		t.Helper()
		res, err := s.ResolveSession(context.Background(), connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{ConversationId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetPaths()
	}
	top, child, grand := resolve("c-top"), resolve("c-child"), resolve("c-grandchild")
	if child.GetCapabilities() != top.GetCapabilities() || grand.GetCapabilities() != top.GetCapabilities() {
		t.Fatalf("capabilities: top=%s child=%s grand=%s", top.GetCapabilities(), child.GetCapabilities(), grand.GetCapabilities())
	}
	if child.GetScratchpad() == top.GetScratchpad() {
		t.Fatal("a sub-agent keeps its own scratchpad")
	}
}
