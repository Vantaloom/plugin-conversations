package service

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

type fakeConvClientForRollback struct {
	conversationsv1connect.ConversationsServiceClient

	mu            sync.Mutex
	rounds        []*conversationsv1.RoundSummary
	eventsByRound map[string][]*conversationsv1.ConversationEventItem
	blobs         map[string][]byte
	truncCalls    int
	lastTruncReq  *conversationsv1.TruncateAfterRoundRequest
}

func (f *fakeConvClientForRollback) GetConversation(_ context.Context, req *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Conversation: &conversationsv1.ConversationItem{
			Id:             req.Msg.GetConversationId(),
			Title:          "Rollback Test Conv",
			WorkspaceRoots: []string{"/workspace"},
		},
	}), nil
}

func (f *fakeConvClientForRollback) ListRounds(_ context.Context, _ *connect.Request[conversationsv1.ListRoundsRequest]) (*connect.Response[conversationsv1.ListRoundsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&conversationsv1.ListRoundsResponse{
		Rounds: append([]*conversationsv1.RoundSummary(nil), f.rounds...),
	}), nil
}

func (f *fakeConvClientForRollback) GetRoundEvents(_ context.Context, req *connect.Request[conversationsv1.GetRoundEventsRequest]) (*connect.Response[conversationsv1.GetRoundEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&conversationsv1.GetRoundEventsResponse{
		Events: append([]*conversationsv1.ConversationEventItem(nil), f.eventsByRound[req.Msg.GetRoundId()]...),
	}), nil
}

func (f *fakeConvClientForRollback) ReadConversationBlob(_ context.Context, req *connect.Request[conversationsv1.ReadConversationBlobRequest]) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := f.blobs[req.Msg.GetBlobId()]
	return connect.NewResponse(&conversationsv1.ReadConversationBlobResponse{
		Data:       data,
		TotalBytes: uint64(len(data)),
	}), nil
}

func (f *fakeConvClientForRollback) UpdateConversation(context.Context, *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{}), nil
}

func (f *fakeConvClientForRollback) TruncateAfterRound(_ context.Context, req *connect.Request[conversationsv1.TruncateAfterRoundRequest]) (*connect.Response[conversationsv1.TruncateAfterRoundResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.truncCalls++
	f.lastTruncReq = req.Msg
	return connect.NewResponse(&conversationsv1.TruncateAfterRoundResponse{
		Conversation: &conversationsv1.ConversationItem{
			Id: req.Msg.GetConversationId(),
		},
	}), nil
}

func TestRollbackContextNativeSuccessFallbackAndConcurrency(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Pair of pipes for live ACP peer simulating an agent supporting `session/rollback`.
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	defer c2sW.Close()
	defer s2cW.Close()

	agentPeer := acp.NewPeer(c2sR, s2cW)
	var handleNative atomic.Bool
	handleNative.Store(true)
	var lastParams atomic.Value

	agentPeer.Handle(acp.MethodSessionRollback, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionRollbackParams
		_ = json.Unmarshal(raw, &p)
		lastParams.Store(p)
		if !handleNative.Load() {
			return acp.SessionRollbackResult{Handled: false}, nil
		}
		return acp.SessionRollbackResult{Handled: true}, nil
	})
	go func() { _ = agentPeer.Serve(ctx) }()

	hostPeer := acp.NewPeer(s2cR, c2sW)
	go func() { _ = hostPeer.Serve(ctx) }()

	convCli := &fakeConvClientForRollback{
		rounds: []*conversationsv1.RoundSummary{
			{RoundId: "r1", RoundIndex: 1},
			{RoundId: "r2", RoundIndex: 2},
			{RoundId: "r3", RoundIndex: 3},
		},
	}

	h := &Handler{
		convClient: convCli,
		sessions:   make(map[string]*managedACPSession),
		inbox:      newInboxState(),
	}
	sess := &managedACPSession{
		host:                   h,
		conversationID:         "conv-rb-1",
		acpSessionID:           "acp-sid-1",
		peer:                   hostPeer,
		pendingHandoffPreamble: "stale-handoff",
		agentCaps: &acp.AgentCapabilities{
			SessionCapabilities: map[string]any{"rollback": map[string]any{}},
		},
	}
	h.sessions["conv-rb-1"] = sess

	// 1. Native rollback succeeds -> SessionClosed=false, live session kept, pendingHandoffPreamble cleared.
	res, err := h.RollbackContext(ctx, connect.NewRequest(&acphostv1.RollbackContextRequest{
		ConversationId: "conv-rb-1",
		RoundId:        "r2",
		Inclusive:      true,
	}))
	if err != nil {
		t.Fatalf("RollbackContext native success: %v", err)
	}
	if res.Msg.GetSessionClosed() {
		t.Fatal("expected SessionClosed=false when native rollback handled")
	}
	sess.mu.Lock()
	gotPreamble := sess.pendingHandoffPreamble
	sess.mu.Unlock()
	if gotPreamble != "" {
		t.Fatalf("expected pendingHandoffPreamble cleared, got %q", gotPreamble)
	}
	gotP, _ := lastParams.Load().(acp.SessionRollbackParams)
	if gotP.RoundID != "r2" || !gotP.Inclusive || gotP.DroppedTurns != 2 || gotP.RemainingRounds != 1 {
		t.Fatalf("unexpected rollback params sent to agent: %+v", gotP)
	}

	// 2. Active turn rejects RollbackContext cleanly with CodeFailedPrecondition.
	_, releaseTurn := h.markTurnStarting("conv-rb-1")
	_, busyErr := h.RollbackContext(ctx, connect.NewRequest(&acphostv1.RollbackContextRequest{
		ConversationId: "conv-rb-1",
		RoundId:        "r2",
		Inclusive:      true,
	}))
	releaseTurn()
	if busyErr == nil || connect.CodeOf(busyErr) != connect.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition while busy, got %v", busyErr)
	}

	// 3. Concurrent RollbackContext + markTurnStarting stress test under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			lk := h.convMutationLock("conv-rb-1")
			lk.Lock()
			_, rel := h.markTurnStarting("conv-rb-1")
			lk.Unlock()
			time.Sleep(time.Millisecond)
			rel()
		}()
		go func() {
			defer wg.Done()
			_, _ = h.RollbackContext(ctx, connect.NewRequest(&acphostv1.RollbackContextRequest{
				ConversationId: "conv-rb-1",
				RoundId:        "r2",
				Inclusive:      true,
			}))
		}()
	}
	wg.Wait()

	// 4. Native rollback returns Handled=false -> SessionClosed=true and session removed from map.
	handleNative.Store(false)
	res2, err := h.RollbackContext(ctx, connect.NewRequest(&acphostv1.RollbackContextRequest{
		ConversationId: "conv-rb-1",
		RoundId:        "r2",
		Inclusive:      true,
	}))
	if err != nil {
		t.Fatalf("RollbackContext fallback: %v", err)
	}
	if !res2.Msg.GetSessionClosed() {
		t.Fatal("expected SessionClosed=true when native rollback returns Handled=false")
	}
	h.sessMu.Lock()
	_, stillPresent := h.sessions["conv-rb-1"]
	h.sessMu.Unlock()
	if stillPresent {
		t.Fatal("expected stale session removed from handler map on fallback")
	}
}

