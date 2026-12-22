package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// importFixture: a host with one fake adapter ("fakeagent") whose single external session has a user round with a
// thought, a tool call and a reply, and a second round that opens with a notice; plus a derived agent of it.
type importFixture struct {
	host      *Handler
	store     *fullRelayConvStore
	cwd       string
	imports   atomic.Int32
	lastOv    atomic.Pointer[acphostv1.RuntimeOverrideConfig]
	listErr   atomic.Pointer[error]
	importErr atomic.Pointer[error]
}

const fakeSessionID = "ext-0001"

func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	f := &importFixture{store: newFullRelayConvStore(), cwd: t.TempDir()}
	spec := adapterkit.Spec{
		PluginID:              "builtin.acp-fakeagent",
		RuntimeID:             "fakeagent",
		DisplayName:           "Fake",
		GovernanceTier:        acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_L1_STRIPPABLE,
		SupportsSessionImport: true,
		ResolveExecutable: func(_ []string, _ *acphostv1.RuntimeOverrideConfig) (string, bool) {
			return os.Args[0], true
		},
		ListExternalSessions: func(_ context.Context, req *acphostv1.AcpAdapterServiceListExternalSessionsRequest) (*acphostv1.AcpAdapterServiceListExternalSessionsResponse, error) {
			f.lastOv.Store(req.GetUserOverride())
			if p := f.listErr.Load(); p != nil {
				return nil, *p
			}
			return &acphostv1.AcpAdapterServiceListExternalSessionsResponse{
				Total:     2,
				StoreDirs: []string{"/store"},
				Sessions: []*acphostv1.ExternalSessionSummary{
					{SessionId: fakeSessionID, RuntimeId: "fakeagent", Title: "Fix it", Cwd: f.cwd, SourcePath: "/store/a.jsonl", UpdatedAtUnixMs: 2},
					{SessionId: "ext-0002", RuntimeId: "fakeagent", Title: "Gone folder", Cwd: filepath.Join(f.cwd, "deleted"), SourcePath: "/store/b.jsonl", UpdatedAtUnixMs: 1},
				},
			}, nil
		},
		ImportExternalSession: func(_ context.Context, req *acphostv1.AcpAdapterServiceImportExternalSessionRequest) (*acphostv1.AcpAdapterServiceImportExternalSessionResponse, error) {
			f.imports.Add(1)
			f.lastOv.Store(req.GetUserOverride())
			if p := f.importErr.Load(); p != nil {
				return nil, *p
			}
			cwd := f.cwd
			if req.GetSessionId() == "ext-0002" {
				cwd = filepath.Join(f.cwd, "deleted")
			}
			return &acphostv1.AcpAdapterServiceImportExternalSessionResponse{
				Title: "Fix it",
				Cwd:   cwd,
				Rounds: []*acphostv1.CanonicalRound{
					{
						RoundId: "r1", StartedAtUnixMs: 1_700_000_000_000, SourceRuntimeId: "fakeagent",
						Items: []*acphostv1.CanonicalTurnItem{
							{Kind: "user", Text: "fix the bug", AtUnixMs: 1_700_000_000_000},
							{Kind: "thought", Text: "look first", AtUnixMs: 1_700_000_001_000},
							{Kind: "tool", CallId: "c1", ToolName: "Read", AcpKind: "read", ArgumentsJson: `{"file_path":"main.go"}`, OutputText: "package main", DurationMs: 500, AtUnixMs: 1_700_000_002_000},
							{Kind: "notice", Label: "命令", Text: "Ran `ls`", AtUnixMs: 1_700_000_002_500},
							{Kind: "assistant", Text: "fixed", AtUnixMs: 1_700_000_003_000},
						},
					},
					{
						RoundId: "r2", StartedAtUnixMs: 1_700_000_100_000,
						Items: []*acphostv1.CanonicalTurnItem{
							{Kind: "notice", Label: "任务通知", Text: "task b1 completed", AtUnixMs: 1_700_000_100_000},
							{Kind: "assistant", Text: "noted"},
						},
					},
				},
			}, nil
		},
	}
	adapterSrv := httptest.NewServer(func() http.Handler {
		_, h := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(spec))
		return h
	}())
	t.Cleanup(adapterSrv.Close)
	mux := http.NewServeMux()
	path, handler := conversationsv1connect.NewConversationsServiceHandler(f.store)
	mux.Handle(path, handler)
	convSrv := httptest.NewServer(mux)
	t.Cleanup(convSrv.Close)
	host, err := NewHandler(t.TempDir(), Options{
		SessionFiles: testSessionFiles(t),
		ConvClient:   conversationsv1connect.NewConversationsServiceClient(convSrv.Client(), convSrv.URL),
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"fakeagent": acp_hostv1connect.NewAcpAdapterServiceClient(adapterSrv.Client(), adapterSrv.URL),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	if _, _, err := host.overridesStore.Update(0, func(cur persistedOverridesState) (persistedOverridesState, error) {
		next := persistedOverridesState{Overrides: map[string]persistedRuntimeOverride{}}
		for k, v := range cur.Overrides {
			next.Overrides[k] = v
		}
		next.Overrides["fakeagent--mine"] = persistedRuntimeOverride{
			RuntimeID: "fakeagent--mine", BaseRuntimeID: "fakeagent", DisplayName: "Mine",
			ExtraEnv:        map[string]string{"FAKE_STORE": "/agent/store"},
			SessionStoreDir: "/chosen/store",
		}
		return next, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.host = host
	return f
}

func (f *importFixture) importReq(sessionID string) *connect.Request[acphostv1.ImportExternalSessionRequest] {
	return connect.NewRequest(&acphostv1.ImportExternalSessionRequest{
		RuntimeId:                "fakeagent--mine",
		ExternalSessionId:        sessionID,
		SourcePath:               "/store/" + sessionID + ".jsonl",
		RuntimeName:              "Mine",
		TrackMode:                "official",
		ConnectionPoolKey:        "official:fakeagent--mine",
		LaunchConfigJson:         `{"version":1}`,
		AllowedModelsInitialized: false,
	})
}

func (f *importFixture) conversationCount() int {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	return len(f.store.convs)
}

func TestImportCreatesTheConversationTheWorkbenchAskedFor(t *testing.T) {
	f := newImportFixture(t)
	ctx := agentTestContext(t)
	started := time.Now().UnixMilli()
	res, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetAlreadyImported() || !res.Msg.GetCwdBound() || res.Msg.GetImportedRounds() != 2 || res.Msg.GetImportedEvents() != 7 {
		t.Fatalf("response %+v", res.Msg)
	}
	if ov := f.lastOv.Load(); ov == nil || ov.GetExtraEnv()["FAKE_STORE"] != "/agent/store" || ov.GetSessionStoreDir() != "/chosen/store" {
		t.Fatalf("the adapter reads the agent's own store (L54: the folder chosen for it): %+v", ov)
	}
	convID := res.Msg.GetConversationId()
	f.store.mu.Lock()
	conv := f.store.convs[convID]
	events := f.store.events[convID]
	rounds := f.store.rounds[convID]
	f.store.mu.Unlock()
	if conv.GetRuntime() != "fakeagent--mine" || conv.GetRuntimeName() != "Mine" || conv.GetTrackMode() != "official" ||
		conv.GetLaunchConfigJson() != `{"version":1}` || conv.GetTitle() != "Fix it" ||
		len(conv.GetWorkspaceRoots()) != 1 || conv.GetWorkspaceRoots()[0] != filepath.Clean(f.cwd) {
		t.Fatalf("conversation %+v", conv)
	}
	if len(rounds) != 2 {
		t.Fatalf("rounds %d", len(rounds))
	}
	if !conv.GetUnread() || conv.GetUpdatedAtUnixMs() < started {
		t.Fatalf("L54: an imported conversation is unread and dated now (top of the list): unread=%v updated=%d", conv.GetUnread(), conv.GetUpdatedAtUnixMs())
	}
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.GetKind())
		if ev.GetCreatedAtUnixMs() < 1_700_000_000_000 || ev.GetCreatedAtUnixMs() > 1_700_000_200_000 {
			t.Fatalf("event %s lost its original time: %d", ev.GetId(), ev.GetCreatedAtUnixMs())
		}
	}
	if strings.Join(kinds, ",") != "user,thought,read,system-note,assistant,system-note,assistant" {
		t.Fatalf("events %v", kinds)
	}
	for _, idx := range []int{4, 6} {
		if events[idx].GetDetail() != "" || events[idx].GetDetailBlob() != nil {
			t.Fatalf("L90: imported assistant event %d must not double-write detail: title=%q detail=%q", idx, events[idx].GetTitle(), events[idx].GetDetail())
		}
	}
	notice := events[3]
	if notice.GetTitle() != "命令" || notice.GetWakeAnchor() || !strings.Contains(notice.GetPayloadJson(), `"notice":true`) {
		t.Fatalf("in-round notice %+v", notice)
	}
	wake := events[5]
	if !wake.GetWakeAnchor() || wake.GetRoundId() != rounds[1].GetRoundId() || wake.GetTitle() != "任务通知" {
		t.Fatalf("a round opened by a notice: %+v", wake)
	}
	if events[6].GetCreatedAtUnixMs() != 1_700_000_100_000 {
		t.Fatalf("an item without a time takes the one before it: %d", events[6].GetCreatedAtUnixMs())
	}

	// The relay reads it back like any conversation: notices as user-side notices, the tool with its result.
	canon, _, _, err := f.host.loadCanonicalRounds(ctx, convID, "")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(itemTexts(canon), " | ")
	for _, want := range []string{"user:fix the bug", "tool:", "user:<system-reminder>", "assistant:fixed", "assistant:noted"} {
		if !strings.Contains(got, want) {
			t.Fatalf("relayed history %q lacks %q", got, want)
		}
	}
}

func TestImportTwiceOpensTheSameConversation(t *testing.T) {
	f := newImportFixture(t)
	ctx := agentTestContext(t)
	first, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if !again.Msg.GetAlreadyImported() || again.Msg.GetConversationId() != first.Msg.GetConversationId() || f.imports.Load() != 1 || f.conversationCount() != 1 {
		t.Fatalf("second import: %+v (adapter reads %d, conversations %d)", again.Msg, f.imports.Load(), f.conversationCount())
	}
	list, err := f.host.ListExternalSessions(ctx, connect.NewRequest(&acphostv1.ListExternalSessionsRequest{RuntimeId: "fakeagent--mine", Limit: 10}))
	if err != nil {
		t.Fatal(err)
	}
	rows := list.Msg.GetSessions()
	if list.Msg.GetTotal() != 2 || list.Msg.GetStoreDirs()[0] != "/store" || rows[0].GetImportedConversationId() != first.Msg.GetConversationId() || rows[0].GetCwdMissing() {
		t.Fatalf("list row 1 %+v", rows[0])
	}
	if rows[1].GetImportedConversationId() != "" || !rows[1].GetCwdMissing() {
		t.Fatalf("list row 2 %+v", rows[1])
	}

	// The user deleted the conversation: the session can be imported again.
	if _, err := f.store.DeleteConversation(ctx, connect.NewRequest(&conversationsv1.DeleteConversationRequest{ConversationId: first.Msg.GetConversationId()})); err != nil {
		t.Fatal(err)
	}
	third, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if third.Msg.GetAlreadyImported() || third.Msg.GetConversationId() == first.Msg.GetConversationId() || f.conversationCount() != 1 {
		t.Fatalf("re-import after delete: %+v", third.Msg)
	}
}

func TestImportFailureLeavesNothingBehind(t *testing.T) {
	f := newImportFixture(t)
	ctx := agentTestContext(t)
	f.store.mu.Lock()
	f.store.failAppendAfter = 4
	f.store.mu.Unlock()
	if _, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID)); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("a write failure is reported: %v", err)
	}
	if f.conversationCount() != 0 {
		t.Fatal("the half-written conversation must be deleted")
	}
	if _, ok := f.host.importRecord(importKey("fakeagent", fakeSessionID, "")); ok {
		t.Fatal("the ledger must not keep a failed import")
	}

	parseErr := errors.New("line 3: not a session")
	f.importErr.Store(&parseErr)
	if _, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID)); err == nil || !strings.Contains(err.Error(), "not a session") {
		t.Fatalf("a parse failure is reported: %v", err)
	}
	if f.conversationCount() != 0 {
		t.Fatal("nothing is created when the session cannot be read")
	}
	f.importErr.Store(nil)

	// A host that died mid-import left a conversation and an "importing" record: the next import removes it first.
	leftover, err := f.store.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{Title: "half"}))
	if err != nil {
		t.Fatal(err)
	}
	key := importKey("fakeagent", fakeSessionID, "")
	if err := f.host.putImportRecord(key, &importedSessionRecord{ConversationID: leftover.Msg.GetConversation().GetId()}); err != nil {
		t.Fatal(err)
	}
	res, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
	if err != nil {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	_, leftoverStays := f.store.convs[leftover.Msg.GetConversation().GetId()]
	f.store.mu.Unlock()
	if leftoverStays || res.Msg.GetAlreadyImported() || f.conversationCount() != 1 {
		t.Fatalf("leftover kept=%v response %+v", leftoverStays, res.Msg)
	}
}

