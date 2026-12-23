package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// fakeStore is an in-memory conversation store with just what the tools read.
type fakeStore struct {
	mu       sync.Mutex
	convs    map[string]*conversationsv1.ConversationItem
	queued   map[string][]*conversationsv1.QueuedPromptItem
	rounds   map[string][]*conversationsv1.RoundSummary
	events   map[string][]*conversationsv1.ConversationEventItem // by round id
	blobs    map[string]string                                   // by blob id
	appended []*conversationsv1.AppendQueuedPromptRequest
	forks    []*conversationsv1.ForkConversationRequest
	creates  []*conversationsv1.CreateConversationRequest
	updates  []*conversationsv1.UpdateConversationRequest
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		convs:  map[string]*conversationsv1.ConversationItem{},
		queued: map[string][]*conversationsv1.QueuedPromptItem{},
		rounds: map[string][]*conversationsv1.RoundSummary{},
		events: map[string][]*conversationsv1.ConversationEventItem{},
		blobs:  map[string]string{},
	}
}

func (f *fakeStore) put(c *conversationsv1.ConversationItem) *conversationsv1.ConversationItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.convs[c.GetId()] = c
	return c
}

func (f *fakeStore) get(id string) *conversationsv1.ConversationItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.convs[id]; c != nil {
		return proto.Clone(c).(*conversationsv1.ConversationItem)
	}
	return nil
}

func (f *fakeStore) setState(id string, running, pending bool) *conversationsv1.ConversationItem {
	f.mu.Lock()
	c := f.convs[id]
	c.Running, c.PendingApproval = running, pending
	f.mu.Unlock()
	return f.get(id)
}

func (f *fakeStore) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.convs, id)
}

func (f *fakeStore) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.convs[req.Msg.GetConversationId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: proto.Clone(c).(*conversationsv1.ConversationItem),
		Queued:       f.queued[c.GetId()],
	}), nil
}

func (f *fakeStore) ListConversations(_ context.Context, req *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*conversationsv1.ConversationItem
	for _, c := range f.convs {
		if c.GetArchived() && !req.Msg.GetIncludeArchived() {
			continue
		}
		out = append(out, proto.Clone(c).(*conversationsv1.ConversationItem))
	}
	// newest activity first, like the store
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j].GetUpdatedAtUnixMs() > out[i].GetUpdatedAtUnixMs() {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{Items: out}), nil
}

func (f *fakeStore) GetTimelineIndex(context.Context, *connect.Request[conversationsv1.GetTimelineIndexRequest]) (*connect.Response[conversationsv1.GetTimelineIndexResponse], error) {
	return connect.NewResponse(&conversationsv1.GetTimelineIndexResponse{}), nil
}

// ListRounds mimics the store's paging: backward from the end (cursor = exclusive end index), or around a round id.
func (f *fakeStore) ListRounds(_ context.Context, req *connect.Request[conversationsv1.ListRoundsRequest]) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := f.rounds[req.Msg.GetConversationId()]
	page := req.Msg.GetPage()
	limit := int(page.GetLimit())
	if limit <= 0 {
		limit = 60
	}
	if page.GetDirection() == commonv1.PageDirection_PAGE_DIRECTION_AROUND {
		for _, r := range all {
			if r.GetRoundId() == page.GetAroundId() {
				return connect.NewResponse(&conversationsv1.ListRoundsResponse{Rounds: []*conversationsv1.RoundSummary{r}}), nil
			}
		}
		return nil, connect.NewError(connect.CodeNotFound, errors.New("round not found"))
	}
	end := len(all)
	if c := page.GetCursor(); c != "" {
		var n int
		for _, ch := range c {
			n = n*10 + int(ch-'0')
		}
		end = min(n, len(all))
	}
	start := max(0, end-limit)
	return connect.NewResponse(&conversationsv1.ListRoundsResponse{
		Rounds:   all[start:end],
		PageMeta: &commonv1.PageMeta{HasEarlier: start > 0, PrevCursor: map[bool]string{true: "x"}[start > 0]},
	}), nil
}

