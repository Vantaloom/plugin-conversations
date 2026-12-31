package service_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/service"
	"vantaloom.dev/plugins/conversations/conversations/store"
	"vantaloom.dev/plugins/conversations/conversations/stressgen"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/transport"
)

func setupTestServer(t *testing.T, opts store.Options) (*service.Handler, conversationsv1connect.ConversationsServiceClient, func()) {
	t.Helper()
	if opts.RootDir == "" {
		opts.RootDir = t.TempDir()
	}
	h, err := service.NewHandler(opts)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	mux := http.NewServeMux()
	path, httpHandler := conversationsv1connect.NewConversationsServiceHandler(h, transport.DefaultHandlerOptions()...)
	mux.Handle(path, httpHandler)
	srv := httptest.NewServer(mux)

	cli := conversationsv1connect.NewConversationsServiceClient(srv.Client(), srv.URL, transport.DefaultConnectOptions()...)
	cleanup := func() {
		srv.Close()
		_ = h.Close()
	}
	return h, cli, cleanup
}

func TestRemoteCreateKeepsConversationLocalOnHostAfterRestart(t *testing.T) {
	ctx := context.Background()
	opts := store.Options{RootDir: t.TempDir(), NodeID: "host-canonical"}
	_, host, stop := setupTestServer(t, opts)
	func() {
		defer stop()
		req := connect.NewRequest(&conversationsv1.CreateConversationRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "caller-alias"},
			ConversationId: "host-session",
			Title:          "Report",
		})
		req.Header().Set("X-Vantaloom-Node-Id", "caller-alias")
		created, err := host.CreateConversation(ctx, req)
		if err != nil || created.Msg.Conversation.GetNodeId() != "" {
			t.Fatalf("create: %v %v", created, err)
		}
		_, err = host.PutArtifact(ctx, connect.NewRequest(&conversationsv1.PutArtifactRequest{
			ConversationId: "host-session",
			ArtifactId:     "report",
			Kind:           "html",
			Name:           "报告",
			MimeType:       "text/html",
			Data:           []byte("<h1>Report</h1>"),
		}))
		if err != nil {
			t.Fatal(err)
		}
	}()
	_, restarted, cleanup := setupTestServer(t, opts)
	defer cleanup()
	list, err := restarted.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{FilterNodeId: "local"}))
	if err != nil || len(list.Msg.Items) != 1 || list.Msg.Items[0].GetId() != "host-session" || list.Msg.Items[0].GetNodeId() != "" {
		t.Fatalf("local directory after restart: %v %v", list, err)
	}
	report, err := restarted.GetArtifact(ctx, connect.NewRequest(&conversationsv1.GetArtifactRequest{
		ConversationId: "host-session", ArtifactId: "report", IncludeContent: true,
	}))
	if err != nil || report.Msg.Text != "<h1>Report</h1>" {
		t.Fatalf("local artifact after restart: %v %v", report, err)
	}
}

