package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

func discoverEventSegments(convDir string) ([]uint16, error) {
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var segs []uint16
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "events-") && strings.HasSuffix(name, ".jsonl") && len(name) == 17 {
			if v, pErr := strconv.ParseUint(name[7:11], 10, 16); pErr == nil {
				segs = append(segs, uint16(v))
			}
		}
	}
	slices.Sort(segs)
	return segs, nil
}

// HealEventSegmentTail inspects the end of an events-NNNN.jsonl segment and truncates any half-written
// trailing line caused by power loss or SIGKILL (`kill -9`).
func HealEventSegmentTail(segPath string, fdPool *FDPool) (validSize uint64, healed bool, err error) {
	st, err := os.Stat(segPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	size := st.Size()
	if size == 0 {
		return 0, false, nil
	}

	probeLen := min(size, int64(256*1024))
	probeOff := size - probeLen
	buf := make([]byte, probeLen)
	f, err := os.OpenFile(segPath, os.O_RDWR, 0o644)
	if err != nil {
		return uint64(size), false, err
	}
	defer f.Close()

	n, rErr := f.ReadAt(buf, probeOff)
	if rErr != nil && rErr != io.EOF {
		return uint64(size), false, rErr
	}
	buf = buf[:n]

	end := len(buf)
	needsTrunc := false
	if buf[end-1] != '\n' {
		needsTrunc = true
		lastNL := bytes.LastIndexByte(buf, '\n')
		if lastNL < 0 {
			if probeOff == 0 {
				fdPool.Invalidate(segPath)
				_ = f.Truncate(0)
				_ = f.Sync()
				return 0, true, nil
			}
			return healFullScan(f, segPath, fdPool)
		}
		end = lastNL + 1
	}

	for end > 0 {
		prevNL := bytes.LastIndexByte(buf[:end-1], '\n')
		var line []byte
		if prevNL < 0 {
			if probeOff > 0 {
				break
			}
			line = bytes.TrimSpace(buf[:end-1])
		} else {
			line = bytes.TrimSpace(buf[prevNL+1 : end-1])
		}
		if len(line) == 0 {
			end--
			continue
		}
		var probe DiskEventRecord
		if json.Unmarshal(line, &probe) == nil && probe.ID != "" {
			break
		}
		needsTrunc = true
		if prevNL < 0 {
			end = 0
		} else {
			end = prevNL + 1
		}
	}

	newSize := probeOff + int64(end)
	if needsTrunc && newSize < size {
		fdPool.Invalidate(segPath)
		if tErr := f.Truncate(newSize); tErr != nil {
			return uint64(size), false, tErr
		}
		_ = f.Sync()
		return uint64(newSize), true, nil
	}
	return uint64(size), false, nil
}

func healFullScan(f *os.File, segPath string, fdPool *FDPool) (uint64, bool, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, false, err
	}
	reader := bufio.NewReaderSize(f, 256*1024)
	var validOff int64
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			var probe DiskEventRecord
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 || (json.Unmarshal(trimmed, &probe) == nil && probe.ID != "") {
				validOff += int64(len(line))
				if err == nil {
					continue
				}
			}
		}
		break
	}
	fdPool.Invalidate(segPath)
	if err := f.Truncate(validOff); err != nil {
		return 0, false, err
	}
	_ = f.Sync()
	return uint64(validOff), true, nil
}

func subUint64Sat(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return 0
}

type seenEventMeta struct {
	loc         EventLoc
	roundIdx    int32
	vol         uint64
	tokens      uint64
	class       midClass
	isLead      bool
	isError     bool
	isPinned    bool
	isFinalKind bool
	isStreaming bool
	tombstoned  bool
}

type rebuildRoundState struct {
	leadID         string
	slot           RoundSlot
	nonLeadIDs     []string
	errorCount     uint32
	pinCount       uint32
	lastAtMs       int64
	leadTombstoned bool
}

func (rs *rebuildRoundState) applyMidMeta(m seenEventMeta) {
	applyMidClassToSlot(&rs.slot, m.class)
	if m.isPinned {
		rs.pinCount++
	}
	if m.isError {
		rs.errorCount++
	}
}

func (rs *rebuildRoundState) removeMidMeta(m seenEventMeta) {
	removeMidClassFromSlot(&rs.slot, m.class)
	if m.isPinned && rs.pinCount > 0 {
		rs.pinCount--
	}
	if m.isError && rs.errorCount > 0 {
		rs.errorCount--
	}
}

