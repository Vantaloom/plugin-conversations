package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// ── Full Round + Blob In-Memory ConversationsService for Relay Orchestration Tests ──

type fullRelayConvStore struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler

	mu     sync.Mutex
	seq    uint64
	bSeq   uint64
	convs  map[string]*conversationsv1.ConversationItem
	rounds map[string][]*conversationsv1.RoundSummary
	events map[string][]*conversationsv1.ConversationEventItem
	byID   map[string]*conversationsv1.ConversationEventItem
	blobs  map[string]string
	// failAppendAfter: the n-th AppendConversationEvent from now fails (0 = never).
	failAppendAfter int
	// eventReads counts the rounds whose events were read.
	eventReads int
	// failUnread: an UpdateConversation that sets unread fails.
	failUnread bool
}

func newFullRelayConvStore() *fullRelayConvStore {
	return &fullRelayConvStore{
		convs:  make(map[string]*conversationsv1.ConversationItem),
		rounds: make(map[string][]*conversationsv1.RoundSummary),
		events: make(map[string][]*conversationsv1.ConversationEventItem),
		byID:   make(map[string]*conversationsv1.ConversationEventItem),
		blobs:  make(map[string]string),
	}
}

func (s *fullRelayConvStore) putBlobLocked(text string) *commonv1.BlobRef {
	if text == "" {
		return nil
	}
	s.bSeq++
	id := fmt.Sprintf("blob-%d", s.bSeq)
	s.blobs[id] = text
	return &commonv1.BlobRef{
		BlobId: id,
	}
}

func (s *fullRelayConvStore) CreateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.CreateConversationRequest],
) (*connect.Response[conversationsv1.CreateConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := strings.TrimSpace(req.Msg.GetConversationId())
	if cid == "" {
		s.seq++
		cid = fmt.Sprintf("conv-relay-%d", s.seq)
	}
	item := &conversationsv1.ConversationItem{
		Id:                   cid,
		Title:                req.Msg.GetTitle(),
		Runtime:              req.Msg.GetRuntime(),
		RuntimeName:          req.Msg.GetRuntimeName(),
		WorkspaceRoots:       slices.Clone(req.Msg.GetWorkspaceRoots()),
		ParentConversationId: req.Msg.GetParentConversationId(),
		ParentEventId:        req.Msg.GetParentEventId(),
		ReadOnly:             req.Msg.GetReadOnly(),
		LaunchConfigJson:     req.Msg.GetLaunchConfigJson(),
		TrackMode:            req.Msg.GetTrackMode(),
		AllowedModelIds:      slices.Clone(req.Msg.GetAllowedModelIds()),
		ActiveModelId:        req.Msg.GetActiveModelId(),
		ActiveEffort:         req.Msg.GetActiveEffort(),

		AllowedModelsInitialized: req.Msg.GetAllowedModelsInitialized(),
		SubagentModelIds:         slices.Clone(req.Msg.GetSubagentModelIds()),
		SubagentInheritDisabled:  req.Msg.GetSubagentInheritDisabled(),
	}
	s.convs[cid] = item
	return connect.NewResponse(&conversationsv1.CreateConversationResponse{
		Conversation: item.CloneVT(),
	}), nil
}

func (s *fullRelayConvStore) DeleteConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.DeleteConversationRequest],
) (*connect.Response[conversationsv1.DeleteConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := req.Msg.GetConversationId()
	_, ok := s.convs[cid]
	delete(s.convs, cid)
	delete(s.rounds, cid)
	delete(s.events, cid)
	return connect.NewResponse(&conversationsv1.DeleteConversationResponse{Deleted: ok}), nil
}

func (s *fullRelayConvStore) GetConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.GetConversationRequest],
) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.convs[req.Msg.GetConversationId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("conversation %q not found", req.Msg.GetConversationId()))
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: c.CloneVT(),
	}), nil
}