// buildMinimalPNG Header (1x1 or WxH PNG header bytes for zero-decode dimension sniffing)
func buildMinimalPNG(w, h uint32) []byte {
	buf := make([]byte, 33)
	copy(buf[0:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	binary.BigEndian.PutUint32(buf[8:12], 13)
	copy(buf[12:16], "IHDR")
	binary.BigEndian.PutUint32(buf[16:20], w)
	binary.BigEndian.PutUint32(buf[20:24], h)
	buf[24] = 8
	buf[25] = 6
	return buf
}

func TestConversationsFullLifecyclePackfileBlobsQueueCASAndArtifacts(t *testing.T) {
	ctx := context.Background()
	_, cli, cleanup := setupTestServer(t, store.Options{})
	defer cleanup()

	// 1. Watch stream receives deltas cleanly
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	stream, err := cli.WatchConversations(watchCtx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{}))
	if err != nil {
		t.Fatalf("WatchConversations: %v", err)
	}
	deltaCh := make(chan *conversationsv1.WatchConversationsResponse, 64)
	go func() {
		for stream.Receive() {
			deltaCh <- stream.Msg()
		}
	}()

	// 2. Folder creation & Conversation auto-creation via SendMessage with bare \r and \r\n normalization
	fRes, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId: "f-arch",
		Name:     "架构核心\r\n测试",
	}))
	if err != nil {
		t.Fatalf("UpsertFolder: %v", err)
	}
	if fRes.Msg.GetFolder().GetName() != "架构核心\n测试" {
		t.Fatalf("expected LF normalized folder name, got %q", fRes.Msg.GetFolder().GetName())
	}

	// Upload PNG attachment -> verify zero-decode ImageDimensions
	attRes, err := cli.UploadAttachment(ctx, connect.NewRequest(&conversationsv1.UploadAttachmentRequest{
		ConversationId: "conv-alpha",
		Name:           "screen.png",
		MimeType:       "image/png",
		Data:           buildMinimalPNG(1920, 1080),
	}))
	if err != nil {
		t.Fatalf("UploadAttachment: %v", err)
	}
	if attRes.Msg.GetAttachment().GetImageDimensions().GetWidth() != 1920 ||
		attRes.Msg.GetAttachment().GetImageDimensions().GetHeight() != 1080 {
		t.Fatalf("unexpected image dimensions: %+v", attRes.Msg.GetAttachment().GetImageDimensions())
	}

	// Send user message with bare \r and \r\n + idempotency key
	sendReq := &conversationsv1.SendMessageRequest{
		Meta:           &commonv1.CommandMeta{CommandId: "cmd-send-1"},
		ConversationId: "conv-alpha",
		Text:           "第一行\r\n第二行孤立回车\r第三行",
		Attachments:    []*conversationsv1.ConversationAttachment{attRes.Msg.GetAttachment()},
	}
	sRes1, err := cli.SendMessage(ctx, connect.NewRequest(sendReq))
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	sRes2, err := cli.SendMessage(ctx, connect.NewRequest(sendReq))
	if err != nil {
		t.Fatalf("SendMessage retry: %v", err)
	}
	if sRes1.Msg.GetUserEvent().GetId() != sRes2.Msg.GetUserEvent().GetId() {
		t.Fatalf("idempotency broken: %s != %s", sRes1.Msg.GetUserEvent().GetId(), sRes2.Msg.GetUserEvent().GetId())
	}
	if strings.ContainsRune(sRes1.Msg.GetUserEvent().GetTitle(), '\r') {
		t.Fatalf("found bare CR in normalized title: %q", sRes1.Msg.GetUserEvent().GetTitle())
	}

	// 3. Append a >200KiB multi-chunk UTF-8 CJK shell output tool event + streaming assistant reply -> patch -> final_flush
	var bigLog strings.Builder
	for i := range 3500 {
		fmt.Fprintf(&bigLog, "[%04d] 编译模块 vantaloom/store 第 %d 行：多字节中文边界测试 🚀\r\n", i, i)
	}
	appTool, err := cli.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-alpha",
		Event: &conversationsv1.ConversationEventItem{
			Id:          "tool-big-1",
			Kind:        "tool",
			ActionLabel: "运行",
			Title:       "go test -race ./...",
			Status:      "done",
			Tokens:      512,
		},
		FullDetail: bigLog.String(),
	}))
	if err != nil {
		t.Fatalf("AppendConversationEvent tool: %v", err)
	}
	blobID := appTool.Msg.GetEvent().GetDetailBlob().GetBlobId()
	if blobID == "" {
		t.Fatalf("expected >200KiB tool output to offload into blobs.pack")
	}

	// Slice middle window of multi-chunk zstd blob and verify UTF-8 validity & zero \r!
	afterOff := uint64(70001) // deliberately land mid-UTF8 CJK sequence!
	sliceRes, err := cli.ReadConversationBlob(ctx, connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
		ConversationId: "conv-alpha",
		EventId:        "tool-big-1",
		AfterOffset:    &afterOff,
		MaxBytes:       8192,
	}))
	if err != nil {
		t.Fatalf("ReadConversationBlob: %v", err)
	}
	if !utf8.ValidString(sliceRes.Msg.GetText()) {
		t.Fatalf("ReadConversationBlob returned invalid split UTF-8!")
	}
	if strings.ContainsRune(sliceRes.Msg.GetText(), '\r') {
		t.Fatalf("ReadConversationBlob contained unnormalized CR!")
	}
	if !sliceRes.Msg.GetHasEarlier() || !sliceRes.Msg.GetHasMore() {
		t.Fatalf("expected HasEarlier=true and HasMore=true on middle slice, got %+v", sliceRes.Msg)
	}

	// Append streaming assistant reply, patch tokens in-memory, then final_flush!
	_, err = cli.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
		ConversationId: "conv-alpha",
		Event: &conversationsv1.ConversationEventItem{
			Id:          "asst-1",
			Kind:        "assistant",
			Title:       "正在分析",
			IsStreaming: true,
			ModelLabel:  "Opus 5.5",
		},
	}))
	if err != nil {
		t.Fatalf("Append streaming assistant: %v", err)
	}
	chunk := "，全部测试已通过！"
	doneStream := false
	tok := uint64(1024)
	pRes, err := cli.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "conv-alpha",
		EventId:        "asst-1",
		AppendTitle:    &chunk,
		IsStreaming:    &doneStream,
		Tokens:         &tok,
		FinalFlush:     true,
	}))
	if err != nil {
		t.Fatalf("PatchConversationEvent: %v", err)
	}
	if pRes.Msg.GetEvent().GetTitle() != "正在分析，全部测试已通过！" {
		t.Fatalf("unexpected patched title: %q", pRes.Msg.GetEvent().GetTitle())
	}

	// 4. Verify Queue CAS & Nudge
	qRes1, err := cli.SetPromptQueue(ctx, connect.NewRequest(&conversationsv1.SetPromptQueueRequest{
		ConversationId: "conv-alpha",
		Queued: []*conversationsv1.QueuedPromptItem{
			{Id: "q-1", Content: "排队消息一"},
			{Id: "q-2", Content: "插话消息二"},
		},
	}))
	if err != nil {
		t.Fatalf("SetPromptQueue: %v", err)
	}
	// Stale CAS revision must fail with CodeAborted
	_, casErr := cli.SetPromptQueue(ctx, connect.NewRequest(&conversationsv1.SetPromptQueueRequest{
		ConversationId:        "conv-alpha",
		ExpectedQueueRevision: qRes1.Msg.GetQueueRevision() + 99,
		Queued:                nil,
	}))
	if connect.CodeOf(casErr) != connect.CodeAborted {
		t.Fatalf("expected CodeAborted on CAS mismatch, got %v", casErr)
	}
	nudgeRes, err := cli.NudgeQueuedMessage(ctx, connect.NewRequest(&conversationsv1.NudgeQueuedMessageRequest{
		ConversationId: "conv-alpha",
		MessageId:      "q-2",
	}))
	if err != nil {
		t.Fatalf("NudgeQueuedMessage: %v", err)
	}
	if len(nudgeRes.Msg.GetQueued()) != 1 || nudgeRes.Msg.GetQueued()[0].GetId() != "q-1" {
		t.Fatalf("unexpected remaining queue after nudge: %+v", nudgeRes.Msg.GetQueued())
	}

	// 5. Verify Artifacts storage & retrieval
	putArt, err := cli.PutArtifact(ctx, connect.NewRequest(&conversationsv1.PutArtifactRequest{
		ConversationId: "conv-alpha",
		ArtifactId:     "art-1",
		Name:           "benchmark-report.md",
		Kind:           "report",
		MimeType:       "text/markdown",
		Summary:        "三端压测报告摘要",
		Data:           []byte("# Benchmark\r\nAll green!"),
	}))
	if err != nil {
		t.Fatalf("PutArtifact: %v", err)
	}
	if putArt.Msg.GetArtifact().GetName() != "benchmark-report.md" {
		t.Fatalf("unexpected artifact: %+v", putArt.Msg.GetArtifact())
	}
	getArt, err := cli.GetArtifact(ctx, connect.NewRequest(&conversationsv1.GetArtifactRequest{
		ConversationId: "conv-alpha",
		ArtifactId:     "art-1",
		IncludeContent: true,
	}))
	if err != nil {
		t.Fatalf("GetArtifact: %v", err)
	}
	if getArt.Msg.GetText() != "# Benchmark\nAll green!" {
		t.Fatalf("expected LF normalized artifact markdown, got %q", getArt.Msg.GetText())
	}

	select {
	case <-deltaCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for WatchConversations delta")
	}
}

