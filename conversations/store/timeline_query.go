package store

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func (e *Engine) GetTimelineIndex(convID string) ([]*conversationsv1.TimelineRoundTick, error) {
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
	slots := idx.Rounds.Slice()
	ticks := make([]*conversationsv1.TimelineRoundTick, len(slots))
	for i := range slots {
		s := &slots[i]
		ticks[i] = &conversationsv1.TimelineRoundTick{
			RoundId:         idx.StrArena.String(s.RoundIDRef),
			RoundIndex:      uint32(i),
			StartedAtUnixMs: s.StartedAtMs,
			EndedAtUnixMs:   s.EndedAtMs,
			Volume:          s.Volume,
			MidEventCount:   s.MidCount,
			ToolCount:       s.ToolCount,
			HasError:        (s.Flags & roundFlagHasError) != 0,
			Interrupted:     (s.Flags & roundFlagInterrupted) != 0,
		}
	}
	ce.writeMu.Unlock()
	return ticks, nil
}

func (e *Engine) GetRoundPreview(convID, roundID string) (*conversationsv1.GetRoundPreviewResponse, error) {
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
	rIdx, ok := idx.RoundByID[strings.TrimSpace(roundID)]
	if !ok {
		ce.writeMu.Unlock()
		return nil, ErrRoundNotFound
	}
	slot := idx.Rounds.Get(rIdx)
	ce.writeMu.Unlock()

	rec, err := ReadEventAt(ce.dir, e.fdPool, slot.LeadSeg, slot.LeadOffset, slot.LeadLen)
	if err != nil {
		return nil, err
	}
	preview := rec.Title
	if utf8.RuneCountInString(preview) > 600 {
		runes := []rune(preview)
		preview = string(runes[:600])
	}
	return &conversationsv1.GetRoundPreviewResponse{
		RoundId:         rec.ID,
		RoundIndex:      rIdx,
		PreviewText:     preview,
		Sender:          "你",
		CreatedAtUnixMs: rec.CreatedAtMs,
		Attachments:     diskAttsToProto(rec.Attachments),
	}, nil
}

