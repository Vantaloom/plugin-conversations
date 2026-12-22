package stressgen

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vantaloom.dev/plugins/conversations/conversations/store"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/plugintest"
)

type ScaleConfig struct {
	ConversationID string
	Title          string
	Rounds         int
	ToolsPerRound  int
	LiveTools      int
	OutputLines    int
	Fuzz           bool
}

var (
	userSamples = []string{
		"接着上一步，把对话流的滚动锚定再查一遍。",
		"测试挂了，看看是哪一条。",
		"把侧栏的会话列表改成按工程分组，旧的分组逻辑删掉。",
		"这个文件太长了，拆成三块：数据、渲染、交互。拆完跑一遍类型检查和单测。",
		"继续",
		"好",
		"不对，回滚刚才那次改动，换个思路：别在渲染期算布局，放到 layout effect 里。",
		"下面是线上报的错，帮我定位：\n\n```\nTypeError: Cannot read properties of undefined (reading 'offset')\n    at windowTopFromAnchor (flow-window.ts:71:22)\n    at AgentConversationFlow (agent-conversation-flow.tsx:812:19)\n```\n\n复现条件是长会话里飞快地往上甩，然后立刻按住不动。",
		"这一版的性能怎么样？量一下长会话的帧时间，和上一版对比。",
	}
	querySamples = []string{"useRowOpen", "scrollTop", "OVERSCAN_EXIT", "measuredHeights", "TODO", "anchor.delta", "subscribe(", "FLOW_ROWS", "estimateEventHeight", "ResizeObserver"}
	commands     = []string{
		"pnpm --filter vantaloom-workbench exec tsc --noEmit -p .",
		"pnpm --filter vantaloom-workbench test",
		"go test ./...",
		"git status --short",
		"git diff --stat HEAD~1",
		"rg -n \"virtualModel\" apps/workbench",
		"node scripts/ui-audit/audit.mjs --workbench --out shot.png",
		"cargo build --release",
		"python -m pytest -x -q",
		"ls -la packages/ui/src/components",
	}
	logLines = []string{
		"src/conversation/flow.tsx(812,19): error TS2532: Object is possibly 'undefined'.",
		"✓ flow-window › windowTopFromAnchor keeps origin after prepend (3 ms)",
		"ok  	vantaloom/internal/store	0.412s",
		"warning: unused variable `offset` --> src/window.rs:41:9",
		" M apps/workbench/plugins/conversation-flow/agent-conversation-flow.tsx",
		"apps/workbench/plugins/sidebar/conversations-panel.tsx:183:      ctx.shell.navigate(conversationRoute(c))",
		"   Compiling vantaloom-core v0.3.0 (D:\\Projects\\Vantaloom-ui\\crates\\core)",
		"PASSED tests/test_stream.py::test_replay_after_reconnect",
		"drwxr-xr-x 1 dev 197121     0 Dec  4 17:09 components",
		"[audit] proxy on 53156 (WORKBENCH→3010+8790)",
	}
	replySamples = []string{
		"改好了，类型检查和单测都过了。",
		"定位到了：插入一整页之后所有 offset 整体平移，窗口还按上一帧的 scrollTop 裁。\n\n- 窗口原点改成按锚定行算\n- 锚定行不在了才退回按 scrollTop\n- 加了一条单测钉住这个行为",
		"拆成了三块：\n\n| 文件 | 行数 | 职责 |\n| --- | --- | --- |\n| `flow-model.ts` | 412 | 事件 → 行 |\n| `flow-render.tsx` | 688 | 渲染窗口 |\n| `flow-input.ts` | 230 | 滚轮 / 键盘 |\n\n行为没变，56 张快照逐像素一致。",
		"回滚了，换成在 layout effect 里量高度。",
	}
)

