package store

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"vantaloom.dev/sdk/go/arena"
)

// ConvIndex holds pointer-free flat round metadata for one conversation.
// Inner tool events remain bounded between Round[i].Lead and Round[i+1].Lead in events-NNNN.jsonl
// and are read in <0.2ms only when that round is expanded.
type ConvIndex struct {
	StrArena   *arena.ByteArena
	Rounds     *arena.FlatTable[RoundSlot]
	RoundByID  map[string]uint32
	RecentLocs map[string]EventLoc // Bounded map for recent/active round events (patch/remove lookup)
	BlobByEvID map[string]string   // Bounded/on-demand eventID -> detailBlobId cache
	LastSeg    uint16
	LastOffset uint64
	EventCount uint64
	NextSeq    uint64
	TotalVol   uint64
}

func NewConvIndex(roundCap int) *ConvIndex {
	return &ConvIndex{
		StrArena:   arena.NewByteArena(max(256, roundCap*16)),
		Rounds:     arena.NewFlatTable[RoundSlot](max(16, roundCap)),
		RoundByID:  make(map[string]uint32, max(16, roundCap)),
		RecentLocs: make(map[string]EventLoc, 64),
		BlobByEvID: make(map[string]string, 64),
	}
}

func IsRoundCutRecord(rec *DiskEventRecord) bool {
	if rec.Tombstone {
		return false
	}
	if rec.Kind == "user" {
		// A user message delivered into a running round (an interjection the agent read between two steps)
		// belongs to that round instead of starting a new one.
		if len(rec.Payload) > 0 && bytes.Contains(rec.Payload, []byte(`"inRound":true`)) {
			return false
		}
		if len(rec.Payload) > 0 && bytes.Contains(rec.Payload, []byte(`"askAnswers"`)) {
			var m map[string]json.RawMessage
			if json.Unmarshal(rec.Payload, &m) == nil {
				if raw, ok := m["askAnswers"]; ok && len(bytes.TrimSpace(raw)) > 2 {
					return false
				}
			}
		}
		return true
	}
	if rec.Kind == "system-note" && rec.WakeAnchor {
		return true
	}
	return false
}

func RecordVolume(rec *DiskEventRecord) uint64 {
	vol := uint64(utf8.RuneCountInString(rec.Title)) + uint64(utf8.RuneCountInString(rec.Detail))
	if rec.Detail == "" && rec.DetailBlob != nil {
		vol += rec.DetailBlob.ByteLength
	}
	return vol
}

type midClass uint8

const (
	midClassNone midClass = iota
	midClassThought
	midClassRead
	midClassEdit
	midClassSearch
	midClassCommand
	midClassOtherTool
	midClassView
)

func isPinnedRecord(kind, status string) bool {
	return kind == "view" || kind == "question" || strings.HasPrefix(kind, "plugin:") || (kind == "error" && status != "retried")
}

func classifyMidKind(kind string) midClass {
	switch {
	case kind == "view", kind == "error", kind == "question", strings.HasPrefix(kind, "plugin:"):
		return midClassView
	case kind == "thought":
		return midClassThought
	case kind == "read":
		return midClassRead
	case kind == "change":
		return midClassEdit
	case kind == "search":
		return midClassSearch
	case kind == "tool", kind == "verify":
		return midClassCommand
	case kind == "subagent", kind == "browser", kind == "plugin-call":
		return midClassOtherTool
	default:
		return midClassNone
	}
}

func isMidRecordError(rec *DiskEventRecord) bool {
	if rec.Kind == "view" || rec.Kind == "question" || strings.HasPrefix(rec.Kind, "plugin:") {
		return false
	}
	return rec.Kind == "error" || rec.Status == "failed"
}

func applyMidClassToSlot(r *RoundSlot, c midClass) {
	switch c {
	case midClassView:
		r.Flags |= roundFlagHasPinned
	case midClassThought:
		r.ThoughtCount = uint16(min(uint32(r.ThoughtCount)+1, 65535))
	case midClassRead:
		r.ReadCount = uint16(min(uint32(r.ReadCount)+1, 65535))
		r.ToolCount++
	case midClassEdit:
		r.EditCount = uint16(min(uint32(r.EditCount)+1, 65535))
		r.ToolCount++
	case midClassSearch:
		r.SearchCount = uint16(min(uint32(r.SearchCount)+1, 65535))
		r.ToolCount++
	case midClassCommand:
		r.CommandCount = uint16(min(uint32(r.CommandCount)+1, 65535))
		r.ToolCount++
	case midClassOtherTool:
		r.ToolCount++
	}
}