func (s *fullRelayConvStore) UpdateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateConversationRequest],
) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := req.Msg.GetConversationId()
	c, ok := s.convs[cid]
	if !ok {
		c = &conversationsv1.ConversationItem{Id: cid}
		s.convs[cid] = c
	}
	if req.Msg.Unread != nil && s.failUnread {
		return nil, connect.NewError(connect.CodeInternal, errors.New("manifest write failed"))
	}
	if req.Msg.Running != nil {
		c.Running = req.Msg.GetRunning()
		c.UpdatedAtUnixMs = time.Now().UnixMilli() // like the store: a content change dates the conversation
	}
	if req.Msg.PendingApproval != nil {
		c.PendingApproval = req.Msg.GetPendingApproval()
	}
	if req.Msg.Unread != nil {
		c.Unread = req.Msg.GetUnread()
	}
	if req.Msg.ContextUsedTokens != nil {
		c.ContextUsedTokens = req.Msg.GetContextUsedTokens()
	}
	if req.Msg.ContextWindowTokens != nil {
		c.ContextWindowTokens = req.Msg.GetContextWindowTokens()
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{
		Conversation: c.CloneVT(),
	}), nil
}

func (s *fullRelayConvStore) SendMessage(
	_ context.Context,
	req *connect.Request[conversationsv1.SendMessageRequest],
) (*connect.Response[conversationsv1.SendMessageResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := req.Msg.GetConversationId()
	if _, ok := s.convs[cid]; !ok {
		s.convs[cid] = &conversationsv1.ConversationItem{Id: cid}
	}
	s.seq++
	rid := strings.TrimSpace(req.Msg.GetClientEventId())
	if rid == "" {
		rid = fmt.Sprintf("round-%d", s.seq)
	}
	ev := &conversationsv1.ConversationEventItem{
		Id:              rid,
		Seq:             s.seq,
		RoundId:         rid,
		Kind:            "user",
		Title:           req.Msg.GetText(),
		DetailBlob:      s.putBlobLocked(req.Msg.GetText()),
		CreatedAtUnixMs: time.Now().UnixMilli(),
	}
	rs := &conversationsv1.RoundSummary{
		RoundId:         rid,
		RoundIndex:      uint32(len(s.rounds[cid])),
		StartedAtUnixMs: ev.CreatedAtUnixMs,
		LeadEvent:       ev,
	}
	s.rounds[cid] = append(s.rounds[cid], rs)
	s.events[cid] = append(s.events[cid], ev)
	s.byID[ev.Id] = ev
	return connect.NewResponse(&conversationsv1.SendMessageResponse{
		UserEvent: ev.CloneVT(),
		Round:     rs.CloneVT(),
	}), nil
}

func (s *fullRelayConvStore) AppendConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.AppendConversationEventRequest],
) (*connect.Response[conversationsv1.AppendConversationEventResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := req.Msg.GetConversationId()
	if _, ok := s.convs[cid]; !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("conversation %q not found", cid))
	}
	if s.failAppendAfter > 0 {
		s.failAppendAfter--
		if s.failAppendAfter == 0 {
			return nil, connect.NewError(connect.CodeInternal, errors.New("disk full"))
		}
	}
	s.seq++
	in := req.Msg.GetEvent()
	rid := strings.TrimSpace(in.GetRoundId())
	if rid == "" && len(s.rounds[cid]) > 0 {
		rid = s.rounds[cid][len(s.rounds[cid])-1].RoundId
	}
	ev := in.CloneVT()
	ev.Seq = s.seq
	ev.RoundId = rid
	// Like the store: a user message (or a wake-up notice) opens a round.
	if in.GetKind() == "user" || (in.GetKind() == "system-note" && in.GetWakeAnchor()) {
		ev.RoundId = ev.Id
		rid = ev.Id
		s.rounds[cid] = append(s.rounds[cid], &conversationsv1.RoundSummary{
			RoundId: rid, RoundIndex: uint32(len(s.rounds[cid])), StartedAtUnixMs: ev.CreatedAtUnixMs, LeadEvent: ev,
		})
	}
	if req.Msg.GetFullDetail() != "" {
		ev.DetailBlob = s.putBlobLocked(req.Msg.GetFullDetail())
	}
	if req.Msg.GetRawInput() != "" {
		ev.RawInputBlob = s.putBlobLocked(req.Msg.GetRawInput())
	}
	if req.Msg.GetRawOutput() != "" {
		ev.RawOutputBlob = s.putBlobLocked(req.Msg.GetRawOutput())
	}
	s.events[cid] = append(s.events[cid], ev)
	s.byID[ev.Id] = ev
	for _, rs := range s.rounds[cid] {
		if rs.RoundId == rid {
			if ev.Kind == "assistant" {
				rs.FinalReply = ev
			} else {
				rs.MidEventCount++
			}
		}
	}
	return connect.NewResponse(&conversationsv1.AppendConversationEventResponse{
		Event: ev.CloneVT(),
	}), nil
}

