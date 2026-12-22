package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func waitForForkReady(
	t *testing.T,
	ctx context.Context,
	cli interface {
		GetConversation(context.Context, *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error)
	},
	convID string,
) *conversationsv1.ConversationItem {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := cli.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			ConversationId: convID,
		}))
		if err != nil {
			t.Fatalf("GetConversation(%s): %v", convID, err)
		}
		c := res.Msg.GetConversation()
		if c.GetForkStatus() == "" {
			return c
		}
		if c.GetForkStatus() == "failed" || c.GetForkStatus() == "corrupted" {
			t.Fatalf("fork %s failed (%s): %s", convID, c.GetForkStatus(), c.GetForkErrorMessage())
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for fork %s to complete", convID)
	return nil
}

func TestForkKeepLastNRoundsValidationAndOrthogonalSlice(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup()

	if _, err := cli.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		ConversationId:    "conv-5",
		Title:             "五轮源会话",
		Runtime:           "claude-code",
		RuntimeName:       "Claude Code",
		TrackMode:         "official",
		ConnectionPoolKey: "official:claude-code",
	})); err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	for i := 1; i <= 5; i++ {
		rid := fmt.Sprintf("r-%d", i)
		if _, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			ConversationId: "conv-5",
			ClientEventId:  rid,
			Text:           fmt.Sprintf("第 %d 轮用户提问", i),
			Source:         "user",
		})); err != nil {
			t.Fatalf("SendMessage %d: %v", i, err)
		}
		bigOut := fmt.Sprintf("BLOB-SECRET-ROUND-%d:", i) + strings.Repeat("payload-line-0123456789\n", 240)
		if _, err := cli.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "conv-5",
			Event: &conversationsv1.ConversationEventItem{
				Id:          fmt.Sprintf("tool-%d", i),
				RoundId:     rid,
				Kind:        "tool",
				ActionLabel: "Bash",
				Title:       fmt.Sprintf("run-step-%d", i),
				Status:      "done",
			},
			RawOutput: bigOut,
		})); err != nil {
			t.Fatalf("AppendConversationEvent tool %d: %v", i, err)
		}
		if _, err := cli.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "conv-5",
			Event: &conversationsv1.ConversationEventItem{
				Id:      fmt.Sprintf("reply-%d", i),
				RoundId: rid,
				Kind:    "assistant",
				Title:   fmt.Sprintf("第 %d 轮助手结论", i),
				Status:  "done",
			},
		})); err != nil {
			t.Fatalf("AppendConversationEvent assistant %d: %v", i, err)
		}
	}

	for _, r := range []int{2, 4} {
		if _, err := cli.PutArtifact(ctx, connect.NewRequest(&conversationsv1.PutArtifactRequest{
			ConversationId: "conv-5",
			Name:           fmt.Sprintf("art-r%d.txt", r),
			Kind:           "text",
			MimeType:       "text/plain",
			Data:           []byte(fmt.Sprintf("artifact from round %d", r)),
			RoundId:        fmt.Sprintf("r-%d", r),
		})); err != nil {
			t.Fatalf("PutArtifact r-%d: %v", r, err)
		}
	}

	// 1. Validation: <= 0 keep_last_n_rounds and unknown handoff_depth must fail fast with InvalidArgument.
	zero := int32(0)
	neg := int32(-2)
	for _, bad := range []*conversationsv1.ForkConversationRequest{
		{SourceConversationId: "conv-5", KeepLastNRounds: &zero},
		{SourceConversationId: "conv-5", KeepLastNRounds: &neg},
		{SourceConversationId: "conv-5", HandoffDepth: "aggressive"},
	} {
		if _, err := cli.ForkConversation(ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("expected InvalidArgument for %+v, got %v", bad, err)
		}
	}

	// 2. Tail-sliced cross-agent Fork: keep_last_n_rounds = 2, handoff_depth = "deep".
	keep2 := int32(2)
	retain := true
	forkRes, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId:    "conv-5",
		TargetRuntime:           "vantaloom",
		TargetRuntimeName:       "Vantaloom Agent",
		TargetTrackMode:         "custom",
		TargetConnectionPoolKey: "gateway",
		RetainContext:           &retain,
		KeepLastNRounds:         &keep2,
		HandoffDepth:            "deep",
	}))
	if err != nil {
		t.Fatalf("ForkConversation keep=2: %v", err)
	}
	forkID := forkRes.Msg.GetConversation().GetId()
	forkConv := waitForForkReady(t, ctx, cli, forkID)
	if forkConv.GetRoundCount() != 2 {
		t.Fatalf("fork round_count = %d, want 2", forkConv.GetRoundCount())
	}

	var spec map[string]any
	if err := json.Unmarshal([]byte(forkConv.GetForkSpecJson()), &spec); err != nil {
		t.Fatalf("parse ForkSpecJson %q: %v", forkConv.GetForkSpecJson(), err)
	}
	if spec["sourceRuntime"] != "claude-code" || spec["handoffDepth"] != "deep" ||
		spec["forkedLastRoundId"] != "r-5" || int(spec["forkedRoundCount"].(float64)) != 2 {
		t.Fatalf("unexpected ForkSpecJson: %+v", spec)
	}

	roundsRes, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: forkID,
	}))
	if err != nil {
		t.Fatalf("ListRounds fork: %v", err)
	}
	rounds := roundsRes.Msg.GetRounds()
	if len(rounds) != 2 || rounds[0].GetRoundId() != "r-4" || rounds[1].GetRoundId() != "r-5" {
		t.Fatalf("retained rounds = %+v, want [r-4, r-5]", rounds)
	}

	tlRes, err := cli.GetTimelineIndex(ctx, connect.NewRequest(&conversationsv1.GetTimelineIndexRequest{
		ConversationId: forkID,
	}))
	if err != nil || len(tlRes.Msg.GetRounds()) != 2 {
		t.Fatalf("timeline ticks = %d, err=%v, want 2", len(tlRes.Msg.GetRounds()), err)
	}

	// Verify packfile blob integrity for retained round r-4.
	evsRes, err := cli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: forkID,
		RoundId:        "r-4",
		Page:           &commonv1.PageRequest{Limit: 20},
	}))
	if err != nil {
		t.Fatalf("GetRoundEvents r-4: %v", err)
	}
	var r4BlobID string
	for _, ev := range evsRes.Msg.GetEvents() {
		if ev.GetId() == "tool-4" {
			r4BlobID = ev.GetRawOutputBlob().GetBlobId()
		}
	}
	if r4BlobID == "" {
		t.Fatalf("tool-4 missing RawOutputBlob in fork: %+v", evsRes.Msg.GetEvents())
	}
	zeroOff := uint64(0)
	blobRes, err := cli.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		ConversationId: forkID,
		BlobId:         r4BlobID,
		AfterOffset:    &zeroOff,
		MaxBytes:       1024,
	}))
	if err != nil || !strings.HasPrefix(blobRes.Msg.GetText(), "BLOB-SECRET-ROUND-4:") {
		t.Fatalf("ReadConversationBlob r-4 = %q, err=%v", blobRes.Msg.GetText(), err)
	}

	// Verify artifacts filtered strictly to retained rounds [r-4, r-5].
	artsRes, err := cli.ListArtifacts(ctx, connect.NewRequest(&conversationsv1.ListArtifactsRequest{
		ConversationId: forkID,
	}))
	if err != nil {
		t.Fatalf("ListArtifacts fork: %v", err)
	}
	if len(artsRes.Msg.GetItems()) != 1 || artsRes.Msg.GetItems()[0].GetName() != "art-r4.txt" {
		t.Fatalf("fork artifacts = %+v, want only art-r4.txt", artsRes.Msg.GetItems())
	}

	// 3. Orthogonal composition: up_to_round_id = "r-4" + keep_last_n_rounds = 2 -> retains exact [r-3, r-4].
	orthoRes, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "conv-5",
		UpToRoundId:          "r-4",
		KeepLastNRounds:      &keep2,
	}))
	if err != nil {
		t.Fatalf("ForkConversation upTo=r-4 keep=2: %v", err)
	}
	orthoID := orthoRes.Msg.GetConversation().GetId()
	orthoConv := waitForForkReady(t, ctx, cli, orthoID)
	if orthoConv.GetRoundCount() != 2 {
		t.Fatalf("ortho round_count = %d, want 2", orthoConv.GetRoundCount())
	}
	orthoRounds, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: orthoID,
	}))
	if err != nil {
		t.Fatalf("ListRounds ortho: %v", err)
	}
	if got := orthoRounds.Msg.GetRounds(); len(got) != 2 || got[0].GetRoundId() != "r-3" || got[1].GetRoundId() != "r-4" {
		t.Fatalf("ortho retained rounds = %+v, want [r-3, r-4]", got)
	}

	// 4. keep_last_n_rounds larger than source round count retains all 5 rounds without error.
	keep99 := int32(99)
	allRes, err := cli.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "conv-5",
		KeepLastNRounds:      &keep99,
	}))
	if err != nil {
		t.Fatalf("ForkConversation keep=99: %v", err)
	}
	allConv := waitForForkReady(t, ctx, cli, allRes.Msg.GetConversation().GetId())
	if allConv.GetRoundCount() != 5 {
		t.Fatalf("keep=99 round_count = %d, want 5", allConv.GetRoundCount())
	}
}