func buildSeenMeta(rec *DiskEventRecord, loc EventLoc, roundIdx int32, isLead bool) seenEventMeta {
	c := classifyMidKind(rec.Kind)
	isPinned := isPinnedRecord(rec.Kind, rec.Status)
	return seenEventMeta{
		loc:         loc,
		roundIdx:    roundIdx,
		vol:         RecordVolume(rec),
		tokens:      rec.Tokens,
		class:       c,
		isLead:      isLead,
		isError:     isMidRecordError(rec),
		isPinned:    isPinned,
		isFinalKind: rec.Kind == "assistant" || rec.Kind == "done",
		isStreaming: rec.IsStreaming,
	}
}

// healCrossRoundDuplicateIDs repairs historical event segments where a respawned session reused an earlier
// turn's event ID in a later round (same `id`, distinct non-empty `roundId`). In healthy segments (zero
// collisions), this performs a single read-only scan with zero disk writes.
func healCrossRoundDuplicateIDs(convDir string, segs []uint16, fdPool *FDPool) error {
	firstRoundByID := make(map[string]string, 256)
	dirtySegs := make(map[uint16]bool)

	for _, seg := range segs {
		segPath := eventSegmentPath(convDir, seg)
		validSize, _, hErr := HealEventSegmentTail(segPath, fdPool)
		if hErr != nil {
			return hErr
		}
		if validSize == 0 {
			continue
		}
		f, oErr := OpenFileRetry(segPath, os.O_RDONLY, 0)
		if oErr != nil {
			return oErr
		}
		reader := bufio.NewReaderSize(f, 256*1024)
		var offset uint64
		for offset < validSize {
			line, rErr := reader.ReadBytes('\n')
			if len(line) == 0 {
				break
			}
			offset += uint64(len(line))
			if offset > validSize {
				break
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var rec DiskEventRecord
				if json.Unmarshal(trimmed, &rec) == nil && rec.ID != "" && rec.RoundID != "" && !IsRoundCutRecord(&rec) {
					if owner, ok := firstRoundByID[rec.ID]; !ok {
						firstRoundByID[rec.ID] = rec.RoundID
					} else if owner != rec.RoundID {
						dirtySegs[seg] = true
					}
				}
			}
			if rErr != nil {
				break
			}
		}
		_ = f.Close()
	}

	if len(dirtySegs) == 0 {
		return nil
	}

	fdPool.InvalidatePrefix(convDir)
	for _, seg := range segs {
		if !dirtySegs[seg] {
			continue
		}
		segPath := eventSegmentPath(convDir, seg)
		rawSeg, rErr := os.ReadFile(segPath)
		if rErr != nil {
			return rErr
		}
		var out bytes.Buffer
		out.Grow(len(rawSeg) + 256)
		for _, line := range bytes.Split(rawSeg, []byte("\n")) {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			var rec DiskEventRecord
			if json.Unmarshal(trimmed, &rec) == nil && rec.ID != "" && rec.RoundID != "" && !IsRoundCutRecord(&rec) {
				if owner, ok := firstRoundByID[rec.ID]; ok && owner != rec.RoundID {
					rec.ID = rec.ID + "--" + rec.RoundID
					if encoded, mErr := json.Marshal(&rec); mErr == nil {
						out.Write(encoded)
						out.WriteByte('\n')
						continue
					}
				}
			}
			out.Write(trimmed)
			out.WriteByte('\n')
		}
		tmpPath := segPath + ".heal.tmp"
		if wErr := os.WriteFile(tmpPath, out.Bytes(), 0o644); wErr != nil {
			return wErr
		}
		if rnErr := os.Rename(tmpPath, segPath); rnErr != nil {
			_ = os.Remove(tmpPath)
			return rnErr
		}
	}
	fdPool.InvalidatePrefix(convDir)
	return nil
}