func (s *fullRelayConvStore) PatchConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.PatchConversationEventRequest],
) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev, ok := s.byID[req.Msg.GetEventId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("event %q not found", req.Msg.GetEventId()))
	}
	if req.Msg.Title != nil {
		ev.Title = req.Msg.GetTitle()
	}
	if req.Msg.Detail != nil {
		ev.Detail = req.Msg.GetDetail()
	}
	if req.Msg.Status != nil {
		ev.Status = req.Msg.GetStatus()
	}
	if req.Msg.PayloadJson != nil {
		ev.PayloadJson = req.Msg.GetPayloadJson()
	}
	if req.Msg.IsStreaming != nil {
		ev.IsStreaming = req.Msg.GetIsStreaming()
	}
	if req.Msg.AppendTitle != nil {
		ev.Title += req.Msg.GetAppendTitle()
	}
	if req.Msg.AppendDetail != nil {
		ev.Detail += req.Msg.GetAppendDetail()
	}
	if req.Msg.RawInput != nil {
		ev.RawInputBlob = s.putBlobLocked(req.Msg.GetRawInput())
	}
	if req.Msg.RawOutput != nil {
		ev.RawOutputBlob = s.putBlobLocked(req.Msg.GetRawOutput())
	}
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{
		Event: ev.CloneVT(),
	}), nil
}

// roundWindow pages like the store: a page is the newest rounds before the cursor, and the one before it is
// prev_cursor.
func (s *fullRelayConvStore) roundWindow(cid string, page *commonv1.PageRequest, limit int) ([]*conversationsv1.RoundSummary, *commonv1.PageMeta) {
	rounds := s.rounds[cid]
	end := len(rounds)
	if at, err := strconv.Atoi(page.GetCursor()); err == nil {
		end = max(0, min(end, at))
	}
	start := max(0, end-limit)
	meta := &commonv1.PageMeta{HasEarlier: start > 0, HasMore: end < len(rounds), TotalCount: uint64(len(rounds))}
	if meta.HasEarlier {
		meta.PrevCursor = strconv.Itoa(start)
	}
	if meta.HasMore {
		meta.NextCursor = strconv.Itoa(end)
	}
	return rounds[start:end], meta
}

func (s *fullRelayConvStore) ListRounds(
	_ context.Context,
	req *connect.Request[conversationsv1.ListRoundsRequest],
) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := int(req.Msg.GetPage().GetLimit())
	if limit == 0 {
		limit = 60
	}
	window, meta := s.roundWindow(req.Msg.GetConversationId(), req.Msg.GetPage(), limit)
	out := make([]*conversationsv1.RoundSummary, 0, len(window))
	for _, r := range window {
		out = append(out, r.CloneVT())
	}
	return connect.NewResponse(&conversationsv1.ListRoundsResponse{Rounds: out, PageMeta: meta}), nil
}

func (s *fullRelayConvStore) GetRoundEvents(
	_ context.Context,
	req *connect.Request[conversationsv1.GetRoundEventsRequest],
) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := map[string]bool{req.Msg.GetRoundId(): true}
	var meta *commonv1.PageMeta
	if req.Msg.GetRoundId() == "" {
		window, m := s.roundWindow(req.Msg.GetConversationId(), req.Msg.GetPage(), 25)
		wanted, meta = map[string]bool{}, m
		for _, r := range window {
			wanted[r.GetRoundId()] = true
		}
	}
	s.eventReads += len(wanted)
	var out []*conversationsv1.ConversationEventItem
	for _, ev := range s.events[req.Msg.GetConversationId()] {
		if wanted[ev.GetRoundId()] {
			out = append(out, ev.CloneVT())
		}
	}
	return connect.NewResponse(&conversationsv1.GetRoundEventsResponse{Events: out, PageMeta: meta}), nil
}