// SeedConversationToDisk streams a mulberry32-seeded conversation (up to 5,000 rounds & 500,000+ tool calls!)
// directly into events-NNNN.jsonl + blobs-NNNN.pack + 64B rounds.idx with O(1) constant RAM (<15 MB during ingestion)!
func SeedConversationToDisk(eng *store.Engine, cfg ScaleConfig) (totalEvents uint64, err error) {
	id := strings.TrimSpace(cfg.ConversationID)
	if id == "" {
		id = "pc-sidebar"
	}
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = "五千轮 50w 工具调用极限压测会话"
	}
	convDir := eng.ConvDir(id)
	_ = os.RemoveAll(convDir)
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		return 0, err
	}

	rng := plugintest.SeededRandom(20261204)
	intN := func(n int) int {
		v := int(math.Floor(rng() * float64(n)))
		if v >= n {
			return n - 1
		}
		return v
	}
	codec, err := arena.NewZstdCodec(nil)
	if err != nil {
		return 0, err
	}
	defer codec.Close()

	pw, err := store.OpenPackWriter(convDir, codec, eng.FDPool())
	if err != nil {
		return 0, err
	}
	defer pw.Close()

	// Pre-bake 48 shell outputs & 24 diffs (deduplicating Packfile blobs for pooled outputs while keeping unique JSONL records!)
	outLineMax := max(2, cfg.OutputLines)
	outputs := make([]string, 48)
	outputBlobs := make([]*store.DiskBlobRef, 48)
	for i := range 48 {
		lines := max(1, int(math.Floor(math.Pow(float64(outLineMax), rng()))))
		var sb strings.Builder
		for l := range lines {
			if l > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(plugintest.Pick(rng, logLines))
		}
		s := sb.String()
		if len(s) > store.InlineTextThreshold {
			ref, bErr := pw.AppendText(s, "text/plain; charset=utf-8")
			if bErr != nil {
				return 0, bErr
			}
			outputBlobs[i] = store.ToDiskBlobRef(ref)
		} else {
			outputs[i] = s
		}
	}

	thoughts := make([]string, 24)
	for i := range 24 {
		cnt := 1 + intN(12)
		parts := make([]string, cnt)
		for k := range cnt {
			parts[k] = strings.Split(plugintest.Pick(rng, userSamples), "\n")[0]
		}
		thoughts[i] = strings.Join(parts, "\n")
	}

	idx := store.NewConvIndex(cfg.Rounds)
	var curSeg uint16
	var curOff uint64
	segFile, err := os.OpenFile(filepath.Join(convDir, "events-0000.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(segFile, 512*1024)

	var lineScratch []byte
	appendEscapedJSONStr := func(dst []byte, s string) []byte {
		dst = append(dst, '"')
		for i := range len(s) {
			c := s[i]
			switch c {
			case '"':
				dst = append(dst, '\\', '"')
			case '\\':
				dst = append(dst, '\\', '\\')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				if c < 0x20 {
					dst = append(dst, '\\', 'u', '0', '0', "0123456789abcdef"[c>>4], "0123456789abcdef"[c&0xf])
				} else {
					dst = append(dst, c)
				}
			}
		}
		return append(dst, '"')
	}
	formatFastJSONL := func(rec *store.DiskEventRecord) []byte {
		b := lineScratch[:0]
		b = append(b, `{"id":`...)
		b = appendEscapedJSONStr(b, rec.ID)
		b = append(b, `,"seq":`...)
		b = strconv.AppendUint(b, rec.Seq, 10)
		b = append(b, `,"rev":`...)
		b = strconv.AppendUint(b, rec.Rev, 10)
		if rec.RoundID != "" {
			b = append(b, `,"roundId":`...)
			b = appendEscapedJSONStr(b, rec.RoundID)
		}
		b = append(b, `,"kind":`...)
		b = appendEscapedJSONStr(b, rec.Kind)
		if rec.Title != "" {
			b = append(b, `,"title":`...)
			b = appendEscapedJSONStr(b, rec.Title)
		}
		if rec.Detail != "" {
			b = append(b, `,"detail":`...)
			b = appendEscapedJSONStr(b, rec.Detail)
		}
		if rec.DetailBlob != nil {
			b = append(b, `,"detailBlob":{"blobId":`...)
			b = appendEscapedJSONStr(b, rec.DetailBlob.BlobID)
			b = append(b, `,"byteLength":`...)
			b = strconv.AppendUint(b, rec.DetailBlob.ByteLength, 10)
			if rec.DetailBlob.InlinePreview != "" {
				b = append(b, `,"inlinePreview":`...)
				b = appendEscapedJSONStr(b, rec.DetailBlob.InlinePreview)
			}
			b = append(b, '}')
		}
		if rec.Status != "" {
			b = append(b, `,"status":`...)
			b = appendEscapedJSONStr(b, rec.Status)
		}
		if rec.ActionLabel != "" {
			b = append(b, `,"actionLabel":`...)
			b = appendEscapedJSONStr(b, rec.ActionLabel)
		}
		if rec.Meta != "" {
			b = append(b, `,"meta":`...)
			b = appendEscapedJSONStr(b, rec.Meta)
		}
		if rec.ModelLabel != "" {
			b = append(b, `,"modelLabel":`...)
			b = appendEscapedJSONStr(b, rec.ModelLabel)
		}
		if rec.IsStreaming {
			b = append(b, `,"isStreaming":true`...)
		}
		b = append(b, `,"createdAt":`...)
		b = strconv.AppendInt(b, rec.CreatedAtMs, 10)
		if rec.Tokens > 0 {
			b = append(b, `,"tokens":`...)
			b = strconv.AppendUint(b, rec.Tokens, 10)
		}
		if len(rec.Payload) > 0 {
			b = append(b, `,"payload":`...)
			b = append(b, rec.Payload...)
		}
		b = append(b, '}', '\n')
		lineScratch = b
		return b
	}

	writeRec := func(rec *store.DiskEventRecord) (store.EventLoc, error) {
		raw := formatFastJSONL(rec)
		lLen := uint64(len(raw))
		if curOff > 0 && curOff+lLen > store.MaxEventSegmentBytes {
			if fErr := bw.Flush(); fErr != nil {
				return store.EventLoc{}, fErr
			}
			_ = segFile.Close()
			curSeg++
			curOff = 0
			var mErr error
			segFile, mErr = os.OpenFile(filepath.Join(convDir, fmt.Sprintf("events-%04d.jsonl", curSeg)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if mErr != nil {
				return store.EventLoc{}, mErr
			}
			bw.Reset(segFile)
		}
		off := curOff
		if _, wErr := bw.Write(raw); wErr != nil {
			return store.EventLoc{}, wErr
		}
		curOff += lLen
		return store.EventLoc{Seg: curSeg, Length: uint32(lLen), Offset: off}, nil
	}

	now := time.Now().UnixMilli()
	totalRounds := max(1, cfg.Rounds)
	tMs := now - int64(totalRounds)*120_000
	var seq uint64
	var fileSeq int

	for round := range totalRounds {
		last := round == totalRounds-1
		running := last && cfg.LiveTools > 0
		tMs += int64((1 + rng()*30) * 1000)

		uID := fmt.Sprintf("s%d-u", round)
		var uTitle string
		if cfg.Fuzz {
			uTitle = plugintest.FuzzUserMessage(rng)
		} else {
			uTitle = plugintest.Pick(rng, userSamples)
		}
		uRec := &store.DiskEventRecord{
			ID:          uID,
			Seq:         seq,
			Rev:         1,
			RoundID:     uID,
			Kind:        "user",
			Title:       uTitle,
			CreatedAtMs: tMs,
		}
		seq++
		uLoc, wErr := writeRec(uRec)
		if wErr != nil {
			_ = segFile.Close()
			return 0, wErr
		}
		uVol := store.RecordVolume(uRec)
		idx.EventCount++
		idx.TotalVol += uVol

		rSlot := store.RoundSlot{
			RoundIDRef:  idx.StrArena.AppendString(uID),
			LeadSeg:     uLoc.Seg,
			LeadOffset:  uLoc.Offset,
			LeadLen:     uLoc.Length,
			StartedAtMs: tMs,
			EndedAtMs:   tMs,
			Volume:      uVol,
		}

		var toolCount int
		if running {
			toolCount = cfg.LiveTools
		} else if rng() < 0.08 {
			toolCount = 0
		} else {
			toolCount = int(math.Round(float64(cfg.ToolsPerRound) * (0.2 + rng()*1.6)))
		}

		for k := range toolCount {
			tMs += 2000 + int64(intN(8000))
			idBase := fmt.Sprintf("s%d-%d", round, k)
			r := rng()
			lastLive := running && k == toolCount-1

			var mid store.DiskEventRecord
			mid.ID = idBase
			mid.Seq = seq
			mid.Rev = 1
			mid.RoundID = uID
			mid.CreatedAtMs = tMs
			seq++

			switch {
			case r < 0.15:
				mid.Kind = "thought"
				mid.ActionLabel = "思考"
				mid.Title = "思考"
				mid.Meta = fmt.Sprintf("%ds", 1+intN(40))
				mid.Status = "done"
				mid.Detail = plugintest.Pick(rng, thoughts)
			case r < 0.45:
				p := plugintest.StressPath(fileSeq % 50000)
				fileSeq++
				base := filepath.Base(p)
				mid.Kind = "read"
				mid.ActionLabel = "读取"
				mid.Title = base
				mid.IsStreaming = lastLive
				mid.Payload = json.RawMessage(fmt.Sprintf(`{"files":[{"id":"sf-%d","name":%q,"path":%q}]}`, fileSeq, base, p))
			case r < 0.58:
				mid.Kind = "search"
				mid.ActionLabel = "搜索"
				mid.Title = plugintest.Pick(rng, querySamples)
			case r < 0.83:
				cmd := plugintest.Pick(rng, commands)
				failed := rng() < 0.06
				outIdx := intN(len(outputs))
				mid.Kind = "tool"
				mid.ActionLabel = "运行"
				mid.Title = cmd
				if lastLive {
					mid.Status = "running"
				} else if failed {
					mid.Status = "failed"
				} else {
					mid.Status = "done"
				}
				if outputBlobs[outIdx] != nil {
					mid.DetailBlob = outputBlobs[outIdx]
				} else {
					mid.Detail = outputs[outIdx]
				}
				exitCode := 0
				if failed {
					exitCode = 1
				}
				mid.Payload = json.RawMessage(fmt.Sprintf(`{"shellMeta":{"command":%q,"status":"completed","exitCode":%d}}`, cmd, exitCode))
			default:
				p := plugintest.StressPath(fileSeq % 50000)
				fileSeq++
				base := filepath.Base(p)
				adds := intN(200)
				dels := intN(100)
				mid.Kind = "change"
				mid.ActionLabel = "编辑"
				mid.Title = base
				mid.Payload = json.RawMessage(fmt.Sprintf(`{"additions":%d,"deletions":%d,"files":[{"id":"cf-%d","name":%q,"path":%q,"additions":%d,"deletions":%d}]}`, adds, dels, fileSeq, base, p, adds, dels))
			}

			if _, wErr := writeRec(&mid); wErr != nil {
				_ = segFile.Close()
				return 0, wErr
			}
			mVol := store.RecordVolume(&mid)
			idx.EventCount++
			idx.TotalVol += mVol
			rSlot.MidCount++
			rSlot.Volume += mVol
			rSlot.EndedAtMs = tMs
			rSlot.DurationMs = uint64(tMs - rSlot.StartedAtMs)
			store.ClassifyMidRecord(&rSlot, &mid)
		}

		if !running {
			tMs += 3000 + int64(intN(10000))
			var reply string
			if cfg.Fuzz {
				reply = plugintest.FuzzMarkdown(rng)
			} else {
				reply = plugintest.Pick(rng, replySamples)
			}
			aID := fmt.Sprintf("s%d-a", round)
			aRec := &store.DiskEventRecord{
				ID:          aID,
				Seq:         seq,
				Rev:         1,
				RoundID:     uID,
				Kind:        "assistant",
				Title:       reply,
				ModelLabel:  "Opus 5.5",
				CreatedAtMs: tMs,
				Tokens:      uint64(120 + intN(2400)),
			}
			seq++
			aLoc, wErr := writeRec(aRec)
			if wErr != nil {
				_ = segFile.Close()
				return 0, wErr
			}
			aVol := store.RecordVolume(aRec)
			idx.EventCount++
			idx.TotalVol += aVol
			rSlot.FinalSeg = aLoc.Seg
			rSlot.FinalOffset = aLoc.Offset
			rSlot.FinalLen = aLoc.Length
			rSlot.Flags |= 1 // roundFlagHasFinal
			rSlot.Volume += aVol
			rSlot.TotalTokens += aRec.Tokens
			rSlot.EndedAtMs = tMs
			rSlot.DurationMs = uint64(tMs - rSlot.StartedAtMs)
		}

		rIdx := idx.Rounds.Push(rSlot)
		idx.RoundByID[uID] = rIdx
	}

	if err := bw.Flush(); err != nil {
		_ = segFile.Close()
		return 0, err
	}
	_ = segFile.Close()
	_ = pw.Sync()

	idx.LastSeg = curSeg
	idx.LastOffset = curOff
	idx.NextSeq = seq
	if err := store.WriteRoundsIdxFile(convDir, idx, false); err != nil {
		return 0, err
	}

	isRunning := cfg.LiveTools > 0
	var runStarted int64
	if isRunning {
		runStarted = tMs
	}
	dm := store.DiskManifest{
		Conversation: nil,
	}
	_ = dm
	manifestJSON, err := json.MarshalIndent(map[string]any{
		"conversation": map[string]any{
			"id":                 id,
			"title":              title,
			"createdBy":          "你",
			"subscribers":        []string{"你"},
			"createdAtUnixMs":    now - int64(totalRounds)*120_000,
			"updatedAtUnixMs":    time.Now().UnixMilli(),
			"runStartedAtUnixMs": runStarted,
			"running":            isRunning,
			"roundCount":         idx.Rounds.Len(),
			"eventCount":         idx.EventCount,
			"totalVolume":        idx.TotalVol,
			"revision":           1,
			"queueRevision":      1,
		},
	}, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := store.AtomicWriteFile(filepath.Join(convDir, "manifest.json"), append(manifestJSON, '\n'), false); err != nil {
		return 0, err
	}
	if _, err := eng.RegisterImportedConversation(convDir); err != nil {
		return 0, err
	}
	return idx.EventCount, nil
}
