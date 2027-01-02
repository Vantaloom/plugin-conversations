package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

// inboxConvStore is a conversations service with just an inbox: GetConversation lists it, TakeQueuedPrompts takes
// from it (and records which ids / kinds each take asked for).
type inboxConvStore struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler

	mu       sync.Mutex
	queued   []*conversationsv1.QueuedPromptItem
	takes    [][]string // per take: the ids asked for, else "kind:<k>" entries
	recorded []bool     // per take: whether it asked to record the taken items in the flow
	removed  []string   // event ids removed from the flow
}

func (s *inboxConvStore) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var q []*conversationsv1.QueuedPromptItem
	for _, it := range s.queued {
		q = append(q, it.CloneVT())
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: &conversationsv1.ConversationItem{Id: req.Msg.GetConversationId(), Runtime: "vantaloom", TrackMode: "custom"},
		Queued:       q,
	}), nil
}

func (s *inboxConvStore) TakeQueuedPrompts(_ context.Context, req *connect.Request[conversationsv1.TakeQueuedPromptsRequest]) (*connect.Response[conversationsv1.TakeQueuedPromptsResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := slices.Clone(req.Msg.GetIds())
	if len(asked) == 0 {
		for _, k := range req.Msg.GetKinds() {
			asked = append(asked, "kind:"+k)
		}
	}
	s.takes = append(s.takes, asked)
	s.recorded = append(s.recorded, req.Msg.GetRecordEvents())
	var taken, rest []*conversationsv1.QueuedPromptItem
	for _, it := range s.queued {
		if slices.Contains(req.Msg.GetIds(), it.GetId()) || (len(req.Msg.GetIds()) == 0 && slices.Contains(req.Msg.GetKinds(), it.GetKind())) {
			taken = append(taken, it)
		} else {
			rest = append(rest, it)
		}
	}
	s.queued = rest
	res := &conversationsv1.TakeQueuedPromptsResponse{Taken: taken, Queued: rest}
	for _, it := range taken {
		res.Events = append(res.Events, &conversationsv1.ConversationEventItem{Id: "ev-" + it.GetId(), RoundId: "round-" + it.GetId(), Kind: "user"})
	}
	return connect.NewResponse(res), nil
}

func (s *inboxConvStore) AppendQueuedPrompt(_ context.Context, req *connect.Request[conversationsv1.AppendQueuedPromptRequest]) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it := req.Msg.GetItem().CloneVT()
	it.Id = fmt.Sprintf("q-added-%d", len(s.queued)+len(s.takes)+1)
	s.queued = append(s.queued, it)
	return connect.NewResponse(&conversationsv1.AppendQueuedPromptResponse{Item: it.CloneVT()}), nil
}

// ListConversations lists one conversation, c1, whose inbox is this store's.
func (s *inboxConvStore) ListConversations(context.Context, *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{Items: []*conversationsv1.ConversationItem{
		{Id: "c1", Runtime: "vantaloom", QueueRevision: 3},
		{Id: "c-untouched", Runtime: "vantaloom"},
	}}), nil
}

func (s *inboxConvStore) RemoveConversationEvent(_ context.Context, req *connect.Request[conversationsv1.RemoveConversationEventRequest]) (*connect.Response[conversationsv1.RemoveConversationEventResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = append(s.removed, req.Msg.GetEventId())
	return connect.NewResponse(&conversationsv1.RemoveConversationEventResponse{}), nil
}

func (s *inboxConvStore) queuedSnapshot() []*conversationsv1.QueuedPromptItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*conversationsv1.QueuedPromptItem
	for _, it := range s.queued {
		out = append(out, it.CloneVT())
	}
	return out
}

func (s *inboxConvStore) UpdateConversation(context.Context, *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{}), nil
}

func (s *inboxConvStore) AppendConversationEvent(context.Context, *connect.Request[conversationsv1.AppendConversationEventRequest]) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{}), nil
}

func (s *inboxConvStore) takeLog() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.takes)
}

func inboxHandler(t *testing.T, store *inboxConvStore) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(store)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	// No session-files service: a turn the inbox starts fails at the scratchpad, after the hand-over was taken —
	// which is the part these tests look at.
	h, err := NewHandler(t.TempDir(), Options{ConvClient: conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestRefreshInboxHandsAnIdleInterjectionOver(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-late", Kind: inboxKindInterjection, Content: "also check the tests"},
		{Id: "q-sched", Kind: inboxKindScheduled, Content: "later, no condition"},
	}}
	h := inboxHandler(t, store)
	if _, err := h.RefreshInbox(context.Background(), connect.NewRequest(&acphostv1.RefreshInboxRequest{ConversationId: "c1"})); err != nil {
		t.Fatal(err)
	}
	takes := store.takeLog()
	if len(takes) == 0 || !slices.Equal(takes[0], []string{"q-late"}) {
		t.Fatalf("an interjection left behind by a finished turn must start the next turn; takes = %v", takes)
	}
	for _, take := range takes {
		if slices.Contains(take, "q-sched") {
			t.Fatalf("a scheduled send without a condition was handed over: %v", takes)
		}
	}
}

