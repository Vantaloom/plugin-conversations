package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// fakeConversations is the conversation store, in memory: records, folders, and what the plugin asked it to change.
type fakeConversations struct {
	mu      sync.Mutex
	items   map[string]*conversationsv1.ConversationItem
	folders []*conversationsv1.ConversationFolderItem
	updates []*conversationsv1.UpdateConversationRequest
}

func newFakeConversations() *fakeConversations {
	return &fakeConversations{items: map[string]*conversationsv1.ConversationItem{}}
}

func (f *fakeConversations) put(c *conversationsv1.ConversationItem) *conversationsv1.ConversationItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.GetCreatedAtUnixMs() == 0 {
		c.CreatedAtUnixMs = time.Now().UnixMilli() + int64(len(f.items))
	}
	f.items[c.GetId()] = c
	return c.CloneVT()
}

func (f *fakeConversations) get(id string) *conversationsv1.ConversationItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.items[id]; c != nil {
		return c.CloneVT()
	}
	return nil
}

func (f *fakeConversations) drop(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.items, id)
}

func (f *fakeConversations) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	c := f.get(req.Msg.GetConversationId())
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such conversation"))
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{Conversation: c}), nil
}

func (f *fakeConversations) ListConversations(_ context.Context, req *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*conversationsv1.ConversationItem
	for _, c := range f.items {
		if (req.Msg.GetProjectId() == "" || c.GetProjectId() == req.Msg.GetProjectId()) && (req.Msg.GetIncludeArchived() || !c.GetArchived()) {
			all = append(all, c.CloneVT())
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].GetId() < all[j].GetId() })
	// Pages of 2, to exercise the paging.
	start, _ := strconv.Atoi(req.Msg.GetPage().GetCursor())
	end := min(start+2, len(all))
	meta := &commonv1.PageMeta{}
	if end < len(all) {
		meta.NextCursor = strconv.Itoa(end)
	}
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{Items: all[start:end], PageMeta: meta}), nil
}

func (f *fakeConversations) UpdateConversation(_ context.Context, req *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := req.Msg
	f.updates = append(f.updates, m.CloneVT())
	c := f.items[m.GetConversationId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such conversation"))
	}
	if m.ProjectId != nil {
		c.ProjectId = m.GetProjectId()
		if c.ProjectId == "" {
			c.ProjectTitle = ""
		}
	}
	if m.ProjectTitle != nil && c.GetProjectId() != "" {
		c.ProjectTitle = m.GetProjectTitle()
	}
	if m.FolderId != nil {
		c.FolderId = m.GetFolderId()
	}
	if m.Temporary != nil {
		c.Temporary = m.GetTemporary()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{Conversation: c.CloneVT()}), nil
}

func (f *fakeConversations) UpsertFolder(_ context.Context, req *connect.Request[conversationsv1.UpsertFolderRequest]) (*connect.Response[conversationsv1.UpsertFolderResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := req.Msg.GetFolderId()
	if id == "" {
		id = fmt.Sprintf("folder-%d", len(f.folders)+1)
	}
	for _, fo := range f.folders {
		if fo.GetId() == id {
			fo.Name = req.Msg.GetName()
			return connect.NewResponse(&conversationsv1.UpsertFolderResponse{Folder: fo.CloneVT()}), nil
		}
	}
	fo := &conversationsv1.ConversationFolderItem{Id: id, Name: req.Msg.GetName()}
	f.folders = append(f.folders, fo)
	return connect.NewResponse(&conversationsv1.UpsertFolderResponse{Folder: fo.CloneVT()}), nil
}

// fakeSessionFiles gives every conversation a scratchpad under root (created on resolve, like session-files).
type fakeSessionFiles struct {
	root     string
	mu       sync.Mutex
	resolved map[string]int
}

func (f *fakeSessionFiles) scratchpad(id string) string {
	return filepath.Join(f.root, id, "scratchpad")
}

func (f *fakeSessionFiles) ResolveSession(_ context.Context, req *connect.Request[sessionfilesv1.ResolveSessionRequest]) (*connect.Response[sessionfilesv1.ResolveSessionResponse], error) {
	id := req.Msg.GetConversationId()
	dir := f.scratchpad(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f.mu.Lock()
	if f.resolved == nil {
		f.resolved = map[string]int{}
	}
	f.resolved[id]++
	f.mu.Unlock()
	return connect.NewResponse(&sessionfilesv1.ResolveSessionResponse{Paths: &sessionfilesv1.SessionPaths{ConversationId: id, Scratchpad: dir}}), nil
}

type harness struct {
	t     *testing.T
	ctx   context.Context
	data  string
	conv  *fakeConversations
	files *fakeSessionFiles
	s     *Service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, ctx: context.Background(), data: t.TempDir(), conv: newFakeConversations()}
	h.files = &fakeSessionFiles{root: filepath.Join(t.TempDir(), "sessions")}
	h.s = h.open()
	return h
}

func (h *harness) open() *Service {
	h.t.Helper()
	s, err := New(Options{DataDir: h.data, Conversations: h.conv, SessionFiles: h.files})
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *harness) createProject(title string, tmpl *projectsv1.ProjectTemplate) *projectsv1.Project {
	h.t.Helper()
	res, err := h.s.CreateProject(h.ctx, connect.NewRequest(&projectsv1.CreateProjectRequest{Title: title, Template: tmpl}))
	if err != nil {
		h.t.Fatal(err)
	}
	return res.Msg.GetProject()
}

// join creates a conversation in the project and lets the plugin hear of it (the directory stream).
func (h *harness) join(id, title, pid string, mutate ...func(*conversationsv1.ConversationItem)) {
	h.t.Helper()
	c := &conversationsv1.ConversationItem{Id: id, Title: title, ProjectId: pid, RuntimeName: "Claude Code", TrackMode: "custom"}
	for _, m := range mutate {
		m(c)
	}
	h.upsert(h.conv.put(c))
}

func (h *harness) upsert(c *conversationsv1.ConversationItem) {
	h.s.OnDirectoryDelta(h.ctx, &conversationsv1.WatchConversationsResponse{
		Kind: conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_UPSERT, ConversationId: c.GetId(), Conversation: c,
	})
}

func (h *harness) remove(id string) {
	h.conv.drop(id)
	h.s.OnDirectoryDelta(h.ctx, &conversationsv1.WatchConversationsResponse{
		Kind: conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_CONVERSATION_REMOVE, ConversationId: id,
	})
}

func (h *harness) copyDir(id string) string {
	return filepath.Join(h.files.scratchpad(id), copyDirName)
}

func (h *harness) roster(id string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.copyDir(id), "SESSIONS.md"))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// tool calls a shared-folder tool as conversation id; ok = not an error result.
func (h *harness) tool(id, name, args string) (string, bool) {
	h.t.Helper()
	text, err := h.s.runTool(h.ctx, id, name, []byte(args))
	if err != nil {
		return err.Error(), false
	}
	return text, true
}

func (h *harness) turnContext(id string) *acphostv1.ProvideTurnContextResponse {
	h.t.Helper()
	res, err := h.s.TurnContext().ProvideTurnContext(h.ctx, connect.NewRequest(&acphostv1.ProvideTurnContextRequest{ConversationId: id}))
	if err != nil {
		h.t.Fatal(err)
	}
	return res.Msg
}