func removeMidClassFromSlot(r *RoundSlot, c midClass) {
	switch c {
	case midClassThought:
		if r.ThoughtCount > 0 {
			r.ThoughtCount--
		}
	case midClassRead:
		if r.ReadCount > 0 {
			r.ReadCount--
		}
		if r.ToolCount > 0 {
			r.ToolCount--
		}
	case midClassEdit:
		if r.EditCount > 0 {
			r.EditCount--
		}
		if r.ToolCount > 0 {
			r.ToolCount--
		}
	case midClassSearch:
		if r.SearchCount > 0 {
			r.SearchCount--
		}
		if r.ToolCount > 0 {
			r.ToolCount--
		}
	case midClassCommand:
		if r.CommandCount > 0 {
			r.CommandCount--
		}
		if r.ToolCount > 0 {
			r.ToolCount--
		}
	case midClassOtherTool:
		if r.ToolCount > 0 {
			r.ToolCount--
		}
	}
}

func ClassifyMidRecord(r *RoundSlot, rec *DiskEventRecord) {
	if rec.Kind == "error" && rec.Status == "retried" {
		return
	}
	c := classifyMidKind(rec.Kind)
	applyMidClassToSlot(r, c)
	if isMidRecordError(rec) {
		r.Flags |= roundFlagHasError
	}
}

// LoadOrRebuildIndex loads ConvIndex in <0.5ms via a single read of rounds.idx when its VTLRI004 watermark
// matches events-NNNN.jsonl, or automatically heals & rebuilds (including upgrading older VTLRI003 indexes)
// from events-NNNN.jsonl if rounds.idx is missing, pre-VTLRI004, corrupt, or out-of-date.
func LoadOrRebuildIndex(convDir string, fdPool *FDPool) (*ConvIndex, error) {
	if idx, ok := tryLoadRoundsIdxFast(convDir, fdPool); ok {
		return idx, nil
	}
	return RebuildIndexFromJSONL(convDir, fdPool)
}

func tryLoadRoundsIdxFast(convDir string, fdPool *FDPool) (*ConvIndex, bool) {
	data, err := os.ReadFile(roundsIdxPath(convDir))
	if err != nil || len(data) < roundsIdxHeaderSize+4 {
		return nil, false
	}
	if string(data[0:8]) != roundsIdxMagic {
		return nil, false
	}
	if binary.LittleEndian.Uint32(data[8:12]) != roundsIdxVersion {
		return nil, false
	}
	if crc32.Checksum(data[0:60], crcCastagnoliTable) != binary.LittleEndian.Uint32(data[60:64]) {
		return nil, false
	}

	lastSeg := binary.LittleEndian.Uint16(data[12:14])
	lastOff := binary.LittleEndian.Uint64(data[16:24])
	roundCount := int(binary.LittleEndian.Uint32(data[24:28]))
	strLen := int(binary.LittleEndian.Uint32(data[28:32]))
	totalVol := binary.LittleEndian.Uint64(data[32:40])
	nextSeq := binary.LittleEndian.Uint64(data[40:48])
	evCount := binary.LittleEndian.Uint64(data[48:56])

	bodyLen := roundCount*roundsIdxRecordSize + strLen
	if len(data) != roundsIdxHeaderSize+bodyLen+4 {
		return nil, false
	}
	expectedBodyCRC := binary.LittleEndian.Uint32(data[roundsIdxHeaderSize+bodyLen:])
	if crc32.Checksum(data[roundsIdxHeaderSize:roundsIdxHeaderSize+bodyLen], crcCastagnoliTable) != expectedBodyCRC {
		return nil, false
	}

	segs, sErr := discoverEventSegments(convDir)
	if sErr != nil {
		return nil, false
	}
	if len(segs) == 0 {
		if roundCount != 0 || lastOff != 0 {
			return nil, false
		}
		return NewConvIndex(16), true
	}
	if segs[len(segs)-1] != lastSeg {
		return nil, false
	}
	segPath := eventSegmentPath(convDir, lastSeg)
	st, stErr := os.Stat(segPath)
	if stErr != nil || uint64(st.Size()) != lastOff {
		return nil, false
	}
	if lastOff > 0 {
		var lastByte [1]byte
		if n, rErr := fdPool.ReadAt(segPath, lastByte[:], int64(lastOff-1)); rErr != nil || n != 1 || lastByte[0] != '\n' {
			return nil, false
		}
	}

	idx := NewConvIndex(roundCount)
	idx.LastSeg = lastSeg
	idx.LastOffset = lastOff
	idx.TotalVol = totalVol
	idx.NextSeq = nextSeq
	idx.EventCount = evCount

	strStart := roundsIdxHeaderSize + roundCount*roundsIdxRecordSize
	idx.StrArena.AppendBytes(data[strStart : strStart+strLen])

	for i := range roundCount {
		off := roundsIdxHeaderSize + i*roundsIdxRecordSize
		slot := decodeRoundRecord64(data[off : off+roundsIdxRecordSize])
		if int(slot.RoundIDRef.Offset)+int(slot.RoundIDRef.Len) > strLen {
			return nil, false
		}
		rIdx := idx.Rounds.Push(slot)
		rid := idx.StrArena.String(slot.RoundIDRef)
		if rid != "" {
			idx.RoundByID[rid] = rIdx
		}
	}
	return idx, true
}