func TestExtreme5000Rounds500kToolCallsColdBootUnder30msAndLowRSS(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 500k tool calls benchmark in -short mode")
	}
	rootDir := t.TempDir()

	// Phase 1: Seed 5,000 rounds / ~500,000 tool calls ("extreme" preset: rounds=5000, toolsPerRound=100)
	seedEng, err := store.OpenEngine(store.Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine seed: %v", err)
	}
	t0 := time.Now()
	totalEvs, err := stressgen.SeedConversationToDisk(seedEng, stressgen.ScaleConfig{
		ConversationID: "pc-extreme",
		Title:          "5000轮 50w 工具调用实测",
		Rounds:         5000,
		ToolsPerRound:  100,
		OutputLines:    60,
		Fuzz:           false,
	})
	if err != nil {
		t.Fatalf("SeedConversationToDisk: %v", err)
	}
	seedElapsed := time.Since(t0)
	_ = seedEng.Close()
	t.Logf("[Extreme Seed] Wrote 5,000 rounds / %d events to JSONL+Packfile+rounds.idx in %v", totalEvs, seedElapsed)

	// Verify pure-text grep-ability of events-0000.jsonl (D-21 requirement!)
	seg0 := filepath.Join(seedEng.ConvDir("pc-extreme"), "events-0000.jsonl")
	headBuf := make([]byte, 512)
	f, err := os.Open(seg0)
	if err != nil {
		t.Fatalf("open events-0000.jsonl: %v", err)
	}
	n, _ := f.Read(headBuf)
	_ = f.Close()
	if !bytes.Contains(headBuf[:n], []byte(`"id":"s0-u"`)) {
		t.Fatalf("D-21 violation: events-0000.jsonl is not human-grep-able JSONL: %s", string(headBuf[:n]))
	}

	// Phase 2: Cold-boot a brand new Engine & measure first-screen ListRounds + GetTimelineIndex + AROUND jump!
	runtime.GC()
	var mBefore runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup()

	ctx := context.Background()

	// Cold First Screen: ListRounds (latest 60 rounds)
	coldStart := time.Now()
	lrRes, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "pc-extreme",
		Page: &commonv1.PageRequest{
			Limit:     60,
			Direction: commonv1.PageDirection_PAGE_DIRECTION_BACKWARD,
		},
	}))
	firstScreenElapsed := time.Since(coldStart)
	if err != nil {
		t.Fatalf("ListRounds cold: %v", err)
	}
	if lrRes.Msg.GetPageMeta().GetTotalCount() != 5000 || len(lrRes.Msg.GetRounds()) != 60 {
		t.Fatalf("unexpected ListRounds result: total=%d len=%d", lrRes.Msg.GetPageMeta().GetTotalCount(), len(lrRes.Msg.GetRounds()))
	}

	// Timeline Index: all 5,000 rounds
	tlStart := time.Now()
	tlRes, err := cli.GetTimelineIndex(ctx, connect.NewRequest(&conversationsv1.GetTimelineIndexRequest{
		ConversationId: "pc-extreme",
	}))
	tlElapsed := time.Since(tlStart)
	if err != nil {
		t.Fatalf("GetTimelineIndex: %v", err)
	}
	if len(tlRes.Msg.GetRounds()) != 5000 {
		t.Fatalf("expected 5,000 timeline ticks, got %d", len(tlRes.Msg.GetRounds()))
	}

	// O(1) `around: roundId` jump to middle round #2500!
	jumpStart := time.Now()
	aroundRes, err := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "pc-extreme",
		Page: &commonv1.PageRequest{
			Limit:     40,
			Direction: commonv1.PageDirection_PAGE_DIRECTION_AROUND,
			AroundId:  "s2500-u",
		},
	}))
	jumpElapsed := time.Since(jumpStart)
	if err != nil {
		t.Fatalf("ListRounds AROUND: %v", err)
	}
	found2500 := false
	for _, r := range aroundRes.Msg.GetRounds() {
		if r.GetRoundId() == "s2500-u" {
			found2500 = true
			break
		}
	}
	if !found2500 {
		t.Fatalf("AROUND jump did not include target round s2500-u")
	}

	// On-demand expand single round #2500
	expStart := time.Now()
	evRes, err := cli.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "pc-extreme",
		RoundId:        "s2500-u",
	}))
	expElapsed := time.Since(expStart)
	if err != nil {
		t.Fatalf("GetRoundEvents: %v", err)
	}

	runtime.GC()
	var mAfter runtime.MemStats
	runtime.ReadMemStats(&mAfter)
	heapDeltaMB := float64(int64(mAfter.HeapAlloc)-int64(mBefore.HeapAlloc)) / (1024 * 1024)
	if heapDeltaMB < 0 {
		heapDeltaMB = float64(mAfter.HeapInuse) / (1024 * 1024)
	}

	t.Logf("[Extreme 5000r / %d ev] Cold FirstScreen=%v (<30ms gate) | TimelineIndex(5000)=%v | AroundJump=%v | ExpandRound(%d ev)=%v | HeapInuse=%.2f MB (<150MB gate)",
		totalEvs, firstScreenElapsed, tlElapsed, jumpElapsed, len(evRes.Msg.GetEvents()), expElapsed, float64(mAfter.HeapInuse)/(1024*1024))

	firstScreenLimit := 30 * time.Millisecond
	if raceDetectorActive {
		// Go ThreadSanitizer (-race) instruments every byte access with ~15x-20x slowdown; real non-TSan is ~3.5ms.
		firstScreenLimit = 250 * time.Millisecond
	}
	if firstScreenElapsed > firstScreenLimit {
		t.Fatalf("FirstScreen exceeded %v gate: %v", firstScreenLimit, firstScreenElapsed)
	}
	if mAfter.HeapInuse > 150*1024*1024 {
		t.Fatalf("HeapInuse exceeded 150MB gate: %.2f MB", float64(mAfter.HeapInuse)/(1024*1024))
	}
}