// The user sends a message and right after it an interjection: while the user's StartTurn is on its way to
// registering the turn, the interjection must wait for that turn, not start its own.
func TestRefreshInboxWaitsForATurnBeingStarted(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q-quick", Kind: inboxKindInterjection, Content: "and also the README"},
	}}
	h := inboxHandler(t, store)
	_, registered := h.markTurnStarting("c1")
	if !h.conversationBusy("c1") {
		t.Fatal("a turn being started must count as busy")
	}
	if _, err := h.RefreshInbox(context.Background(), connect.NewRequest(&acphostv1.RefreshInboxRequest{ConversationId: "c1"})); err != nil {
		t.Fatal(err)
	}
	if got := store.takeLog(); len(got) != 0 {
		t.Fatalf("handed over while the user's turn was starting: %v", got)
	}
	registered()
	registered() // idempotent
	if h.conversationBusy("c1") {
		t.Fatal("still busy after the turn was registered")
	}
}

func TestInboxHoldsDuringCompactionAndAfterAUserStop(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "q1", Kind: inboxKindInterjection, Content: "while compacting"},
		{Id: "n1", Kind: inboxKindNotice, Content: "Background command exited", SourceLabel: "后台命令 build"},
	}}
	h := inboxHandler(t, store)
	sess := fakeLiveSession(h, "c1", false)
	sess.compacting = true

	if !h.conversationBusy("c1") {
		t.Fatal("a running compaction must count as busy")
	}
	if h.handOverWaiting("c1") {
		t.Fatal("handed over during a compaction")
	}
	if delivery, err := h.dispatchIdleInbox("c1", []string{"n1"}, false); err != nil || delivery != "next_step" {
		t.Fatalf("a wake during a compaction = %q, %v; want next_step (held until it is done)", delivery, err)
	}
	if got := store.takeLog(); len(got) != 0 {
		t.Fatalf("nothing may be taken during a compaction: %v", got)
	}

	sess.mu.Lock()
	sess.compacting = false
	sess.mu.Unlock()
	h.noteUserStop("c1")
	if h.handOverWaiting("c1") || len(store.takeLog()) != 0 {
		t.Fatalf("after a user stop everything waits for the user's next message: %v", store.takeLog())
	}

	h.inbox.mu.Lock()
	delete(h.inbox.interrupted, "c1")
	h.inbox.mu.Unlock()
	h.handOverWaiting("c1")
	takes := store.takeLog()
	if len(takes) == 0 || !slices.Equal(takes[0], []string{"n1", "q1"}) {
		t.Fatalf("once idle again the interjection and the notice start the next turn; takes = %v", takes)
	}
}

func TestRollbackRefusedWhileCompacting(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-cmp", false)
	sess.compacting = true
	_, err := h.RollbackContext(context.Background(), connect.NewRequest(&acphostv1.RollbackContextRequest{ConversationId: "c-cmp", RoundId: "r1", Inclusive: true}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("rollback during a compaction = %v", err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.truncations) != 0 {
		t.Fatalf("truncated during a compaction: %v", rec.truncations)
	}
}

func TestReplayKeepsNoticesTheAgentRead(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c1", [][]relayEv{
		{{"user", "start the build in the background", "", ""}, {"assistant", "started it", "done", ""}},
		// A wake-up: the notice leads the round, the agent answers it.
		{{"system-note", "后台命令 build", "done", `{"source":"background-process","notice":true,"noteKind":"bg-wake"}`},
			{"assistant", "the build passed", "done", ""}},
		// Some other system note (not from the inbox) stays out of the replay.
		{{"user", "thanks", "", ""}, {"system-note", "something else", "done", `{"kind":"fork"}`}, {"assistant", "welcome", "done", ""}},
	})
	store.mu.Lock()
	for _, ev := range store.events["c1"] {
		if ev.GetKind() == "system-note" && strings.Contains(ev.GetPayloadJson(), `"notice":true`) {
			ev.Detail = "Background command b1 `go build` exited with code 0 after 12s."
		}
	}
	store.mu.Unlock()

	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(itemTexts(rounds), " | ")
	want := "user:start the build in the background | assistant:started it | user:<system-reminder> | assistant:the build passed | user:thanks | assistant:welcome"
	if got != want {
		t.Fatalf("replay =\n  %s\nwant\n  %s", got, want)
	}
	notice := rounds[1].GetItems()[0].GetText()
	if !strings.Contains(notice, "后台命令 build:") || !strings.Contains(notice, "exited with code 0") {
		t.Fatalf("notice not worded as the agent read it: %q", notice)
	}
}