// ReadEventAt reads and parses a single DiskEventRecord at (seg, offset, length) via lock-free pread (FDPool).
func ReadEventAt(convDir string, fdPool *FDPool, seg uint16, offset uint64, length uint32) (*DiskEventRecord, error) {
	if length == 0 {
		return nil, io.EOF
	}
	buf := make([]byte, int(length))
	segPath := eventSegmentPath(convDir, seg)
	n, err := fdPool.ReadAt(segPath, buf, int64(offset))
	if err != nil && n == 0 {
		return nil, err
	}
	trimmed := bytes.TrimSpace(buf[:n])
	var rec DiskEventRecord
	if err := json.Unmarshal(trimmed, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// ReadRoundSpanEvents reads only the JSONL span belonging to roundIndex:
// from (Round[roundIndex].LeadSeg, LeadOffset + LeadLen) up to Round[roundIndex+1].Lead (or end of LastSeg).
// Automatically deduplicates append-only patches/tombstones within that round span in O(span).
func ReadRoundSpanEvents(
	convDir string,
	fdPool *FDPool,
	idx *ConvIndex,
	roundIndex int,
	excludeFinal bool,
	onlyPinned bool,
) ([]*DiskEventRecord, error) {
	if roundIndex < 0 || roundIndex >= idx.Rounds.Len() {
		return nil, nil
	}
	slot := idx.Rounds.Get(uint32(roundIndex))
	startSeg := slot.LeadSeg
	startOff := slot.LeadOffset + uint64(slot.LeadLen)

	endSeg := idx.LastSeg
	endOff := idx.LastOffset
	if roundIndex+1 < idx.Rounds.Len() {
		next := idx.Rounds.Get(uint32(roundIndex + 1))
		endSeg = next.LeadSeg
		endOff = next.LeadOffset
	}

	hasFinal := (slot.Flags & roundFlagHasFinal) != 0
	var finalEventID string
	var orderedIDs []string
	byID := make(map[string]*DiskEventRecord, max(8, int(slot.MidCount)+1))

	for seg := startSeg; seg <= endSeg; seg++ {
		segPath := eventSegmentPath(convDir, seg)
		var sOff uint64
		if seg == startSeg {
			sOff = startOff
		}
		var eOff uint64
		if seg == endSeg {
			eOff = endOff
		} else {
			st, err := os.Stat(segPath)
			if err != nil {
				continue
			}
			eOff = uint64(st.Size())
		}
		if eOff <= sOff {
			continue
		}

		spanLen := int(eOff - sOff)
		if spanLen <= 4*1024*1024 {
			buf := make([]byte, spanLen)
			n, rErr := fdPool.ReadAt(segPath, buf, int64(sOff))
			if rErr != nil && n == 0 {
				return nil, rErr
			}
			curOff := sOff
			rem := buf[:n]
			for len(rem) > 0 {
				nl := bytes.IndexByte(rem, '\n')
				var line []byte
				if nl < 0 {
					line = rem
					rem = nil
				} else {
					line = rem[:nl+1]
					rem = rem[nl+1:]
				}
				lineOff := curOff
				curOff += uint64(len(line))
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) == 0 {
					continue
				}
				var rec DiskEventRecord
				if json.Unmarshal(trimmed, &rec) != nil || rec.ID == "" {
					continue
				}
				if hasFinal && seg == slot.FinalSeg && lineOff == slot.FinalOffset {
					finalEventID = rec.ID
				}
				if _, seen := byID[rec.ID]; !seen {
					orderedIDs = append(orderedIDs, rec.ID)
				}
				cp := rec
				byID[rec.ID] = &cp
			}
		} else {
			f, oErr := OpenFileRetry(segPath, os.O_RDONLY, 0)
			if oErr != nil {
				return nil, oErr
			}
			_, _ = f.Seek(int64(sOff), io.SeekStart)
			reader := bufio.NewReaderSize(f, 256*1024)
			curOff := sOff
			for curOff < eOff {
				line, rErr := reader.ReadBytes('\n')
				if len(line) == 0 {
					break
				}
				lineOff := curOff
				curOff += uint64(len(line))
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var rec DiskEventRecord
					if json.Unmarshal(trimmed, &rec) == nil && rec.ID != "" {
						if hasFinal && seg == slot.FinalSeg && lineOff == slot.FinalOffset {
							finalEventID = rec.ID
						}
						if _, seen := byID[rec.ID]; !seen {
							orderedIDs = append(orderedIDs, rec.ID)
						}
						cp := rec
						byID[rec.ID] = &cp
					}
				}
				if rErr != nil {
					break
				}
			}
			_ = f.Close()
		}
	}

	out := make([]*DiskEventRecord, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		if excludeFinal && finalEventID != "" && id == finalEventID {
			continue
		}
		rec := byID[id]
		if rec == nil || rec.Tombstone {
			continue
		}
		if onlyPinned && !isPinnedRecord(rec.Kind, rec.Status) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}