func (f *fakeStore) GetRoundEvents(_ context.Context, req *connect.Request[conversationsv1.GetRoundEventsRequest]) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&conversationsv1.GetRoundEventsResponse{Events: f.events[req.Msg.GetRoundId()]}), nil
}

func (f *fakeStore) ReadConversationBlob(_ context.Context, req *connect.Request[conversationsv1.ReadConversationBlobRequest]) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, ok := f.blobs[req.Msg.GetBlobId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("blob not found"))
	}
	total := uint64(len(raw))
	var start uint64
	if req.Msg.AfterOffset != nil {
		start = min(req.Msg.GetAfterOffset(), total)
	}
	maxB := uint64(req.Msg.GetMaxBytes())
	if maxB == 0 {
		maxB = total
	}
	end := min(total, start+maxB)
	slice := raw[start:end]
	return connect.NewResponse(&conversationsv1.ReadConversationBlobResponse{
		Data:        []byte(slice),
		Text:        slice,
		StartOffset: start,
		EndOffset:   end,
		TotalBytes:  total,
		HasEarlier:  start > 0,
		HasMore:     end < total,
		MimeType:    "text/plain; charset=utf-8",
	}), nil
}

func (f *fakeStore) AppendQueuedPrompt(_ context.Context, req *connect.Request[conversationsv1.AppendQueuedPromptRequest]) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appended = append(f.appended, req.Msg)
	return connect.NewResponse(&conversationsv1.AppendQueuedPromptResponse{}), nil
}

// ForkConversation copies the record like the store (title "Fork · …", same agent and folders) and records the request.
func (f *fakeStore) ForkConversation(_ context.Context, req *connect.Request[conversationsv1.ForkConversationRequest]) (*connect.Response[conversationsv1.ForkConversationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := f.convs[req.Msg.GetSourceConversationId()]
	if src == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
	}
	f.forks = append(f.forks, req.Msg)
	c := proto.Clone(src).(*conversationsv1.ConversationItem)
	c.Id = fmt.Sprintf("conv-fork-%d", len(f.forks))
	c.Title = req.Msg.GetNewTitle()
	if c.Title == "" {
		c.Title = "Fork · " + src.GetTitle()
	}
	c.Running, c.PendingApproval, c.Archived = false, false, false
	f.convs[c.Id] = c
	return connect.NewResponse(&conversationsv1.ForkConversationResponse{Conversation: proto.Clone(c).(*conversationsv1.ConversationItem)}), nil
}

func (f *fakeStore) CreateConversation(_ context.Context, req *connect.Request[conversationsv1.CreateConversationRequest]) (*connect.Response[conversationsv1.CreateConversationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, req.Msg)
	m := req.Msg
	c := &conversationsv1.ConversationItem{
		Id: fmt.Sprintf("conv-new-%d", len(f.creates)), Title: m.GetTitle(), Runtime: m.GetRuntime(), RuntimeName: m.GetRuntimeName(),
		TrackMode: m.GetTrackMode(), ConnectionPoolKey: m.GetConnectionPoolKey(), LaunchConfigJson: m.GetLaunchConfigJson(),
		WorkspaceRoots: m.GetWorkspaceRoots(), FolderId: m.GetFolderId(), ActiveModelId: m.GetActiveModelId(), NodeId: "local",
		UpdatedAtUnixMs: time.Now().UnixMilli(),
	}
	if c.Title == "" {
		c.Title = "新对话"
	}
	f.convs[c.Id] = c
	return connect.NewResponse(&conversationsv1.CreateConversationResponse{Conversation: proto.Clone(c).(*conversationsv1.ConversationItem)}), nil
}