func TestInspectSessionListsNoHostToolsWhenNoneWereAttached(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := context.Background()

	direct := fakeLiveSession(h, "c-direct", false)
	direct.sessionNewParams = acp.SessionNewParams{McpServers: []acp.McpServerSpec{}}
	res, err := h.InspectSession(ctx, connect.NewRequest(&acphostv1.InspectSessionRequest{ConversationId: "c-direct"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.GetTools()) != 0 {
		t.Fatalf("an agent the host gave no MCP server lists %d Vantaloom tools", len(res.Msg.GetTools()))
	}

	gateway := fakeLiveSession(h, "c-gateway", false)
	gateway.sessionNewParams = acp.SessionNewParams{McpServers: []acp.McpServerSpec{{Type: "http", Name: "vantaloom"}}}
	res, err = h.InspectSession(ctx, connect.NewRequest(&acphostv1.InspectSessionRequest{ConversationId: "c-gateway"}))
	if err != nil {
		t.Fatal(err)
	}
	stubTools, _ := h.harnessClient.ListCapabilityTools(ctx, connect.NewRequest(&harnessv1.ListCapabilityToolsRequest{}))
	if len(stubTools.Msg.GetTools()) == 0 || len(res.Msg.GetTools()) != len(stubTools.Msg.GetTools()) {
		t.Fatalf("gateway agent lists %d tools, host serves %d", len(res.Msg.GetTools()), len(stubTools.Msg.GetTools()))
	}
}

func TestReplayListsTheAttachmentsOfUserMessages(t *testing.T) {
	store := newFullRelayConvStore()
	h := relayHandler(t, store)
	seedRounds(store, "c1", [][]relayEv{
		{{"user", "what is in [pic_1]?", "", ""}, {"assistant", "a red square", "done", ""}},
	})
	store.mu.Lock()
	store.events["c1"][0].Attachments = []*conversationsv1.ConversationAttachment{{
		Name: "shot.png", MimeType: "image/png", ByteLength: 2048, Label: "pic_1", LocalPath: "D:/data/sessions/c1/scratchpad/downloads/shot.png",
	}}
	store.mu.Unlock()

	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	user := rounds[0].GetItems()[0].GetText()
	if !strings.HasPrefix(user, "what is in [pic_1]?") || !strings.Contains(user, `[pic_1] "shot.png" (2.0 KB) at D:/data/sessions/c1/scratchpad/downloads/shot.png`) {
		t.Fatalf("a rebuilt context must still tell the agent where [pic_1] is: %q", user)
	}
}

// A restart report (hold) lands in the inbox and waits for the agent's next turn: nothing starts by itself after a
// restart (Claude Code likewise tells the model about stopped background tasks with its next turn).
func TestHeldWakeQueuesWithoutStartingATurn(t *testing.T) {
	store := &inboxConvStore{}
	h := inboxHandler(t, store)
	res, err := h.WakeConversation(context.Background(), connect.NewRequest(&acphostv1.WakeConversationRequest{
		ConversationId: "c1", Source: "background-process", SourceLabel: "后台命令随重启停止",
		Text: "The following background tasks were running and are now stopped.", Hold: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetDelivery() != "held" {
		t.Fatalf("delivery = %q, want held", res.Msg.GetDelivery())
	}
	if got := store.takeLog(); len(got) != 0 {
		t.Fatalf("a held note must not be taken by a new turn: %v", got)
	}
	store.mu.Lock()
	n := len(store.queued)
	store.mu.Unlock()
	if n != 1 {
		t.Fatalf("the note must wait in the inbox, queued = %d", n)
	}
}

// A notice arriving at the end of a prompt races with the user's stop.
func TestStoppedTurnCannotHandOffLateMail(t *testing.T) {
	store := &inboxConvStore{queued: []*conversationsv1.QueuedPromptItem{
		{Id: "late-mail", Kind: inboxKindNotice, Source: "session-notice", Content: "finished"},
	}}
	h := inboxHandler(t, store)
	h.noteUserStop("c1")
	if h.afterTurnSettled("c1", nil) || len(store.takeLog()) != 0 || len(store.queuedSnapshot()) != 1 || h.conversationBusy("c1") {
		t.Fatal("late settle consumed a notice or restarted the stopped conversation")
	}
}