func (s *fullRelayConvStore) ReadConversationBlob(
	_ context.Context,
	req *connect.Request[conversationsv1.ReadConversationBlobRequest],
) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	txt, ok := s.blobs[req.Msg.GetBlobId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("blob %q not found", req.Msg.GetBlobId()))
	}
	return connect.NewResponse(&conversationsv1.ReadConversationBlobResponse{
		Text:       txt,
		TotalBytes: uint64(len(txt)),
	}), nil
}

// ManageTimeline knows as much as a rollback of the context needs: cutting the conversation at a round.
func (s *fullRelayConvStore) ManageTimeline(
	_ context.Context,
	req *connect.Request[conversationsv1.ManageTimelineRequest],
) (*connect.Response[conversationsv1.ManageTimelineResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := req.Msg.GetRequest()
	cid := q.GetConversationId()
	if q.GetAction() == "checkpoint" {
		at := slices.IndexFunc(s.rounds[cid], func(rs *conversationsv1.RoundSummary) bool { return rs.GetRoundId() == q.GetRoundId() })
		gone := map[string]bool{}
		for _, rs := range s.rounds[cid][at:] {
			gone[rs.GetRoundId()] = true
		}
		s.rounds[cid] = s.rounds[cid][:at]
		s.events[cid] = slices.DeleteFunc(s.events[cid], func(ev *conversationsv1.ConversationEventItem) bool { return gone[ev.GetRoundId()] })
	}
	return connect.NewResponse(&conversationsv1.ManageTimelineResponse{Result: &conversationsv1.TruncateAfterRoundResponse{
		Conversation:   s.convs[cid].CloneVT(),
		TimelineDigest: fmt.Sprintf("%d events", len(s.events[cid])),
	}}), nil
}

func (s *fullRelayConvStore) RemoveConversationEvent(
	_ context.Context,
	req *connect.Request[conversationsv1.RemoveConversationEventRequest],
) (*connect.Response[conversationsv1.RemoveConversationEventResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cid, id := req.Msg.GetConversationId(), req.Msg.GetEventId()
	gone := s.byID[id]
	if gone == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("event %q not found", id))
	}
	delete(s.byID, id)
	s.events[cid] = slices.DeleteFunc(s.events[cid], func(ev *conversationsv1.ConversationEventItem) bool { return ev.GetId() == id })
	for _, rs := range s.rounds[cid] {
		if rs.GetRoundId() == gone.GetRoundId() && gone.GetKind() != "assistant" {
			rs.MidEventCount--
		}
	}
	return connect.NewResponse(&conversationsv1.RemoveConversationEventResponse{}), nil
}

func (s *fullRelayConvStore) isRunning(cid string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.convs[cid]; ok {
		return c.GetRunning()
	}
	return false
}

// ── Real Subprocess ACP Agent Supporting `session/load` Relay & MCP-over-ACP ──

