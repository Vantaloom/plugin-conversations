package store

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// GetRoundEvents expands the inner tool/mid events of a specific round (excluding FinalReply),
// or paginates across the conversation's latest rounds when round_id is omitted.
// Returns ErrConversationNotFound if the conversation does not exist, and ErrRoundNotFound if a non-empty round_id does not exist.
func (e *Engine) GetRoundEvents(req *conversationsv1.GetRoundEventsRequest) ([]*conversationsv1.ConversationEventItem, *commonv1.PageMeta, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	roundID := strings.TrimSpace(req.GetRoundId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, nil, ErrConversationNotFound
	}

	ce.writeMu.Lock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, err
	}

	if roundID == "" {
		totalRounds := idx.Rounds.Len()
		if totalRounds == 0 {
			ce.writeMu.Unlock()
			return nil, &commonv1.PageMeta{}, nil
		}
		roundLimit := 25
		rEnd := totalRounds
		if cur := strings.TrimSpace(req.GetPage().GetCursor()); cur != "" {
			if p, pErr := strconv.Atoi(cur); pErr == nil {
				rEnd = max(0, min(totalRounds, p))
			}
		}
		rStart := max(0, rEnd-roundLimit)
		var out []*conversationsv1.ConversationEventItem
		for ri := rStart; ri < rEnd; ri++ {
			slot := idx.Rounds.Get(uint32(ri))
			if leadRec, lErr := ReadEventAt(ce.dir, e.fdPool, slot.LeadSeg, slot.LeadOffset, slot.LeadLen); lErr == nil {
				out = append(out, ToProtoEvent(leadRec))
			}
			if mids, mErr := ReadRoundSpanEvents(ce.dir, e.fdPool, idx, ri, false, false); mErr == nil {
				for _, mr := range mids {
					if liveOverride, ok := ce.liveEvents[mr.ID]; ok {
						mr = liveOverride
					}
					out = append(out, ToProtoEvent(mr))
				}
			}
		}
		evTotal := idx.EventCount
		ce.writeMu.Unlock()
		var prevCur string
		if rStart > 0 {
			prevCur = strconv.Itoa(rStart)
		}
		return out, &commonv1.PageMeta{
			PrevCursor: prevCur,
			HasEarlier: rStart > 0,
			HasMore:    rEnd < totalRounds,
			TotalCount: evTotal,
		}, nil
	}

	rIdx, ok := idx.RoundByID[roundID]
	if !ok {
		ce.writeMu.Unlock()
		return nil, nil, ErrRoundNotFound
	}
	recs, err := ReadRoundSpanEvents(ce.dir, e.fdPool, idx, int(rIdx), true, false)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, err
	}
	for i, mr := range recs {
		if liveOverride, ok := ce.liveEvents[mr.ID]; ok {
			recs[i] = liveOverride
		}
	}
	ce.writeMu.Unlock()

	total := len(recs)
	limit := int(req.GetPage().GetLimit())
	if limit <= 0 || limit > 2000 {
		limit = 2000
	}
	startIdx := 0
	if cur := strings.TrimSpace(req.GetPage().GetCursor()); cur != "" {
		if p, pErr := strconv.Atoi(cur); pErr == nil {
			startIdx = max(0, min(total, p))
		}
	}
	endIdx := min(total, startIdx+limit)
	out := make([]*conversationsv1.ConversationEventItem, 0, endIdx-startIdx)
	for _, r := range recs[startIdx:endIdx] {
		out = append(out, ToProtoEvent(r))
	}
	var nextCur string
	if endIdx < total {
		nextCur = strconv.Itoa(endIdx)
	}
	return out, &commonv1.PageMeta{
		NextCursor: nextCur,
		HasMore:    endIdx < total,
		TotalCount: uint64(total),
	}, nil
}