func (e *Engine) ListRounds(req *conversationsv1.ListRoundsRequest) ([]*conversationsv1.RoundSummary, *commonv1.PageMeta, bool, int64, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, nil, false, 0, ErrConversationNotFound
	}

	ce.writeMu.Lock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, false, 0, err
	}
	ce.mu.RLock()
	running := ce.header.GetRunning()
	runStartedAt := ce.header.GetRunStartedAtUnixMs()
	ce.mu.RUnlock()

	dir := req.GetPage().GetDirection()
	cur := strings.TrimSpace(req.GetPage().GetCursor())
	aroundID := strings.TrimSpace(req.GetPage().GetAroundId())

	var aroundAnchor int
	if dir == commonv1.PageDirection_PAGE_DIRECTION_AROUND && aroundID != "" {
		hit, ok := idx.RoundByID[aroundID]
		if !ok {
			ce.writeMu.Unlock()
			return nil, nil, false, 0, ErrRoundNotFound
		}
		aroundAnchor = int(hit)
	}

	total := idx.Rounds.Len()
	if total == 0 {
		ce.writeMu.Unlock()
		return nil, &commonv1.PageMeta{TotalCount: 0}, running, runStartedAt, nil
	}

	limit := int(req.GetPage().GetLimit())
	if limit <= 0 {
		limit = 60
	}
	if limit > 500 {
		limit = 500
	}

	var startIdx, endIdx int
	switch {
	case dir == commonv1.PageDirection_PAGE_DIRECTION_AROUND && aroundID != "":
		half := limit / 2
		startIdx = max(0, aroundAnchor-half)
		endIdx = min(total, startIdx+limit)
		if endIdx-startIdx < limit {
			startIdx = max(0, endIdx-limit)
		}

	case dir == commonv1.PageDirection_PAGE_DIRECTION_FORWARD:
		startIdx = 0
		if cur != "" {
			if p, pErr := strconv.Atoi(cur); pErr == nil {
				startIdx = max(0, min(total, p))
			}
		}
		endIdx = min(total, startIdx+limit)

	default:
		endIdx = total
		if cur != "" {
			if p, pErr := strconv.Atoi(cur); pErr == nil {
				endIdx = max(0, min(total, p))
			}
		}
		startIdx = max(0, endIdx-limit)
	}

	winCount := endIdx - startIdx
	winSlots := make([]RoundSlot, winCount)
	winRoundIDs := make([]string, winCount)
	for k := range winCount {
		s := idx.Rounds.Get(uint32(startIdx + k))
		winSlots[k] = s
		winRoundIDs[k] = idx.StrArena.String(s.RoundIDRef)
	}
	ce.writeMu.Unlock()

	type segWindow struct {
		minOff uint64
		maxEnd uint64
		buf    []byte
	}
	segSpans := make(map[uint16]*segWindow, 2)
	addSpan := func(seg uint16, off uint64, length uint32) {
		if length == 0 {
			return
		}
		end := off + uint64(length)
		if sw, ok := segSpans[seg]; ok {
			if off < sw.minOff {
				sw.minOff = off
			}
			if end > sw.maxEnd {
				sw.maxEnd = end
			}
		} else {
			segSpans[seg] = &segWindow{minOff: off, maxEnd: end}
		}
	}
	for k := range winCount {
		s := winSlots[k]
		addSpan(s.LeadSeg, s.LeadOffset, s.LeadLen)
		if (s.Flags&roundFlagHasFinal) != 0 && s.FinalLen > 0 {
			addSpan(s.FinalSeg, s.FinalOffset, s.FinalLen)
		}
	}
	for seg, sw := range segSpans {
		spanLen := sw.maxEnd - sw.minOff
		if spanLen > 0 && spanLen <= 16*1024*1024 {
			buf := make([]byte, int(spanLen))
			if n, rErr := e.fdPool.ReadAt(eventSegmentPath(ce.dir, seg), buf, int64(sw.minOff)); rErr == nil && n > 0 {
				sw.buf = buf[:n]
			}
		}
	}

	readEventFast := func(seg uint16, off uint64, length uint32) (*DiskEventRecord, error) {
		if sw := segSpans[seg]; sw != nil && sw.buf != nil && off >= sw.minOff {
			relStart := int(off - sw.minOff)
			relEnd := relStart + int(length)
			if relEnd <= len(sw.buf) {
				trimmed := bytes.TrimSpace(sw.buf[relStart:relEnd])
				var rec DiskEventRecord
				if err := json.Unmarshal(trimmed, &rec); err == nil {
					return &rec, nil
				}
			}
		}
		return ReadEventAt(ce.dir, e.fdPool, seg, off, length)
	}

	summaries := make([]*conversationsv1.RoundSummary, 0, winCount)
	for k := range winCount {
		absIdx := startIdx + k
		s := winSlots[k]
		rid := winRoundIDs[k]
		isLast := absIdx == total-1
		isLive := isLast && running

		leadRec, lErr := readEventFast(s.LeadSeg, s.LeadOffset, s.LeadLen)
		if lErr != nil {
			continue
		}

		var finalEv *conversationsv1.ConversationEventItem
		hasFinal := (s.Flags & roundFlagHasFinal) != 0
		if hasFinal && s.FinalLen > 0 {
			if fRec, fErr := readEventFast(s.FinalSeg, s.FinalOffset, s.FinalLen); fErr == nil {
				finalEv = ToProtoEvent(fRec)
			}
		}

		var pinnedEvs []*conversationsv1.ConversationEventItem
		if (s.Flags & roundFlagHasPinned) != 0 {
			ce.writeMu.Lock()
			if curIdx, iErr := e.ensureIndexLocked(ce); iErr == nil {
				if recs, pErr := ReadRoundSpanEvents(ce.dir, e.fdPool, curIdx, absIdx, true, true); pErr == nil {
					for _, pr := range recs {
						pinnedEvs = append(pinnedEvs, ToProtoEvent(pr))
					}
				}
			}
			ce.writeMu.Unlock()
		}

		var inlineEvs []*conversationsv1.ConversationEventItem
		if isLive || (!hasFinal && (s.Flags&roundFlagInterrupted) == 0 && s.MidCount > 0) {
			const maxInlineMidEvents = 120
			ce.writeMu.Lock()
			if curIdx, iErr := e.ensureIndexLocked(ce); iErr == nil {
				if recs, mErr := ReadRoundSpanEvents(ce.dir, e.fdPool, curIdx, absIdx, false, false); mErr == nil {
					if len(recs) > maxInlineMidEvents {
						recs = recs[len(recs)-maxInlineMidEvents:]
					}
					for _, mr := range recs {
						if liveOverride, ok := ce.liveEvents[mr.ID]; ok {
							mr = liveOverride
						}
						inlineEvs = append(inlineEvs, ToProtoEvent(mr))
					}
				}
			}
			ce.writeMu.Unlock()
		}

		summaries = append(summaries, &conversationsv1.RoundSummary{
			RoundId:         rid,
			RoundIndex:      uint32(absIdx),
			StartedAtUnixMs: s.StartedAtMs,
			EndedAtUnixMs:   s.EndedAtMs,
			DurationMs:      s.DurationMs,
			Volume:          s.Volume,
			TotalTokens:     s.TotalTokens,
			MidEventCount:   s.MidCount,
			ToolCount:       s.ToolCount,
			ThoughtCount:    uint32(s.ThoughtCount),
			ReadCount:       uint32(s.ReadCount),
			EditCount:       uint32(s.EditCount),
			SearchCount:     uint32(s.SearchCount),
			CommandCount:    uint32(s.CommandCount),
			HasError:        (s.Flags & roundFlagHasError) != 0,
			Interrupted:     (s.Flags & roundFlagInterrupted) != 0,
			Live:            isLive,
			LeadEvent:       ToProtoEvent(leadRec),
			PinnedEvents:    pinnedEvs,
			FinalReply:      finalEv,
			InlineEvents:    inlineEvs,
		})
	}

	hasEarlier := startIdx > 0
	hasMore := endIdx < total
	var prevCur, nextCur string
	if hasEarlier {
		prevCur = strconv.Itoa(startIdx)
	}
	if hasMore {
		nextCur = strconv.Itoa(endIdx)
	}

	meta := &commonv1.PageMeta{
		PrevCursor: prevCur,
		NextCursor: nextCur,
		HasEarlier: hasEarlier,
		HasMore:    hasMore,
		TotalCount: uint64(total),
	}
	return summaries, meta, running, runStartedAt, nil
}