func TestHelperRelayACPProcess(t *testing.T) {
	agentName := os.Getenv("VTL_TEST_RELAY_AGENT_NAME")
	if agentName == "" {
		return
	}
	relayFile := os.Getenv("VTL_TEST_RELAY_SNAPSHOT_FILE")

	peer := acp.NewPeer(os.Stdin, os.Stdout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu         sync.Mutex
		mcpServers []acp.McpServerSpec
		loadedHist string
	)

	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		return acp.InitializeResult{
			ProtocolVersion: acp.V1ProtocolVersion(),
			AgentInfo:       acp.PeerInfo{Name: agentName, Version: "1.0.0"},
			AgentCapabilities: &acp.AgentCapabilities{
				LoadSession:     true,
				McpCapabilities: &acp.McpCapabilities{HTTP: true, ACP: true},
				Providers:       json.RawMessage(`{}`),
				SessionCapabilities: map[string]any{
					"close": map[string]any{},
				},
			},
		}, nil
	})

	peer.Handle(acp.MethodProvidersSet, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})

	peer.Handle(acp.MethodSessionNew, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionNewParams
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		mcpServers = p.McpServers
		mu.Unlock()
		return acp.SessionNewResult{SessionID: "fresh-" + agentName}, nil
	})

	peer.Handle(acp.MethodSessionLoad, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionLoadParams
		_ = json.Unmarshal(raw, &p)
		rawBytes, err := os.ReadFile(relayFile)
		if err != nil {
			return nil, fmt.Errorf("read relay snapshot %q: %w", relayFile, err)
		}
		mu.Lock()
		mcpServers = p.McpServers
		loadedHist = string(rawBytes)
		mu.Unlock()
		return map[string]any{"sessionId": p.SessionID}, nil
	})

	peer.Handle(acp.MethodSessionClose, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})

	peer.Handle(acp.MethodSessionPrompt, func(reqCtx context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)

		mu.Lock()
		curMCP := slices.Clone(mcpServers)
		hist := loadedHist
		mu.Unlock()

		var promptText string
		for _, blk := range p.Prompt {
			if blk.Text != "" {
				promptText += blk.Text
			}
		}

		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_thought_chunk",
				"content":       acp.TextBlock(fmt.Sprintf("[%s-thought] processing %s", agentName, promptText)),
			},
		})

		// Call MCP-over-ACP `vantaloom_read_file` and emit structured ACP tool_call + completed update
		toolOut := ""
		if len(curMCP) > 0 {
			callID := "tc_" + agentName
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    callID,
					"title":         "vantaloom_read_file",
					"kind":          "read",
					"status":        "in_progress",
					"rawInput":      map[string]any{"path": "secret.txt"},
				},
			})
			var res struct {
				Result struct {
					Content []acp.ContentBlock `json:"content"`
				} `json:"result"`
			}
			if err := peer.Call(reqCtx, acp.MethodMCPMessage, acp.McpOverAcpParams{
				ServerID:   curMCP[0].ServerID,
				SessionID:  p.SessionID,
				ToolCallID: callID,
				Method:     "tools/call",
				Params:     json.RawMessage(`{"name":"vantaloom_read_file","arguments":{"path":"secret.txt"}}`),
			}, &res); err != nil {
				return nil, err
			}
			if len(res.Result.Content) > 0 {
				toolOut = res.Result.Content[0].Text
			}
			_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update": map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    callID,
					"status":        "completed",
					"rawInput":      map[string]any{"path": "secret.txt"},
					"rawOutput":     toolOut,
				},
			})
		}

		reply := fmt.Sprintf("[%s-reply] prompt=%q | tool=%q | relay_bytes=%d | saw_import=%v | saw_vantaloom=%v | saw_codex=%v",
			agentName,
			strings.TrimSpace(promptText),
			strings.TrimSpace(toolOut),
			len(hist),
			strings.Contains(hist, "IMPORTED-SEED-1001"),
			strings.Contains(hist, "[vantaloom-reply]"),
			strings.Contains(hist, "[codex-reply]"),
		)
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       acp.TextBlock(reply),
			},
		})
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})
	peer.Handle(acp.MethodSessionSetConfig, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})

	_ = peer.Serve(ctx)
	os.Exit(0)
}