func TestTightFDWatermarkAcrossManySessionsZeroEMFILE(t *testing.T) {
	ctx := context.Background()
	// Deliberately clamp FDPoolCapacity to 16 and ActiveCacheLimit to 8 to simulate tight macOS/Linux ulimit -n!
	h, cli, cleanup := setupTestServer(t, store.Options{
		FDPoolCapacity:   16,
		ActiveCacheLimit: 8,
	})
	defer cleanup()

	const sessionCount = 600
	for i := range sessionCount {
		cid := fmt.Sprintf("sess-%04d", i)
		if _, err := cli.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			ConversationId: cid,
			Text:           fmt.Sprintf("Session %d message", i),
		})); err != nil {
			t.Fatalf("SendMessage %d: %v", i, err)
		}
	}

	// Verify ListConversations totalCount pagination
	listRes, err := cli.ListConversations(ctx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
		Page: &commonv1.PageRequest{Limit: 50},
	}))
	if err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	if listRes.Msg.GetPageMeta().GetTotalCount() != sessionCount || len(listRes.Msg.GetItems()) != 50 {
		t.Fatalf("unexpected ListConversations page: total=%d len=%d", listRes.Msg.GetPageMeta().GetTotalCount(), len(listRes.Msg.GetItems()))
	}

	// Hammer all 600 sessions across 32 concurrent workers while asserting FDPool never exceeds 16!
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for w := range 32 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w+1), 99))
			for range 40 {
				cid := fmt.Sprintf("sess-%04d", rng.IntN(sessionCount))
				if _, rErr := cli.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
					ConversationId: cid,
					Page:           &commonv1.PageRequest{Limit: 10},
				})); rErr != nil {
					errCh <- rErr
					return
				}
				if active := h.Engine().FDPool().ActiveCount(); active > 16 {
					errCh <- fmt.Errorf("FDPool exceeded cap 16: got %d", active)
					return
				}
			}
		})
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent tight-FD stress error: %v", e)
	}
}