// UpdateConversation applies the title / archived / pinned patches the session tools send.
func (f *fakeStore) UpdateConversation(_ context.Context, req *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.convs[req.Msg.GetConversationId()]
	if c == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("conversation not found"))
	}
	f.updates = append(f.updates, req.Msg)
	if req.Msg.Title != nil {
		c.Title = req.Msg.GetTitle()
	}
	if req.Msg.Archived != nil {
		c.Archived = req.Msg.GetArchived()
	}
	if req.Msg.Pinned != nil {
		c.Pinned = req.Msg.GetPinned()
	}
	if req.Msg.GetReplaceWorkspaceRoots() {
		c.WorkspaceRoots = req.Msg.GetWorkspaceRoots()
	}
	if req.Msg.GetReplaceRemoteWorkspaces() {
		c.RemoteWorkspaces = req.Msg.GetRemoteWorkspaces()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{Conversation: proto.Clone(c).(*conversationsv1.ConversationItem)}), nil
}

// fakeWaker records WakeConversation calls and answers with the delivery set per conversation.
type fakeWaker struct {
	mu       sync.Mutex
	calls    []*acphostv1.WakeConversationRequest
	delivery map[string]string
	fail     map[string]error
	notify   chan *acphostv1.WakeConversationRequest
}

func newFakeWaker() *fakeWaker {
	return &fakeWaker{delivery: map[string]string{}, fail: map[string]error{}, notify: make(chan *acphostv1.WakeConversationRequest, 64)}
}

func (w *fakeWaker) WakeConversation(_ context.Context, req *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.fail[req.Msg.GetConversationId()]; err != nil {
		return nil, err
	}
	w.calls = append(w.calls, req.Msg)
	select {
	case w.notify <- req.Msg:
	default:
	}
	d := w.delivery[req.Msg.GetConversationId()]
	if d == "" {
		d = "woke"
	}
	return connect.NewResponse(&acphostv1.WakeConversationResponse{Delivery: d}), nil
}

func (w *fakeWaker) callsTo(conv, source string) []*acphostv1.WakeConversationRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*acphostv1.WakeConversationRequest
	for _, c := range w.calls {
		if c.GetConversationId() == conv && c.GetSource() == source {
			out = append(out, c)
		}
	}
	return out
}

func session(id, title string) *conversationsv1.ConversationItem {
	return &conversationsv1.ConversationItem{Id: id, Title: title, Runtime: "claude-code", RuntimeName: "Claude Code", NodeId: "local", TrackMode: "direct", UpdatedAtUnixMs: time.Now().UnixMilli()}
}

type fixture struct {
	h     *Handler
	store *fakeStore
	waker *fakeWaker
}

func newFixture(t *testing.T, dataDir string) *fixture {
	t.Helper()
	store, waker := newFakeStore(), newFakeWaker()
	h, err := NewHandler(store, waker, dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.settle.confirmDelay = 5 * time.Millisecond
	return &fixture{h: h, store: store, waker: waker}
}

// call invokes a tool as session caller; it returns the text and whether it is an error.
func (f *fixture) call(t *testing.T, caller, tool, args string) (string, bool) {
	t.Helper()
	res, err := f.h.InvokeCapabilityTool(context.Background(), connect.NewRequest(&harnessv1.InvokeCapabilityToolRequest{
		ConversationId: caller, ToolName: tool, ArgumentsJson: args,
	}))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res.Msg.GetContentText(), res.Msg.GetIsError()
}

// nextNotice waits for a session-notice wake of conv.
func (f *fixture) nextNotice(t *testing.T, conv string) *acphostv1.WakeConversationRequest {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case c := <-f.waker.notify:
			if c.GetConversationId() == conv && c.GetSource() == sourceSessionNotice {
				return c
			}
		case <-deadline:
			t.Fatalf("no settle notice for %s", conv)
			return nil
		}
	}
}

func (f *fixture) noNotice(t *testing.T, conv string, within time.Duration) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case c := <-f.waker.notify:
			if c.GetConversationId() == conv && c.GetSource() == sourceSessionNotice {
				t.Fatalf("unexpected notice for %s: %s", conv, c.GetText())
			}
		case <-deadline:
			return
		}
	}
}