func TestLoadCanonicalRoundsPreservesLosslessMetadataAndLargeBlobs(t *testing.T) {
	t.Parallel()

	imgPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 0x50, 0x4E, 0x47}, 0o600); err != nil {
		t.Fatal(err)
	}
	bigToolOut := strings.Repeat("B", 310*1024) // > 256 KiB

	convCli := &fakeConvClientForRollback{
		rounds: []*conversationsv1.RoundSummary{
			{RoundId: "r1", RoundIndex: 1, MidEventCount: 3},
		},
		eventsByRound: map[string][]*conversationsv1.ConversationEventItem{
			"r1": {
				{
					Id:      "u1",
					RoundId: "r1",
					Seq:     1,
					Kind:    "user",
					Detail:  "inspect screenshot",
					Attachments: []*conversationsv1.ConversationAttachment{
						{Name: "shot.png", MimeType: "image/png", LocalPath: imgPath, ByteLength: 4},
					},
				},
				{
					Id:          "th1",
					RoundId:     "r1",
					Seq:         2,
					Kind:        "thought",
					Detail:      "checking image",
					PayloadJson: `{"thinkingSignature":"sig_lossless_1","redactedData":"enc_blob_1","itemId":"rs_1"}`,
				},
				{
					Id:            "tc1",
					RoundId:       "r1",
					Seq:           3,
					Kind:          "tool",
					Title:         "read_large",
					Status:        "done",
					RawOutputBlob: &commonv1.BlobRef{BlobId: "blob-big", ByteLength: uint64(len(bigToolOut))},
				},
				{
					Id:      "a1",
					RoundId: "r1",
					Seq:     4,
					Kind:    "assistant",
					Detail:  "done",
				},
			},
		},
		blobs: map[string][]byte{
			"blob-big": []byte(bigToolOut),
		},
	}

	h := &Handler{convClient: convCli}
	rounds, _, _, err := h.loadCanonicalRounds(context.Background(), "conv-lossless", "")
	if err != nil {
		t.Fatalf("loadCanonicalRounds: %v", err)
	}
	if len(rounds) != 1 || len(rounds[0].GetItems()) != 4 {
		t.Fatalf("unexpected rounds: %+v", rounds)
	}
	items := rounds[0].GetItems()
	if !strings.Contains(items[0].GetArgumentsJson(), "image/png") || !strings.Contains(items[0].GetArgumentsJson(), "shot.png") {
		t.Fatalf("user image attachment metadata missing: %q", items[0].GetArgumentsJson())
	}
	if !strings.Contains(items[1].GetArgumentsJson(), "sig_lossless_1") || !strings.Contains(items[1].GetArgumentsJson(), "enc_blob_1") {
		t.Fatalf("thought signature/redacted metadata missing: %q", items[1].GetArgumentsJson())
	}
	if len(items[2].GetOutputText()) != 310*1024 {
		t.Fatalf("large tool blob truncated: got %d bytes, want %d", len(items[2].GetOutputText()), 310*1024)
	}
}