func (e *Engine) findEventInSegmentsLocked(ce *convEntry, idx *ConvIndex, evID string) (*DiskEventRecord, EventLoc, bool) {
	if ce.eventFile != nil {
		_ = ce.eventFile.Sync()
	}
	needle := []byte(`"id":"` + evID + `"`)
	var best *DiskEventRecord
	var bestLoc EventLoc

	for seg := uint16(0); seg <= idx.LastSeg; seg++ {
		segPath := eventSegmentPath(ce.dir, seg)
		f, err := os.Open(segPath)
		if err != nil {
			continue
		}
		sc := newBufioScanner16M(f)
		var off uint64
		for sc.Scan() {
			line := sc.Bytes()
			lineLen := uint64(len(line)) + 1
			if bytes.Contains(line, needle) {
				var cand DiskEventRecord
				if json.Unmarshal(line, &cand) == nil && cand.ID == evID {
					if cand.Tombstone {
						best = nil
					} else if best == nil || cand.Rev >= best.Rev {
						cp := cand
						best = &cp
						bestLoc = EventLoc{Seg: seg, Offset: off, Length: uint32(lineLen)}
					}
				}
			}
			off += lineLen
		}
		_ = f.Close()
	}
	return best, bestLoc, best != nil
}

func (e *Engine) rewriteEventInSegmentAndRebuildLocked(ce *convEntry, idx *ConvIndex, updated *DiskEventRecord) error {
	if ce.eventFile != nil {
		_ = ce.eventFile.Sync()
		_ = ce.eventFile.Close()
		ce.eventFile = nil
	}
	e.fdPool.InvalidatePrefix(ce.dir)

	encodedUpdated, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	needle := []byte(`"id":"` + updated.ID + `"`)

	for seg := uint16(0); seg <= idx.LastSeg; seg++ {
		segPath := eventSegmentPath(ce.dir, seg)
		rawSeg, rErr := os.ReadFile(segPath)
		if rErr != nil || !bytes.Contains(rawSeg, needle) {
			continue
		}
		var out bytes.Buffer
		out.Grow(len(rawSeg) + len(encodedUpdated))
		replacedFirst := false
		for _, line := range bytes.Split(rawSeg, []byte("\n")) {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			if bytes.Contains(trimmed, needle) {
				var cand DiskEventRecord
				if json.Unmarshal(trimmed, &cand) == nil && cand.ID == updated.ID {
					if !replacedFirst {
						out.Write(encodedUpdated)
						out.WriteByte('\n')
						replacedFirst = true
					}
					continue
				}
			}
			out.Write(trimmed)
			out.WriteByte('\n')
		}
		e.fdPool.InvalidatePrefix(ce.dir)
		if err := AtomicWriteFile(segPath, out.Bytes(), true); err != nil {
			return err
		}
	}

	e.fdPool.InvalidatePrefix(ce.dir)
	rebuilt, err := RebuildIndexFromJSONL(ce.dir, e.fdPool)
	if err != nil {
		return err
	}
	ce.idx = rebuilt
	ce.dirtyIndex = false
	ce.mu.Lock()
	ce.header.RoundCount = uint32(rebuilt.Rounds.Len())
	ce.header.EventCount = rebuilt.EventCount
	ce.header.TotalVolume = rebuilt.TotalVol
	ce.header.Revision++
	ce.header.UpdatedAtUnixMs = time.Now().UnixMilli()
	ce.mu.Unlock()
	ce.dirtyManifest = false
	return writeManifestLocked(ce, false)
}