func TestImportUndoneWhenItCannotBeMarkedUnread(t *testing.T) {
	f := newImportFixture(t)
	f.store.mu.Lock()
	f.store.failUnread = true
	f.store.mu.Unlock()
	if _, err := f.host.ImportExternalSession(agentTestContext(t), f.importReq(fakeSessionID)); err == nil || !strings.Contains(err.Error(), "unread") {
		t.Fatalf("the failure is reported: %v", err)
	}
	if f.conversationCount() != 0 {
		t.Fatal("the conversation is removed again")
	}
	if _, ok := f.host.importRecord(importKey("fakeagent", fakeSessionID, "")); ok {
		t.Fatal("the ledger must not keep it")
	}
}

func TestConcurrentImportsOfOneSessionMakeOneConversation(t *testing.T) {
	f := newImportFixture(t)
	ctx := agentTestContext(t)
	var wg sync.WaitGroup
	ids := make([]string, 4)
	errs := make([]error, 4)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := f.host.ImportExternalSession(ctx, f.importReq(fakeSessionID))
			errs[i] = err
			if err == nil {
				ids[i] = res.Msg.GetConversationId()
			}
		}()
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("import %d: %s %v (first %s)", i, ids[i], errs[i], ids[0])
		}
	}
	if f.conversationCount() != 1 || f.imports.Load() != 1 {
		t.Fatalf("conversations %d, adapter reads %d", f.conversationCount(), f.imports.Load())
	}
}

