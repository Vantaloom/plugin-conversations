package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
)

// fakeTerminals is the terminal plugin's session list: Close removes a session (stubborn ones stay).
type fakeTerminals struct {
	ptyv1connect.UnimplementedTerminalSessionsServiceHandler
	mu       sync.Mutex
	sessions []*ptyv1.TerminalSessionInfo
	stubborn map[string]bool
	closed   []string
	left     []string
}

func (f *fakeTerminals) UpdateTerminalConversations(_ context.Context, req *connect.Request[ptyv1.UpdateTerminalConversationsRequest]) (*connect.Response[ptyv1.UpdateTerminalConversationsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.GetId() == req.Msg.GetSessionId() {
			f.left = append(f.left, s.GetId())
			s.ConversationIds = slices.DeleteFunc(slices.Clone(s.ConversationIds), func(c string) bool {
				return slices.Contains(req.Msg.GetRemoveConversationIds(), c)
			})
			return connect.NewResponse(&ptyv1.UpdateTerminalConversationsResponse{Session: s}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, nil)
}

func (f *fakeTerminals) ListTerminalSessions(context.Context, *connect.Request[ptyv1.ListTerminalSessionsRequest]) (*connect.Response[ptyv1.ListTerminalSessionsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&ptyv1.ListTerminalSessionsResponse{Sessions: append([]*ptyv1.TerminalSessionInfo(nil), f.sessions...)}), nil
}

func (f *fakeTerminals) CloseTerminalSession(_ context.Context, req *connect.Request[ptyv1.CloseTerminalSessionRequest]) (*connect.Response[ptyv1.CloseTerminalSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := req.Msg.GetSessionId()
	f.closed = append(f.closed, id)
	if f.stubborn[id] {
		return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
	}
	kept := f.sessions[:0]
	for _, s := range f.sessions {
		if s.GetId() != id {
			kept = append(kept, s)
		}
	}
	f.sessions = kept
	return connect.NewResponse(&ptyv1.CloseTerminalSessionResponse{}), nil
}

func serveTerminals(t *testing.T, f *fakeTerminals) ptyv1connect.TerminalSessionsServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	path, h := ptyv1connect.NewTerminalSessionsServiceHandler(f)
	mux.Handle(path, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ptyv1connect.NewTerminalSessionsServiceClient(srv.Client(), srv.URL)
}

// Deleting a conversation closes the terminals opened in it (their shells sit in its folder, which Windows will not
// delete while they run) and leaves other conversations' terminals alone (found by the L51 test: the delete failed
// with "being used by another process").
func TestCloseSessionClosesTheConversationsTerminals(t *testing.T) {
	terms := &fakeTerminals{sessions: []*ptyv1.TerminalSessionInfo{
		{Id: "term-1", ConversationIds: []string{"c"}, AutoName: "pwsh.exe"},
		{Id: "term-2", ConversationIds: []string{"c"}, Name: "dev server"},
		{Id: "term-3", ConversationIds: []string{"other"}},
		{Id: "term-4"},
		{Id: "term-5", ConversationIds: []string{"other", "c"}, Name: "shared"},
	}}
	h := newCloseHandler(&fakeCommands{})
	h.termClient = serveTerminals(t, terms)

	if _, err := closeConv(h, "c"); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	terms.mu.Lock()
	defer terms.mu.Unlock()
	ids := []string{}
	for _, s := range terms.sessions {
		ids = append(ids, s.GetId())
	}
	if !slices.Equal(ids, []string{"term-3", "term-4", "term-5"}) {
		t.Fatalf("left %v, want the other conversation's, the free and the shared terminal", ids)
	}
	// The shared terminal was not ended: it left this conversation and stays the other one's (L62).
	if !slices.Equal(terms.left, []string{"term-5"}) || !slices.Equal(terms.sessions[2].GetConversationIds(), []string{"other"}) {
		t.Fatalf("shared terminal: left %v, owners %v", terms.left, terms.sessions[2].GetConversationIds())
	}
	if slices.Contains(terms.closed, "term-5") {
		t.Fatal("the shared terminal was closed")
	}
}

// A terminal that does not go away fails the close, named, so the folders are not deleted.
func TestCloseSessionNamesTerminalsThatDoNotClose(t *testing.T) {
	prevTimeout, prevPoll := closeTimeout, closePollInterval
	closeTimeout, closePollInterval = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { closeTimeout, closePollInterval = prevTimeout, prevPoll })

	terms := &fakeTerminals{
		sessions: []*ptyv1.TerminalSessionInfo{{Id: "term-9", ConversationIds: []string{"c"}, Name: "watcher"}},
		stubborn: map[string]bool{"term-9": true},
	}
	h := newCloseHandler(&fakeCommands{})
	h.termClient = serveTerminals(t, terms)

	_, err := closeConv(h, "c")
	if err == nil || !strings.Contains(err.Error(), "watcher") {
		t.Fatalf("want a failed close naming the terminal, got %v", err)
	}
}