func makeRelayAdapterHandler(t *testing.T, runtimeID, pluginID string, ephemeralsOut *sync.Map) http.Handler {
	t.Helper()
	var seq atomic.Uint64
	spec := adapterkit.Spec{
		PluginID:                pluginID,
		RuntimeID:               runtimeID,
		DisplayName:             strings.ToUpper(runtimeID),
		GovernanceTier:          acphostv1.AgentGovernanceTier_AGENT_GOVERNANCE_TIER_L1_STRIPPABLE,
		SupportsMcpOverACP:      true,
		SupportsGatewayOverride: true,
		SupportsSessionImport:   true,
		SupportsSessionExport:   true,
		SupportsHistoryRelay:    true,
		ResolveExecutable: func(_ []string, _ *acphostv1.RuntimeOverrideConfig) (string, bool) {
			return os.Args[0], true
		},
		CustomizeLaunch: func(_ context.Context, req *acphostv1.PrepareLaunchRequest, draft *adapterkit.LaunchDraft) error {
			draft.ExecutablePath = os.Args[0]
			draft.Args = []string{"-test.run=^TestHelperRelayACPProcess$"}
			draft.Env = append(draft.Env, "VTL_TEST_RELAY_AGENT_NAME="+runtimeID)
			if len(req.GetPriorRounds()) > 0 {
				id := seq.Add(1)
				snapDir := filepath.Join(t.TempDir(), fmt.Sprintf("ephemeral-%s-%d", runtimeID, id))
				_ = os.MkdirAll(snapDir, 0o755)
				snapFile := filepath.Join(snapDir, "relay.json")
				raw, err := json.Marshal(req.GetPriorRounds())
				if err != nil {
					return err
				}
				if err := os.WriteFile(snapFile, raw, 0o600); err != nil {
					return err
				}
				draft.Env = append(draft.Env, "VTL_TEST_RELAY_SNAPSHOT_FILE="+snapFile)
				draft.ResumeAcpSessionID = fmt.Sprintf("relay-%s-%d", runtimeID, id)
				draft.EphemeralCleanupPaths = []string{snapDir}
				ephemeralsOut.Store(snapDir, runtimeID)
			}
			return nil
		},
		ListExternalSessions: func(_ context.Context, req *acphostv1.AcpAdapterServiceListExternalSessionsRequest) (*acphostv1.AcpAdapterServiceListExternalSessionsResponse, error) {
			return &acphostv1.AcpAdapterServiceListExternalSessionsResponse{Total: 1, Sessions: []*acphostv1.ExternalSessionSummary{{
				RuntimeId:       runtimeID,
				SessionId:       "ext-" + runtimeID + "-01",
				Title:           "Imported External Session (" + runtimeID + ")",
				Cwd:             req.GetWorkspaceCwd(),
				UpdatedAtUnixMs: time.Now().UnixMilli(),
			}}}, nil
		},
		ImportExternalSession: func(_ context.Context, req *acphostv1.AcpAdapterServiceImportExternalSessionRequest) (*acphostv1.AcpAdapterServiceImportExternalSessionResponse, error) {
			raw, err := os.ReadFile(req.GetSourcePath())
			if err != nil {
				return nil, err
			}
			var seed struct {
				Title string `json:"title"`
				Cwd   string `json:"cwd"`
				Token string `json:"token"`
			}
			if err := json.Unmarshal(raw, &seed); err != nil {
				return nil, err
			}
			return &acphostv1.AcpAdapterServiceImportExternalSessionResponse{
				Title: seed.Title,
				Cwd:   seed.Cwd,
				Rounds: []*acphostv1.CanonicalRound{{
					RoundId:         "ext-round-1",
					StartedAtUnixMs: 1700000000000,
					EndedAtUnixMs:   1700000001000,
					SourceRuntimeId: runtimeID,
					Items: []*acphostv1.CanonicalTurnItem{
						{Kind: "user", Text: "Remember external token " + seed.Token},
						{Kind: "thought", Text: "Recording imported seed token"},
						{
							Kind:          "tool",
							CallId:        "ext_call_1",
							ToolName:      "vantaloom_read_file",
							AcpKind:       "read",
							ArgumentsJson: `{"path":"seed.txt"}`,
							OutputText:    "SEED=" + seed.Token,
						},
						{Kind: "assistant", Text: "Acknowledged imported token " + seed.Token},
					},
				}},
			}, nil
		},
		ExportExternalSession: func(_ context.Context, req *acphostv1.AcpAdapterServiceExportExternalSessionRequest) (*acphostv1.AcpAdapterServiceExportExternalSessionResponse, error) {
			raw, err := json.MarshalIndent(map[string]any{
				"conversationId": req.GetConversationId(),
				"runtimeId":      runtimeID,
				"title":          req.GetTitle(),
				"cwd":            req.GetCwd(),
				"rounds":         req.GetRounds(),
			}, "", "  ")
			if err != nil {
				return nil, err
			}
			dest := req.GetDestinationPath()
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(dest, raw, 0o600); err != nil {
				return nil, err
			}
			return &acphostv1.AcpAdapterServiceExportExternalSessionResponse{
				ExportedSessionId: "exported-" + runtimeID + "-" + req.GetConversationId(),
				ExportedPath:      dest,
				BytesWritten:      uint64(len(raw)),
			}, nil
		},
	}
	_, h := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(spec))
	return h
}