func TestImportWithAMissingFolderDoesNotBindIt(t *testing.T) {
	f := newImportFixture(t)
	res, err := f.host.ImportExternalSession(agentTestContext(t), f.importReq("ext-0002"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetCwdBound() || res.Msg.GetCwd() == "" {
		t.Fatalf("response %+v", res.Msg)
	}
	f.store.mu.Lock()
	roots := f.store.convs[res.Msg.GetConversationId()].GetWorkspaceRoots()
	f.store.mu.Unlock()
	if len(roots) != 0 {
		t.Fatalf("roots %v", roots)
	}
}

func TestListReportsTheAdaptersError(t *testing.T) {
	f := newImportFixture(t)
	listErr := errors.New("permission denied: /store")
	f.listErr.Store(&listErr)
	_, err := f.host.ListExternalSessions(agentTestContext(t), connect.NewRequest(&acphostv1.ListExternalSessionsRequest{RuntimeId: "fakeagent--mine"}))
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("an unreadable store is an error, not an empty list: %v", err)
	}
	_, err = f.host.ListExternalSessions(agentTestContext(t), connect.NewRequest(&acphostv1.ListExternalSessionsRequest{RuntimeId: "nosuchagent"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("an inactive adapter: %v", err)
	}
}

func TestImportLastNRoundsBoundariesAndSafeReimport(t *testing.T) {
	f := newImportFixture(t)
	ctx := agentTestContext(t)

	// 1. Explicit 0 or negative last_n_rounds is rejected with CodeInvalidArgument.
	for _, bad := range []int32{0, -1, -50} {
		req := f.importReq(fakeSessionID)
		v := bad
		req.Msg.LastNRounds = &v
		_, err := f.host.ImportExternalSession(ctx, req)
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("last_n_rounds=%d expected InvalidArgument, got %v", bad, err)
		}
	}
	if f.conversationCount() != 0 {
		t.Fatalf("rejected import must not create conversations: %d", f.conversationCount())
	}

	// 2. Partial import: N=1 on a 2-round session keeps only round 2 + opening range banner.
	one := int32(1)
	partReq := f.importReq(fakeSessionID)
	partReq.Msg.LastNRounds = &one
	partRes, err := f.host.ImportExternalSession(ctx, partReq)
	if err != nil {
		t.Fatal(err)
	}
	if !partRes.Msg.GetPartialImport() || partRes.Msg.GetImportedRounds() != 1 || partRes.Msg.GetTotalSourceRounds() != 2 {
		t.Fatalf("partial import response: %+v", partRes.Msg)
	}
	partConvID := partRes.Msg.GetConversationId()
	f.store.mu.Lock()
	partEvents := append([]*conversationsv1.ConversationEventItem(nil), f.store.events[partConvID]...)
	f.store.mu.Unlock()
	if len(partEvents) != 3 || partEvents[0].GetKind() != "system-note" || !strings.Contains(partEvents[0].GetTitle(), "源会话共 2 轮，本次导入了第 2–2 轮") {
		t.Fatalf("expected opening range note + round 2 events, got %+v", partEvents)
	}
	// Opening range banner has notice=false so relay trajectory never feeds it as a user reminder.
	canon, _, _, err := f.host.loadCanonicalRounds(ctx, partConvID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(canon) != 1 || strings.Contains(strings.Join(itemTexts(canon), "|"), "源会话共") {
		t.Fatalf("opening range note must not enter model trajectory: %+v", canon)
	}

	// ListExternalSessions projects partial import state from ledger.
	listRes, err := f.host.ListExternalSessions(ctx, connect.NewRequest(&acphostv1.ListExternalSessionsRequest{RuntimeId: "fakeagent--mine", Limit: 10}))
	if err != nil {
		t.Fatal(err)
	}
	row0 := listRes.Msg.GetSessions()[0]
	if row0.GetImportedConversationId() != partConvID || !row0.GetPartialImport() || row0.GetImportedRounds() != 1 || row0.GetTotalSourceRounds() != 2 {
		t.Fatalf("list summary partial metadata: %+v", row0)
	}

	// 3. Re-import wider range (N >= total, e.g. N=5) when no post-import turns were sent: replaces untouched partial conversation.
	five := int32(5)
	expandReq := f.importReq(fakeSessionID)
	expandReq.Msg.LastNRounds = &five
	expandReq.Msg.Reimport = true
	expandRes, err := f.host.ImportExternalSession(ctx, expandReq)
	if err != nil {
		t.Fatal(err)
	}
	if expandRes.Msg.GetPartialImport() || expandRes.Msg.GetImportedRounds() != 2 || expandRes.Msg.GetTotalSourceRounds() != 2 || expandRes.Msg.GetPreviousConversationPreserved() {
		t.Fatalf("expanded full import response: %+v", expandRes.Msg)
	}
	if f.conversationCount() != 1 {
		t.Fatalf("untouched partial conversation should be replaced cleanly, count=%d", f.conversationCount())
	}

	// 4. Re-import when the user already added a new turn after partial import: preserves the user's active conversation!
	if _, err := f.store.DeleteConversation(ctx, connect.NewRequest(&conversationsv1.DeleteConversationRequest{ConversationId: expandRes.Msg.GetConversationId()})); err != nil {
		t.Fatal(err)
	}
	partRes2, err := f.host.ImportExternalSession(ctx, partReq)
	if err != nil {
		t.Fatal(err)
	}
	activeConvID := partRes2.Msg.GetConversationId()
	if _, err := f.store.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: activeConvID,
		Event: &conversationsv1.ConversationEventItem{
			Id:      "round-live-user-1",
			RoundId: "round-live-user-1",
			Kind:    "user",
			Title:   "my new post-import question",
		},
	})); err != nil {
		t.Fatal(err)
	}
	preserveReq := f.importReq(fakeSessionID)
	preserveReq.Msg.Reimport = true
	preserveRes, err := f.host.ImportExternalSession(ctx, preserveReq)
	if err != nil {
		t.Fatal(err)
	}
	if !preserveRes.Msg.GetPreviousConversationPreserved() || preserveRes.Msg.GetPreviousConversationId() != activeConvID || preserveRes.Msg.GetConversationId() == activeConvID {
		t.Fatalf("expected active conversation preserved and new full conversation created: %+v", preserveRes.Msg)
	}
	if f.conversationCount() != 2 {
		t.Fatalf("both preserved active conversation and newly imported full conversation must exist: %d", f.conversationCount())
	}
}