// RebuildIndexFromJSONL scans events-NNNN.jsonl linearly (healing any corrupt tail or cross-round duplicate IDs first)
// and reconstructs the complete pointer-free ConvIndex (properly reconciling multi-revision patched events and tombstones) + writes VTLRI005 rounds.idx.
func RebuildIndexFromJSONL(convDir string, fdPool *FDPool) (*ConvIndex, error) {
	segs, err := discoverEventSegments(convDir)
	if err != nil {
		return nil, err
	}
	idx := NewConvIndex(64)
	if len(segs) == 0 {
		return idx, nil
	}
	if hErr := healCrossRoundDuplicateIDs(convDir, segs, fdPool); hErr != nil {
		return nil, hErr
	}

	seen := make(map[string]seenEventMeta, 256)
	rounds := make([]rebuildRoundState, 0, 64)
	roundIdxByID := make(map[string]int32, 64)
	curRoundIdx := int32(-1)

	for _, seg := range segs {
		segPath := eventSegmentPath(convDir, seg)
		validSize, _, hErr := HealEventSegmentTail(segPath, fdPool)
		if hErr != nil {
			return nil, hErr
		}
		idx.LastSeg = seg
		idx.LastOffset = validSize
		if validSize == 0 {
			continue
		}

		f, oErr := OpenFileRetry(segPath, os.O_RDONLY, 0)
		if oErr != nil {
			return nil, oErr
		}
		reader := bufio.NewReaderSize(f, 256*1024)
		var offset uint64
		for offset < validSize {
			line, rErr := reader.ReadBytes('\n')
			lineLen := uint64(len(line))
			if lineLen == 0 {
				break
			}
			lineOff := offset
			offset += lineLen
			if offset > validSize {
				break
			}

			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				if rErr != nil {
					break
				}
				continue
			}

			var rec DiskEventRecord
			if uErr := json.Unmarshal(trimmed, &rec); uErr != nil || rec.ID == "" {
				if rErr != nil {
					break
				}
				continue
			}
			if rec.Seq >= idx.NextSeq {
				idx.NextSeq = rec.Seq + 1
			}

			loc := EventLoc{
				Seg:    seg,
				Length: uint32(lineLen),
				Offset: lineOff,
			}
			if rec.Tombstone {
				loc.Flags |= 1
			}

			prev, existed := seen[rec.ID]
			if rec.Tombstone {
				delete(idx.RecentLocs, rec.ID)
				delete(idx.BlobByEvID, rec.ID)
				if existed && !prev.tombstoned {
					if idx.EventCount > 0 {
						idx.EventCount--
					}
					idx.TotalVol = subUint64Sat(idx.TotalVol, prev.vol)
					if prev.roundIdx >= 0 && int(prev.roundIdx) < len(rounds) {
						rs := &rounds[prev.roundIdx]
						rs.slot.Volume = subUint64Sat(rs.slot.Volume, prev.vol)
						rs.slot.TotalTokens = subUint64Sat(rs.slot.TotalTokens, prev.tokens)
						if prev.isLead {
							rs.leadTombstoned = true
						} else {
							rs.removeMidMeta(prev)
						}
					}
					prev.tombstoned = true
					prev.loc = loc
					seen[rec.ID] = prev
				} else if !existed {
					seen[rec.ID] = seenEventMeta{loc: loc, roundIdx: -1, tombstoned: true}
				}
				if rErr != nil {
					break
				}
				continue
			}

			if len(idx.RecentLocs) > 2048 {
				clear(idx.RecentLocs)
			}
			idx.RecentLocs[rec.ID] = loc
			if rec.DetailBlob != nil && rec.DetailBlob.BlobID != "" {
				if len(idx.BlobByEvID) > 4096 {
					clear(idx.BlobByEvID)
				}
				idx.BlobByEvID[rec.ID] = rec.DetailBlob.BlobID
			} else if rec.RawOutBlob != nil && rec.RawOutBlob.BlobID != "" {
				if len(idx.BlobByEvID) > 4096 {
					clear(idx.BlobByEvID)
				}
				idx.BlobByEvID[rec.ID] = rec.RawOutBlob.BlobID
			} else {
				delete(idx.BlobByEvID, rec.ID)
			}

			// Multi-revision patched event: subtract prior revision's contribution before applying updated revision!
			if existed && !prev.tombstoned {
				nextMeta := buildSeenMeta(&rec, loc, prev.roundIdx, prev.isLead)
				idx.TotalVol = subUint64Sat(idx.TotalVol, prev.vol) + nextMeta.vol
				if prev.roundIdx >= 0 && int(prev.roundIdx) < len(rounds) {
					rs := &rounds[prev.roundIdx]
					rs.slot.Volume = subUint64Sat(rs.slot.Volume, prev.vol) + nextMeta.vol
					rs.slot.TotalTokens = subUint64Sat(rs.slot.TotalTokens, prev.tokens) + nextMeta.tokens
					if end := recordEndMs(&rec); end > rs.lastAtMs {
						rs.lastAtMs = end
					}
					if prev.isLead {
						rs.slot.LeadSeg = loc.Seg
						rs.slot.LeadOffset = loc.Offset
						rs.slot.LeadLen = loc.Length
					} else {
						rs.removeMidMeta(prev)
						rs.applyMidMeta(nextMeta)
					}
				}
				seen[rec.ID] = nextMeta
				if rErr != nil {
					break
				}
				continue
			}

			// Brand-new event (or re-activated after tombstone)
			idx.EventCount++
			if !existed && IsRoundCutRecord(&rec) {
				newIdx := int32(len(rounds))
				nextMeta := buildSeenMeta(&rec, loc, newIdx, true)
				idx.TotalVol += nextMeta.vol
				rounds = append(rounds, rebuildRoundState{
					leadID: rec.ID,
					slot: RoundSlot{
						LeadSeg:     seg,
						LeadOffset:  lineOff,
						LeadLen:     uint32(lineLen),
						StartedAtMs: rec.CreatedAtMs,
						EndedAtMs:   rec.CreatedAtMs,
						Volume:      nextMeta.vol,
						TotalTokens: nextMeta.tokens,
					},
					lastAtMs: rec.CreatedAtMs,
				})
				roundIdxByID[rec.ID] = newIdx
				curRoundIdx = newIdx
				seen[rec.ID] = nextMeta
			} else {
				targetIdx := curRoundIdx
				if existed && prev.roundIdx >= 0 && int(prev.roundIdx) < len(rounds) {
					targetIdx = prev.roundIdx
				} else if rec.RoundID != "" {
					if mapped, ok := roundIdxByID[rec.RoundID]; ok {
						targetIdx = mapped
					}
				}
				isLead := existed && prev.isLead
				nextMeta := buildSeenMeta(&rec, loc, targetIdx, isLead)
				idx.TotalVol += nextMeta.vol
				if targetIdx >= 0 && int(targetIdx) < len(rounds) {
					rs := &rounds[targetIdx]
					rs.slot.Volume += nextMeta.vol
					rs.slot.TotalTokens += nextMeta.tokens
					if end := recordEndMs(&rec); end > rs.lastAtMs {
						rs.lastAtMs = end
					}
					if isLead {
						rs.leadTombstoned = false
						rs.slot.LeadSeg = loc.Seg
						rs.slot.LeadOffset = loc.Offset
						rs.slot.LeadLen = loc.Length
					} else {
						if !existed {
							rs.nonLeadIDs = append(rs.nonLeadIDs, rec.ID)
						}
						rs.applyMidMeta(nextMeta)
					}
				}
				seen[rec.ID] = nextMeta
			}

			if rErr != nil {
				break
			}
		}
		_ = f.Close()
	}

	// Materialize surviving rounds with settled FinalReply, MidCount, HasError, HasPinned, and Interrupted flags.
	surviving := make([]int, 0, len(rounds))
	for i := range rounds {
		rs := &rounds[i]
		if rs.leadTombstoned {
			hasLiveNonLead := false
			for _, id := range rs.nonLeadIDs {
				if m, ok := seen[id]; ok && !m.tombstoned {
					hasLiveNonLead = true
					break
				}
			}
			if !hasLiveNonLead {
				continue
			}
		}
		surviving = append(surviving, i)
	}

	for pos, rPos := range surviving {
		rs := &rounds[rPos]
		var liveNonLead int
		var hasFinal bool
		var finalLoc EventLoc
		for _, id := range rs.nonLeadIDs {
			m, ok := seen[id]
			if !ok || m.tombstoned {
				continue
			}
			liveNonLead++
			if m.isFinalKind && !m.isStreaming {
				hasFinal = true
				finalLoc = m.loc
			} else if hasFinal && !m.isPinned {
				hasFinal = false
			}
		}

		if hasFinal {
			rs.slot.FinalSeg = finalLoc.Seg
			rs.slot.FinalOffset = finalLoc.Offset
			rs.slot.FinalLen = finalLoc.Length
			rs.slot.Flags |= roundFlagHasFinal
			rs.slot.MidCount = uint32(max(0, liveNonLead-1))
		} else {
			rs.slot.FinalSeg = 0
			rs.slot.FinalOffset = 0
			rs.slot.FinalLen = 0
			rs.slot.Flags &^= roundFlagHasFinal
			rs.slot.MidCount = uint32(liveNonLead)
			if pos < len(surviving)-1 {
				rs.slot.Flags |= roundFlagInterrupted
			}
		}

		if rs.errorCount > 0 {
			rs.slot.Flags |= roundFlagHasError
		} else {
			rs.slot.Flags &^= roundFlagHasError
		}
		if rs.pinCount > 0 {
			rs.slot.Flags |= roundFlagHasPinned
		} else {
			rs.slot.Flags &^= roundFlagHasPinned
		}

		if rs.lastAtMs > rs.slot.StartedAtMs {
			rs.slot.EndedAtMs = rs.lastAtMs
			rs.slot.DurationMs = uint64(rs.lastAtMs - rs.slot.StartedAtMs)
		} else {
			rs.slot.EndedAtMs = rs.slot.StartedAtMs
			rs.slot.DurationMs = 0
		}

		rs.slot.RoundIDRef = idx.StrArena.AppendString(rs.leadID)
		pushedIdx := idx.Rounds.Push(rs.slot)
		if rs.leadID != "" {
			idx.RoundByID[rs.leadID] = pushedIdx
		}
	}

	_ = WriteRoundsIdxFile(convDir, idx, false)
	return idx, nil
}