func TestChaos100xKill9CorruptTailAndConcurrentPreadZeroSIGBUS(t *testing.T) {
	rootDir := t.TempDir()
	ctx := context.Background()

	// Seed initial valid 5 rounds
	eng, err := store.OpenEngine(store.Options{RootDir: rootDir})
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	for i := range 5 {
		if _, _, _, sErr := eng.SendMessage(&conversationsv1.SendMessageRequest{
			ConversationId: "chaos-conv",
			Text:           fmt.Sprintf("Valid round %d", i),
		}); sErr != nil {
			t.Fatalf("SendMessage: %v", sErr)
		}
	}
	convDir := eng.ConvDir("chaos-conv")
	_ = eng.Close()

	// Run 100 iterations of simulated SIGKILL corrupt tails + corrupt/missing rounds.idx!
	rng := rand.New(rand.NewPCG(20261206, 777))
	corruptPayloads := [][]byte{
		[]byte(`{"id":"half-written","seq":999,"kind":"tool","title":"unterminated`),
		[]byte(`{"id":`),
		{0x00, 0xff, 0xfe, 0x88, '{', '"'},
		[]byte("NOT_JSON_AT_ALL_WITHOUT_NEWLINE"),
		[]byte("CORRUPT_LINE_WITH_NEWLINE\n"),
	}

	for iter := range 100 {
		seg0 := filepath.Join(convDir, "events-0000.jsonl")
		f, oErr := os.OpenFile(seg0, os.O_WRONLY|os.O_APPEND, 0o644)
		if oErr != nil {
			t.Fatalf("iter %d open seg0: %v", iter, oErr)
		}
		_, _ = f.Write(corruptPayloads[rng.IntN(len(corruptPayloads))])
		_ = f.Close()

		// Randomly corrupt or delete rounds.idx as well!
		idxFile := filepath.Join(convDir, "rounds.idx")
		switch iter % 3 {
		case 0:
			_ = os.Remove(idxFile)
		case 1:
			_ = os.WriteFile(idxFile, []byte("VTLRI002_TRUNCATED_GARBAGE"), 0o644)
		case 2:
			if raw, rErr := os.ReadFile(idxFile); rErr == nil && len(raw) > 20 {
				raw[20] ^= 0xff // flip byte to corrupt CRC/offset
				_ = os.WriteFile(idxFile, raw, 0o644)
			}
		}

		// Reopen Engine while firing concurrent pread readers -> must heal tail cleanly with 0 panic / 0 SIGBUS!
		reEng, rErr := store.OpenEngine(store.Options{RootDir: rootDir})
		if rErr != nil {
			t.Fatalf("iter %d reopen failed: %v", iter, rErr)
		}

		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				_, _ = reEng.GetTimelineIndex("chaos-conv")
				_, _, _, _, _ = reEng.ListRounds(&conversationsv1.ListRoundsRequest{
					ConversationId: "chaos-conv",
					Page:           &commonv1.PageRequest{Limit: 20},
				})
			})
		}
		wg.Wait()

		ticks, tErr := reEng.GetTimelineIndex("chaos-conv")
		if tErr != nil {
			_ = reEng.Close()
			t.Fatalf("iter %d GetTimelineIndex after heal: %v", iter, tErr)
		}
		expectedRounds := 5 + iter/10
		if len(ticks) != expectedRounds {
			_ = reEng.Close()
			t.Fatalf("iter %d expected %d committed rounds after heal, got %d", iter, expectedRounds, len(ticks))
		}
		if iter%10 == 9 {
			if _, _, _, sErr := reEng.SendMessage(&conversationsv1.SendMessageRequest{
				ConversationId: "chaos-conv",
				Text:           fmt.Sprintf("Committed round after iter %d", iter),
			}); sErr != nil {
				_ = reEng.Close()
				t.Fatalf("iter %d SendMessage after heal: %v", iter, sErr)
			}
		}
		_ = reEng.Close()
	}
	_ = ctx
}