func (e *Engine) RemoveEvent(convID, evID string) (bool, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return false, ErrConversationNotFound
	}
	evID = strings.TrimSpace(evID)
	if evID == "" {
		return false, nil
	}
	ce.writeMu.Lock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return false, err
	}

	_, wasLive := ce.liveEvents[evID]
	delete(ce.liveEvents, evID)
	delete(ce.liveBaseline, evID)
	delete(idx.RecentLocs, evID)
	delete(idx.BlobByEvID, evID)

	if ce.eventFile != nil {
		_ = ce.eventFile.Sync()
		_ = ce.eventFile.Close()
		ce.eventFile = nil
	}
	e.fdPool.InvalidatePrefix(ce.dir)

	needle := []byte(`"id":"` + evID + `"`)
	removedOnDisk := false
	for seg := uint16(0); seg <= idx.LastSeg; seg++ {
		segPath := eventSegmentPath(ce.dir, seg)
		rawSeg, rErr := os.ReadFile(segPath)
		if rErr != nil || !bytes.Contains(rawSeg, needle) {
			continue
		}
		var out bytes.Buffer
		out.Grow(len(rawSeg))
		segChanged := false
		for _, line := range bytes.Split(rawSeg, []byte("\n")) {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			if bytes.Contains(trimmed, needle) {
				var cand DiskEventRecord
				if json.Unmarshal(trimmed, &cand) == nil && cand.ID == evID {
					segChanged = true
					removedOnDisk = true
					continue
				}
			}
			out.Write(trimmed)
			out.WriteByte('\n')
		}
		if segChanged {
			e.fdPool.InvalidatePrefix(ce.dir)
			if wErr := AtomicWriteFile(segPath, out.Bytes(), true); wErr != nil {
				ce.writeMu.Unlock()
				return false, wErr
			}
		}
	}

	if !wasLive && !removedOnDisk {
		ce.writeMu.Unlock()
		return false, nil
	}

	e.fdPool.InvalidatePrefix(ce.dir)
	rebuilt, rErr := RebuildIndexFromJSONL(ce.dir, e.fdPool)
	if rErr != nil {
		ce.writeMu.Unlock()
		return false, rErr
	}
	ce.idx = rebuilt
	ce.dirtyIndex = false
	ce.mu.Lock()
	ce.header.RoundCount = uint32(rebuilt.Rounds.Len())
	ce.header.EventCount = rebuilt.EventCount
	ce.header.TotalVolume = rebuilt.TotalVol
	ce.header.Revision++
	ce.header.UpdatedAtUnixMs = time.Now().UnixMilli()
	ce.mu.Unlock()
	if mErr := writeManifestLocked(ce, false); mErr != nil {
		ce.dirtyManifest = true
		ce.writeMu.Unlock()
		return false, mErr
	}
	ce.dirtyManifest = false
	ce.writeMu.Unlock()

	e.broadcastEventRemove(convID, evID)
	return true, nil
}

func (e *Engine) TruncateAfterRound(convID, roundID string, inclusive bool) (*conversationsv1.ConversationItem, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, err
	}
	e.flushLiveEventsLocked(ce, idx)

	rIdx, ok := idx.RoundByID[strings.TrimSpace(roundID)]
	if !ok {
		ce.writeMu.Unlock()
		return nil, ErrRoundNotFound
	}

	var cutSeg uint16
	var cutOff uint64
	needCut := false
	if inclusive {
		slot := idx.Rounds.Get(rIdx)
		cutSeg = slot.LeadSeg
		cutOff = slot.LeadOffset
		needCut = true
	} else if int(rIdx)+1 < idx.Rounds.Len() {
		nextSlot := idx.Rounds.Get(rIdx + 1)
		cutSeg = nextSlot.LeadSeg
		cutOff = nextSlot.LeadOffset
		needCut = true
	}

	if needCut {
		if ce.eventFile != nil {
			_ = ce.eventFile.Sync()
			_ = ce.eventFile.Close()
			ce.eventFile = nil
		}
		clear(ce.liveEvents)
		clear(ce.liveBaseline)
		e.fdPool.InvalidatePrefix(ce.dir)

		cutPath := eventSegmentPath(ce.dir, cutSeg)
		if err := os.Truncate(cutPath, int64(cutOff)); err != nil && !os.IsNotExist(err) {
			ce.writeMu.Unlock()
			return nil, err
		}
		for seg := cutSeg + 1; seg <= idx.LastSeg; seg++ {
			_ = os.Remove(eventSegmentPath(ce.dir, seg))
		}
		e.fdPool.InvalidatePrefix(ce.dir)

		rebuilt, rErr := RebuildIndexFromJSONL(ce.dir, e.fdPool)
		if rErr != nil {
			ce.writeMu.Unlock()
			return nil, rErr
		}
		ce.idx = rebuilt
		ce.dirtyIndex = false
		ce.mu.Lock()
		ce.header.RoundCount = uint32(rebuilt.Rounds.Len())
		ce.header.EventCount = rebuilt.EventCount
		ce.header.TotalVolume = rebuilt.TotalVol
		ce.header.Revision++
		ce.header.UpdatedAtUnixMs = time.Now().UnixMilli()
		ce.mu.Unlock()
		_ = writeManifestLocked(ce, false)
		ce.dirtyManifest = false
	}

	ce.mu.RLock()
	cp := cloneConvItem(ce.header)
	ce.mu.RUnlock()
	ce.writeMu.Unlock()

	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_UPSERT, cp)
	return cp, nil
}