func TestMultiAgentImportZeroScatterRelayAndExportOrchestration(t *testing.T) {
	store := newFullRelayConvStore()
	hStub := newTestHarnessStub()
	var ephemerals sync.Map

	convMux := http.NewServeMux()
	cPath, cHandler := conversationsv1connect.NewConversationsServiceHandler(store)
	convMux.Handle(cPath, cHandler)
	hPath, hHandler := harnessv1connect.NewHarnessServiceHandler(hStub)
	convMux.Handle(hPath, hHandler)
	coreSrv := httptest.NewServer(convMux)
	defer coreSrv.Close()

	vtlSrv := httptest.NewServer(makeRelayAdapterHandler(t, "vantaloom", "builtin.acp-vantaloom", &ephemerals))
	defer vtlSrv.Close()
	cdxSrv := httptest.NewServer(makeRelayAdapterHandler(t, "codex", "builtin.acp-codex", &ephemerals))
	defer cdxSrv.Close()

	hc := &http.Client{Timeout: 15 * time.Second}
	host, err := NewHandler(t.TempDir(), Options{
		SessionFiles:  testSessionFiles(t),
		ConvClient:    conversationsv1connect.NewConversationsServiceClient(hc, coreSrv.URL),
		HarnessClient: harnessv1connect.NewHarnessServiceClient(hc, coreSrv.URL),
		DirectAdapters: map[string]acp_hostv1connect.AcpAdapterServiceClient{
			"vantaloom": acp_hostv1connect.NewAcpAdapterServiceClient(hc, vtlSrv.URL),
			"codex":     acp_hostv1connect.NewAcpAdapterServiceClient(hc, cdxSrv.URL),
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	defer func() { _ = host.Close() }()

	ctx := agentTestContext(t)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "secret.txt"), []byte("WORKSPACE-SECRET-42"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Discover external sessions across adapters
	listRes, err := host.ListExternalSessions(ctx, connect.NewRequest(&acphostv1.ListExternalSessionsRequest{
		WorkspaceCwd: ws,
	}))
	if err != nil || len(listRes.Msg.GetSessions()) != 2 {
		t.Fatalf("ListExternalSessions expected 2 sessions, got %+v (err=%v)", listRes, err)
	}

	// 2. Import an external Codex session into Vantaloom's canonical `ConversationsService`
	extSeedFile := filepath.Join(t.TempDir(), "codex-rollout.json")
	seedRaw, _ := json.Marshal(map[string]string{
		"title": "Cross-Agent Relay Trial",
		"cwd":   ws,
		"token": "IMPORTED-SEED-1001",
	})
	if err := os.WriteFile(extSeedFile, seedRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	impRes, err := host.ImportExternalSession(ctx, connect.NewRequest(&acphostv1.ImportExternalSessionRequest{
		RuntimeId:  "codex",
		SourcePath: extSeedFile,
	}))
	if err != nil {
		t.Fatalf("ImportExternalSession: %v", err)
	}
	convID := impRes.Msg.GetConversationId()
	if impRes.Msg.GetImportedRounds() != 1 || impRes.Msg.GetImportedEvents() != 4 {
		t.Fatalf("unexpected import counts: %+v", impRes.Msg)
	}

	waitIdle := func(label string) {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			if !store.isRunning(convID) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s turn to finish", label)
	}

	// 3. Turn 1 on `vantaloom` (relays imported external round -> `vantaloom` via `session/load`)
	r1, err := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           "Turn 1 on Vantaloom Agent",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		Meta:              &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:    convID,
		RoundId:           r1.Msg.GetRound().GetRoundId(),
		RuntimeId:         "vantaloom",
		ModelId:           "ch1::relay-vtl",
		WorkspaceRoots:    []string{ws},
		WaitUntilComplete: true,
		PromptText:        "Turn 1 on Vantaloom Agent",
	})); err != nil {
		t.Fatalf("StartTurn vantaloom: %v", err)
	}
	waitIdle("Turn 1 (vantaloom)")

	// 4. Turn 2 hot-switches runtime to `codex`:
	//    - Closes `vantaloom` session AND deletes its `EphemeralCleanupPaths`
	//    - Hydrates `codex` with BOTH imported Round 0 AND `vantaloom`'s Round 1!
	r2, err := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           "Turn 2 relayed to Codex",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		Meta:              &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:    convID,
		RoundId:           r2.Msg.GetRound().GetRoundId(),
		RuntimeId:         "codex",
		ModelId:           "ch1::relay-codex",
		WorkspaceRoots:    []string{ws},
		WaitUntilComplete: true,
		PromptText:        "Turn 2 relayed to Codex",
	})); err != nil {
		t.Fatalf("StartTurn codex: %v", err)
	}
	waitIdle("Turn 2 (codex)")

	// 5. Turn 3 hot-switches runtime BACK to `vantaloom`:
	//    - Closes `codex` session AND deletes its `EphemeralCleanupPaths`
	//    - Hydrates `vantaloom` with Round 0 + Round 1 + Round 2 (`[codex-reply]`)!
	r3, err := store.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           "Turn 3 relayed back to Vantaloom",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		Meta:              &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:    convID,
		RoundId:           r3.Msg.GetRound().GetRoundId(),
		RuntimeId:         "vantaloom",
		ModelId:           "ch1::relay-vtl",
		WorkspaceRoots:    []string{ws},
		WaitUntilComplete: true,
		PromptText:        "Turn 3 relayed back to Vantaloom",
	})); err != nil {
		t.Fatalf("StartTurn vantaloom #2: %v", err)
	}
	waitIdle("Turn 3 (vantaloom)")

	// 6. Export canonical 4-round multi-agent conversation back to external Codex rollout format
	exportFile := filepath.Join(t.TempDir(), "exported-codex-session.json")
	expRes, err := host.ExportExternalSession(ctx, connect.NewRequest(&acphostv1.ExportExternalSessionRequest{
		ConversationId:  convID,
		RuntimeId:       "codex",
		DestinationPath: exportFile,
	}))
	if err != nil {
		t.Fatalf("ExportExternalSession: %v", err)
	}
	if expRes.Msg.GetExportedRounds() != 4 {
		t.Fatalf("expected 4 exported rounds (1 imported + 3 relayed), got %d", expRes.Msg.GetExportedRounds())
	}

	exportedBytes, err := os.ReadFile(exportFile)
	if err != nil {
		t.Fatal(err)
	}
	exportedStr := string(exportedBytes)
	for _, needle := range []string{
		"IMPORTED-SEED-1001",
		"WORKSPACE-SECRET-42",
		`saw_import=true`,
		`[codex-reply]`,
		`saw_vantaloom=true`,
		`saw_codex=true`,
		`{\"path\":\"secret.txt\"}`,
	} {
		if !strings.Contains(exportedStr, needle) {
			t.Fatalf("exported multi-agent transcript missing %q:\n%s", needle, exportedStr)
		}
	}

	// 7. Close host and assert EVERY ephemeral relay directory was purged from disk (zero scattered files!)
	_ = host.Close()
	ephemeralCount := 0
	ephemerals.Range(func(key, val any) bool {
		ephemeralCount++
		p := key.(string)
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("ephemeral relay path %q (runtime=%v) was NOT cleaned up! err=%v", p, val, err)
		}
		return true
	})
	if ephemeralCount != 3 {
		t.Fatalf("expected 3 ephemeral relay directories created & cleaned across 3 relayed sessions, got %d", ephemeralCount)
	}
}