func TestColdStartHistoricalPatchTagsTruncateAndFork(t *testing.T) {
	rootDir := t.TempDir()
	ctx := context.Background()

	// Phase 1: Seed 3 rounds, each with a user lead event + tool mid event + assistant final event
	_, cli1, cleanup1 := setupTestServer(t, store.Options{RootDir: rootDir})
	var roundIDs []string
	var toolIDs []string
	var asstIDs []string
	for i := range 3 {
		sRes, err := cli1.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
			ConversationId: "edit-conv",
			Text:           fmt.Sprintf("Round %d prompt", i+1),
		}))
		if err != nil {
			cleanup1()
			t.Fatalf("SendMessage %d: %v", i, err)
		}
		roundIDs = append(roundIDs, sRes.Msg.GetUserEvent().GetId())
		toolID := fmt.Sprintf("tool-r%d", i+1)
		toolIDs = append(toolIDs, toolID)
		if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "edit-conv",
			Event: &conversationsv1.ConversationEventItem{
				Id:     toolID,
				Kind:   "tool",
				Title:  fmt.Sprintf("Tool call %d", i+1),
				Status: "done",
			},
		})); err != nil {
			cleanup1()
			t.Fatalf("AppendConversationEvent tool %d: %v", i, err)
		}
		asstID := fmt.Sprintf("asst-r%d", i+1)
		asstIDs = append(asstIDs, asstID)
		if _, err := cli1.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			ConversationId: "edit-conv",
			Event: &conversationsv1.ConversationEventItem{
				Id:    asstID,
				Kind:  "assistant",
				Title: fmt.Sprintf("Assistant reply %d", i+1),
			},
		})); err != nil {
			cleanup1()
			t.Fatalf("AppendConversationEvent %d: %v", i, err)
		}
	}
	cleanup1()

	// Phase 2: Cold-restart server (active.byID is completely empty!)
	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	// 2a. Patch historical Round 1's LeadEvent, MidEvent (tool), AND FinalEvent (assistant) after cold restart
	editedPrompt := "Round 1 prompt (edited after cold start)"
	if _, err := cli2.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "edit-conv",
		EventId:        roundIDs[0],
		Title:          &editedPrompt,
		FinalFlush:     true,
	})); err != nil {
		t.Fatalf("cold-start PatchConversationEvent lead: %v", err)
	}
	editedTool := "Tool call 1 (patched mid-event)"
	if _, err := cli2.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "edit-conv",
		EventId:        toolIDs[0],
		Title:          &editedTool,
		FinalFlush:     true,
	})); err != nil {
		t.Fatalf("cold-start PatchConversationEvent tool mid: %v", err)
	}
	editedReply := "Assistant reply 1 (patched in historical span)"
	if _, err := cli2.PatchConversationEvent(ctx, connect.NewRequest(&conversationsv1.PatchConversationEventRequest{
		ConversationId: "edit-conv",
		EventId:        asstIDs[0],
		Title:          &editedReply,
		FinalFlush:     true,
	})); err != nil {
		t.Fatalf("cold-start PatchConversationEvent final: %v", err)
	}

	// Verify Round 1 summary reflects patched Lead + Final, Round 1 mid-events reflect patched Tool, and Round 3 span is clean!
	roundsRes, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: "edit-conv",
		Page:           &commonv1.PageRequest{Limit: 10},
	}))
	if err != nil {
		t.Fatalf("ListRounds: %v", err)
	}
	if len(roundsRes.Msg.GetRounds()) != 3 ||
		roundsRes.Msg.GetRounds()[0].GetLeadEvent().GetTitle() != editedPrompt ||
		roundsRes.Msg.GetRounds()[0].GetFinalReply().GetTitle() != editedReply {
		t.Fatalf("unexpected r1 summary after historical patch: %+v", roundsRes.Msg.GetRounds()[0])
	}
	r1Ev, err := cli2.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "edit-conv",
		RoundId:        roundIDs[0],
	}))
	if err != nil {
		t.Fatalf("GetRoundEvents r1: %v", err)
	}
	if len(r1Ev.Msg.GetEvents()) != 1 || r1Ev.Msg.GetEvents()[0].GetTitle() != editedTool {
		t.Fatalf("unexpected r1 mid-events after historical patch: %+v", r1Ev.Msg.GetEvents())
	}
	r3Ev, err := cli2.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		ConversationId: "edit-conv",
		RoundId:        roundIDs[2],
	}))
	if err != nil {
		t.Fatalf("GetRoundEvents r3: %v", err)
	}
	if len(r3Ev.Msg.GetEvents()) != 1 || r3Ev.Msg.GetEvents()[0].GetId() != toolIDs[2] {
		t.Fatalf("r3 span polluted by historical patch: %+v", r3Ev.Msg.GetEvents())
	}

	// 2b. UpsertTag (create + attach + rename) & DeleteTag + UpdateConversation CAS
	if _, err := cli2.UpsertTag(ctx, connect.NewRequest(&conversationsv1.UpsertTagRequest{
		Tag: "架构重构",
	})); err != nil {
		t.Fatalf("UpsertTag create: %v", err)
	}
	updRes, err := cli2.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		ConversationId: "edit-conv",
		Tags:           []string{"架构重构"},
		ReplaceTags:    true,
	}))
	if err != nil {
		t.Fatalf("UpdateConversation tags: %v", err)
	}
	// Stale expected_revision must fail with CodeAborted
	_, staleErr := cli2.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{ExpectedRevision: updRes.Msg.GetConversation().GetRevision() + 50},
		ConversationId: "edit-conv",
		Title:          new("should-abort"),
	}))
	if connect.CodeOf(staleErr) != connect.CodeAborted {
		t.Fatalf("expected CodeAborted on UpdateConversation CAS mismatch, got %v", staleErr)
	}
	// Rename tag across catalog & conversation
	if _, err := cli2.UpsertTag(ctx, connect.NewRequest(&conversationsv1.UpsertTagRequest{
		Tag:         "Cordis纯化",
		PreviousTag: "架构重构",
	})); err != nil {
		t.Fatalf("UpsertTag rename: %v", err)
	}
	gotConv, err := cli2.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		ConversationId: "edit-conv",
	}))
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if len(gotConv.Msg.GetConversation().GetTags()) != 1 || gotConv.Msg.GetConversation().GetTags()[0] != "Cordis纯化" {
		t.Fatalf("expected renamed tag on conversation, got %+v", gotConv.Msg.GetConversation().GetTags())
	}

	// 2c. ForkConversation up to Round 2
	forkRes, err := cli2.ForkConversation(ctx, connect.NewRequest(&conversationsv1.ForkConversationRequest{
		SourceConversationId: "edit-conv",
		UpToRoundId:          roundIDs[1],
		NewTitle:             "分支会话",
	}))
	if err != nil {
		t.Fatalf("ForkConversation: %v", err)
	}
	forkID := forkRes.Msg.GetConversation().GetId()
	forkRounds, err := cli2.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		ConversationId: forkID,
		Page:           &commonv1.PageRequest{Limit: 20},
	}))
	if err != nil {
		t.Fatalf("ListRounds fork: %v", err)
	}
	if len(forkRounds.Msg.GetRounds()) != 2 {
		t.Fatalf("expected 2 rounds in forked conversation, got %d", len(forkRounds.Msg.GetRounds()))
	}

	// 2d. DeleteTag removes tag from catalog and conversations
	if _, err := cli2.DeleteTag(ctx, connect.NewRequest(&conversationsv1.DeleteTagRequest{
		Tag: "Cordis纯化",
	})); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}

	// 2e. TruncateAfterRound (inclusive=true recalls Round 2 & Round 3, leaving only Round 1)
	truncRes, err := cli2.TruncateAfterRound(ctx, connect.NewRequest(&conversationsv1.TruncateAfterRoundRequest{
		ConversationId: "edit-conv",
		RoundId:        roundIDs[1],
		Inclusive:      true,
	}))
	if err != nil {
		t.Fatalf("TruncateAfterRound: %v", err)
	}
	if truncRes.Msg.GetConversation().GetRoundCount() != 1 {
		t.Fatalf("expected 1 remaining round after inclusive recall of r2, got %d", truncRes.Msg.GetConversation().GetRoundCount())
	}
}

func TestNestedFoldersCycleGuardAndChildPromotion(t *testing.T) {
	rootDir := t.TempDir()
	ctx := context.Background()

	_, cli, cleanup := setupTestServer(t, store.Options{RootDir: rootDir})

	parentZero := ""
	f1Res, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId:       "fld-root",
		Name:           "根文件夹",
		ParentFolderId: &parentZero,
	}))
	if err != nil {
		t.Fatalf("UpsertFolder root: %v", err)
	}
	if f1Res.Msg.GetFolder().GetParentFolderId() != "" {
		t.Fatalf("expected root parent_folder_id empty, got %q", f1Res.Msg.GetFolder().GetParentFolderId())
	}

	parentRoot := "fld-root"
	f2Res, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId:       "fld-child",
		Name:           "子文件夹",
		ParentFolderId: &parentRoot,
	}))
	if err != nil {
		t.Fatalf("UpsertFolder child: %v", err)
	}
	if f2Res.Msg.GetFolder().GetParentFolderId() != "fld-root" {
		t.Fatalf("expected child parent_folder_id=fld-root, got %q", f2Res.Msg.GetFolder().GetParentFolderId())
	}

	parentChild := "fld-child"
	if _, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId:       "fld-grand",
		Name:           "孙文件夹",
		ParentFolderId: &parentChild,
	})); err != nil {
		t.Fatalf("UpsertFolder grandchild: %v", err)
	}

	// Cycle guard: moving fld-root under fld-grand must fail with InvalidArgument
	parentGrand := "fld-grand"
	if _, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId:       "fld-root",
		Name:           "根文件夹",
		ParentFolderId: &parentGrand,
	})); err == nil {
		t.Fatalf("expected cycle error when nesting fld-root under its descendant fld-grand")
	}

	// Self-parenting must also fail
	if _, err := cli.UpsertFolder(ctx, connect.NewRequest(&conversationsv1.UpsertFolderRequest{
		FolderId:       "fld-root",
		Name:           "根文件夹",
		ParentFolderId: &parentRoot,
	})); err == nil {
		t.Fatalf("expected cycle error when parenting folder to itself")
	}

	cleanup()

	// Cold reboot persistence + child folder promotion on DeleteFolder
	_, cli2, cleanup2 := setupTestServer(t, store.Options{RootDir: rootDir})
	defer cleanup2()

	if _, err := cli2.DeleteFolder(ctx, connect.NewRequest(&conversationsv1.DeleteFolderRequest{
		FolderId: "fld-child",
	})); err != nil {
		t.Fatalf("DeleteFolder fld-child: %v", err)
	}

	foldersRes, err := cli2.ListFoldersAndTags(ctx, connect.NewRequest(&conversationsv1.ListFoldersAndTagsRequest{}))
	if err != nil {
		t.Fatalf("ListFoldersAndTags: %v", err)
	}
	byID := make(map[string]string)
	for _, f := range foldersRes.Msg.GetFolders() {
		byID[f.GetId()] = f.GetParentFolderId()
	}
	if _, exists := byID["fld-child"]; exists {
		t.Fatalf("expected fld-child to be deleted")
	}
	if byID["fld-grand"] != "fld-root" {
		t.Fatalf("expected fld-grand to be promoted to fld-root, got %q", byID["fld-grand"])
	}
}
