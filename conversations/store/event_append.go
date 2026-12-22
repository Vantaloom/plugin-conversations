package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

// recordEndMs is when an event's work ended: its creation plus its own duration. An event patched to done keeps its
// creation time and carries how long it took (a compaction, a long command), so a round that ends with one ends at
// creation + duration, not at its start (a compaction-only round read 「工作了 0s」).
func recordEndMs(rec *DiskEventRecord) int64 {
	return rec.CreatedAtMs + int64(rec.DurationMs)
}

func (e *Engine) reconcileRoundEventDeltaLocked(
	ce *convEntry,
	idx *ConvIndex,
	roundIdx uint32,
	isLead bool,
	prior *DiskEventRecord,
	updated *DiskEventRecord,
) {
	oldVol := RecordVolume(prior)
	newVol := RecordVolume(updated)
	idx.TotalVol = subUint64Sat(idx.TotalVol, oldVol) + newVol

	if int(roundIdx) >= idx.Rounds.Len() {
		return
	}
	r := idx.Rounds.Ptr(roundIdx)
	r.Volume = subUint64Sat(r.Volume, oldVol) + newVol
	r.TotalTokens = subUint64Sat(r.TotalTokens, prior.Tokens) + updated.Tokens
	if end := recordEndMs(updated); end > r.StartedAtMs && end > r.EndedAtMs {
		r.EndedAtMs = end
		r.DurationMs = uint64(end - r.StartedAtMs)
	}
	if isLead {
		return
	}

	removeMidClassFromSlot(r, classifyMidKind(prior.Kind))
	applyMidClassToSlot(r, classifyMidKind(updated.Kind))

	if isMidRecordError(updated) {
		r.Flags |= roundFlagHasError
	} else if isMidRecordError(prior) {
		r.Flags &^= roundFlagHasError
		if recs, sErr := ReadRoundSpanEvents(ce.dir, e.fdPool, idx, int(roundIdx), false, false); sErr == nil {
			for _, mr := range recs {
				if liveOv, ok := ce.liveEvents[mr.ID]; ok {
					mr = liveOv
				}
				if isMidRecordError(mr) {
					r.Flags |= roundFlagHasError
					break
				}
			}
		}
	}

	if isPinnedRecord(updated.Kind, updated.Status) {
		r.Flags |= roundFlagHasPinned
	} else if isPinnedRecord(prior.Kind, prior.Status) {
		r.Flags &^= roundFlagHasPinned
		if recs, sErr := ReadRoundSpanEvents(ce.dir, e.fdPool, idx, int(roundIdx), false, true); sErr == nil && len(recs) > 0 {
			r.Flags |= roundFlagHasPinned
		}
	}
}

// AppendEvent appends a structured event into the conversation's Single-Writer log,
// offloading >4KiB text payloads and RawInput/RawOutput into blobs-NNNN.pack and failing fast on any packfile I/O error.
func (e *Engine) AppendEvent(req *conversationsv1.AppendConversationEventRequest) (*conversationsv1.ConversationEventItem, *conversationsv1.ConversationItem, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, nil, ErrConversationNotFound
	}
	in := req.GetEvent()
	if in == nil {
		return nil, nil, errors.New("store: event is required")
	}

	ce.writeMu.Lock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, err
	}

	evID := strings.TrimSpace(in.GetId())
	if evID == "" {
		evID = GenerateID(in.GetKind())
	}
	now := in.GetCreatedAtUnixMs()
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	title, _ := arena.NormalizeLF(in.GetTitle())
	detailSrc := req.GetFullDetail()
	if detailSrc == "" {
		detailSrc = in.GetDetail()
	}
	cleanDetail, _ := arena.NormalizeLF(detailSrc)

	var detailBlob, rawInBlob, rawOutBlob *DiskBlobRef
	inlineDetail := cleanDetail
	if len(cleanDetail) > InlineTextThreshold {
		if detailBlob, err = e.offloadTextBlobLocked(ce, cleanDetail, "text/plain; charset=utf-8"); err != nil {
			ce.writeMu.Unlock()
			return nil, nil, err
		}
		inlineDetail = ""
	}
	if rawIn := req.GetRawInput(); len(rawIn) > 0 {
		if rawInBlob, err = e.offloadTextBlobLocked(ce, rawIn, "application/json"); err != nil {
			ce.writeMu.Unlock()
			return nil, nil, err
		}
	}
	if rawOut := req.GetRawOutput(); len(rawOut) > 0 {
		if rawOutBlob, err = e.offloadTextBlobLocked(ce, rawOut, "text/plain; charset=utf-8"); err != nil {
			ce.writeMu.Unlock()
			return nil, nil, err
		}
	}

	var payloadRaw json.RawMessage
	if pj := strings.TrimSpace(in.GetPayloadJson()); pj != "" {
		normPJ, _ := arena.NormalizeLF(pj)
		payloadRaw = json.RawMessage(normPJ)
	}

	roundID := strings.TrimSpace(in.GetRoundId())
	if roundID == "" && idx.Rounds.Len() > 0 {
		lastSlot := idx.Rounds.Ptr(uint32(idx.Rounds.Len() - 1))
		roundID = idx.StrArena.String(lastSlot.RoundIDRef)
	}

	prevLoc, existedInIdx := idx.RecentLocs[evID]
	var priorDisk *DiskEventRecord
	if existedInIdx {
		if base, hasBase := ce.liveBaseline[evID]; hasBase {
			cpBase := base
			priorDisk = &cpBase
		} else if pr, rErr := ReadEventAt(ce.dir, e.fdPool, prevLoc.Seg, prevLoc.Offset, prevLoc.Length); rErr == nil {
			priorDisk = pr
		}
	}
	if existedInIdx && priorDisk != nil && priorDisk.RoundID != "" && roundID != "" && priorDisk.RoundID != roundID && !IsRoundCutRecord(priorDisk) {
		evID = evID + "--" + roundID
		prevLoc, existedInIdx = idx.RecentLocs[evID]
		priorDisk = nil
		if existedInIdx {
			if base, hasBase := ce.liveBaseline[evID]; hasBase {
				cpBase := base
				priorDisk = &cpBase
			} else if pr, rErr := ReadEventAt(ce.dir, e.fdPool, prevLoc.Seg, prevLoc.Offset, prevLoc.Length); rErr == nil {
				priorDisk = pr
			}
		}
	}

	rec := &DiskEventRecord{
		ID:          evID,
		Seq:         idx.NextSeq,
		Rev:         max(1, in.GetRev()),
		RoundID:     roundID,
		RunID:       in.GetRunId(),
		Kind:        in.GetKind(),
		Title:       title,
		Detail:      inlineDetail,
		DetailBlob:  detailBlob,
		RawInBlob:   rawInBlob,
		RawOutBlob:  rawOutBlob,
		Status:      in.GetStatus(),
		ToolPhase:   in.GetToolPhase(),
		ActionLabel: in.GetActionLabel(),
		Meta:        in.GetMeta(),
		ModelLabel:  in.GetModelLabel(),
		IsStreaming: in.GetIsStreaming(),
		WakeAnchor:  in.GetWakeAnchor(),
		CreatedAtMs: now,
		DurationMs:  in.GetDurationMs(),
		Tokens:      in.GetTokens(),
		Attachments: protoAttsToDisk(in.GetAttachments()),
		Payload:     payloadRaw,
	}

	loc, err := e.appendJSONLRecordLocked(ce, idx, rec)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, err
	}
	idx.NextSeq++
	idx.RecentLocs[evID] = loc
	if detailBlob != nil {
		idx.BlobByEvID[evID] = detailBlob.BlobID
	} else if rawOutBlob != nil {
		idx.BlobByEvID[evID] = rawOutBlob.BlobID
	}

	if rec.IsStreaming {
		if ce.liveEvents == nil {
			ce.liveEvents = make(map[string]*DiskEventRecord)
		}
		if ce.liveBaseline == nil {
			ce.liveBaseline = make(map[string]DiskEventRecord)
		}
		cpRec := *rec
		ce.liveEvents[evID] = &cpRec
		ce.liveBaseline[evID] = *rec
	} else {
		delete(ce.liveEvents, evID)
		delete(ce.liveBaseline, evID)
	}

	vol := RecordVolume(rec)
	if !existedInIdx {
		idx.EventCount++
		idx.TotalVol += vol
	}

	if !existedInIdx && IsRoundCutRecord(rec) {
		ref := idx.StrArena.AppendString(evID)
		rIdx := idx.Rounds.Push(RoundSlot{
			RoundIDRef:  ref,
			LeadSeg:     loc.Seg,
			LeadOffset:  loc.Offset,
			LeadLen:     loc.Length,
			StartedAtMs: now,
			EndedAtMs:   now,
			Volume:      vol,
			TotalTokens: rec.Tokens,
		})
		idx.RoundByID[evID] = rIdx
	} else if idx.Rounds.Len() > 0 {
		lastRoundIdx := uint32(idx.Rounds.Len() - 1)
		lastR := idx.Rounds.Ptr(lastRoundIdx)
		if !existedInIdx {
			lastR.Volume += vol
			lastR.TotalTokens += rec.Tokens
			if end := max(now, recordEndMs(rec)); end > lastR.StartedAtMs && end > lastR.EndedAtMs {
				lastR.EndedAtMs = end
				lastR.DurationMs = uint64(end - lastR.StartedAtMs)
			}
			ClassifyMidRecord(lastR, rec)
			if (rec.Kind == "assistant" || rec.Kind == "done") && !rec.IsStreaming {
				if (lastR.Flags & roundFlagHasFinal) != 0 {
					lastR.MidCount++
				}
				lastR.FinalSeg = loc.Seg
				lastR.FinalOffset = loc.Offset
				lastR.FinalLen = loc.Length
				lastR.Flags |= roundFlagHasFinal
			} else {
				lastR.MidCount++
				if (lastR.Flags&roundFlagHasFinal) != 0 && rec.Kind != "view" {
					lastR.Flags &^= roundFlagHasFinal
					lastR.MidCount++
				}
			}
		} else {
			if priorDisk != nil {
				_, isLead := idx.RoundByID[evID]
				e.reconcileRoundEventDeltaLocked(ce, idx, lastRoundIdx, isLead, priorDisk, rec)
			}
			if (rec.Kind == "assistant" || rec.Kind == "done") && !rec.IsStreaming {
				hadFinal := (lastR.Flags & roundFlagHasFinal) != 0
				lastR.FinalSeg = loc.Seg
				lastR.FinalOffset = loc.Offset
				lastR.FinalLen = loc.Length
				lastR.Flags |= roundFlagHasFinal
				if !hadFinal && lastR.MidCount > 0 {
					lastR.MidCount--
				}
			}
		}
	}

	ce.mu.Lock()
	ce.header.RoundCount = uint32(idx.Rounds.Len())
	ce.header.EventCount = idx.EventCount
	ce.header.TotalVolume = idx.TotalVol
	ce.header.UpdatedAtUnixMs = now
	ce.header.Revision++
	convSnap := cloneConvItem(ce.header)
	ce.mu.Unlock()

	if !rec.IsStreaming {
		ce.dirtyIndex = true
	}
	ce.dirtyManifest = true
	ce.writeMu.Unlock()

	protoEv := ToProtoEvent(rec)
	e.broadcastEventAppend(convID, convSnap, protoEv)
	return protoEv, convSnap, nil
}

func applyPatchScalarFields(rec *DiskEventRecord, req *conversationsv1.PatchConversationEventRequest) {
	if req.Title != nil {
		rec.Title, _ = arena.NormalizeLF(req.GetTitle())
	}
	if req.AppendTitle != nil {
		chunk, _ := arena.NormalizeLF(req.GetAppendTitle())
		rec.Title += chunk
	}
	if req.Detail != nil {
		rec.Detail, _ = arena.NormalizeLF(req.GetDetail())
		rec.DetailBlob = nil
	}
	if req.AppendDetail != nil {
		chunk, _ := arena.NormalizeLF(req.GetAppendDetail())
		rec.Detail += chunk
	}
	if req.Status != nil {
		rec.Status = req.GetStatus()
	}
	if req.ToolPhase != nil {
		rec.ToolPhase = req.GetToolPhase()
	}
	if req.ActionLabel != nil {
		rec.ActionLabel = req.GetActionLabel()
	}
	if req.MetaLabel != nil {
		rec.Meta = req.GetMetaLabel()
	}
	if req.ModelLabel != nil {
		rec.ModelLabel = req.GetModelLabel()
	}
	if req.IsStreaming != nil {
		rec.IsStreaming = req.GetIsStreaming()
	}
	if req.DurationMs != nil {
		rec.DurationMs = req.GetDurationMs()
	}
	if req.Tokens != nil {
		rec.Tokens = req.GetTokens()
	}
	if req.PayloadJson != nil {
		normPJ, _ := arena.NormalizeLF(req.GetPayloadJson())
		rec.Payload = json.RawMessage(normPJ)
	}
}

// PatchEvent coalesces streaming token deltas in memory (`!final_flush`) and flushes settled revisions to JSONL (`final_flush`),
// failing fast if any PackWriter blob offload fails.
func (e *Engine) PatchEvent(req *conversationsv1.PatchConversationEventRequest) (*conversationsv1.ConversationEventItem, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	evID := strings.TrimSpace(req.GetEventId())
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

	var srcRec, diskBaseline *DiskEventRecord
	if ce.liveEvents != nil {
		srcRec = ce.liveEvents[evID]
		if base, hasBase := ce.liveBaseline[evID]; hasBase {
			cpBase := base
			diskBaseline = &cpBase
		}
	}
	if srcRec == nil {
		if loc, ok := idx.RecentLocs[evID]; ok {
			if loaded, rErr := ReadEventAt(ce.dir, e.fdPool, loc.Seg, loc.Offset, loc.Length); rErr == nil {
				srcRec = loaded
				cpLoaded := *loaded
				diskBaseline = &cpLoaded
			}
		}
	}
	if srcRec == nil {
		if loaded, coldLoc, foundCold := e.findEventInSegmentsLocked(ce, idx, evID); foundCold {
			idx.RecentLocs[evID] = coldLoc
			srcRec = loaded
			cpLoaded := *loaded
			diskBaseline = &cpLoaded
		}
	}
	if srcRec == nil {
		ce.writeMu.Unlock()
		return nil, ErrEventNotFound
	}
	if diskBaseline == nil {
		cpSrc := *srcRec
		diskBaseline = &cpSrc
	}

	working := *srcRec
	rec := &working
	wasStreaming := diskBaseline.IsStreaming
	if req.AppendDetail != nil && req.Detail == nil && rec.Detail == "" && rec.DetailBlob != nil && rec.DetailBlob.BlobID != "" {
		maxHydrate := uint32(64 << 20)
		if rec.DetailBlob.ByteLength > 0 && rec.DetailBlob.ByteLength+1024 > uint64(maxHydrate) {
			maxHydrate = uint32(min(rec.DetailBlob.ByteLength+1024, uint64(^uint32(0))))
		}
		hydrated, hErr := ReadBlobSlice(ce.dir, e.fdPool, e.zstd, rec.DetailBlob.BlobID, nil, nil, maxHydrate)
		if hErr != nil {
			ce.writeMu.Unlock()
			return nil, hErr
		}
		rec.Detail = string(hydrated.Data)
		rec.DetailBlob = nil
	}
	rec.Rev++
	applyPatchScalarFields(rec, req)

	if req.RawInput != nil && len(req.GetRawInput()) > 0 {
		if rec.RawInBlob, err = e.offloadTextBlobLocked(ce, req.GetRawInput(), "application/json"); err != nil {
			ce.writeMu.Unlock()
			return nil, err
		}
	}
	if req.RawOutput != nil && len(req.GetRawOutput()) > 0 {
		if rec.RawOutBlob, err = e.offloadTextBlobLocked(ce, req.GetRawOutput(), "text/plain; charset=utf-8"); err != nil {
			ce.writeMu.Unlock()
			return nil, err
		}
	}

	if req.GetFinalFlush() {
		if len(rec.Detail) > InlineTextThreshold {
			if rec.DetailBlob, err = e.offloadTextBlobLocked(ce, rec.Detail, "text/plain; charset=utf-8"); err != nil {
				ce.writeMu.Unlock()
				return nil, err
			}
			rec.Detail = ""
		}

		needsSegmentRewrite := false
		lastRoundIdx := idx.Rounds.Len() - 1
		if leadRoundIdx, isLead := idx.RoundByID[evID]; isLead {
			if int(leadRoundIdx) < lastRoundIdx {
				needsSegmentRewrite = true
			} else if lastRoundIdx >= 0 {
				slot := idx.Rounds.Get(uint32(lastRoundIdx))
				if slot.MidCount > 0 || (slot.Flags&roundFlagHasFinal) != 0 {
					needsSegmentRewrite = true
				}
			}
		} else if rec.RoundID != "" {
			if rIdx, ok := idx.RoundByID[rec.RoundID]; ok && int(rIdx) < lastRoundIdx {
				needsSegmentRewrite = true
			}
		}

		if needsSegmentRewrite {
			delete(ce.liveEvents, evID)
			delete(ce.liveBaseline, evID)
			if rErr := e.rewriteEventInSegmentAndRebuildLocked(ce, idx, rec); rErr != nil {
				ce.writeMu.Unlock()
				return nil, rErr
			}
		} else {
			loc, aErr := e.appendJSONLRecordLocked(ce, idx, rec)
			if aErr != nil {
				ce.writeMu.Unlock()
				return nil, aErr
			}
			idx.RecentLocs[evID] = loc
			if rec.DetailBlob != nil && rec.DetailBlob.BlobID != "" {
				idx.BlobByEvID[evID] = rec.DetailBlob.BlobID
			} else if rec.RawOutBlob != nil && rec.RawOutBlob.BlobID != "" {
				idx.BlobByEvID[evID] = rec.RawOutBlob.BlobID
			}
			delete(ce.liveEvents, evID)
			delete(ce.liveBaseline, evID)

			if lastRoundIdx >= 0 {
				_, isLead := idx.RoundByID[evID]
				e.reconcileRoundEventDeltaLocked(ce, idx, uint32(lastRoundIdx), isLead, diskBaseline, rec)
				lastR := idx.Rounds.Ptr(uint32(lastRoundIdx))
				if isLead {
					lastR.LeadSeg = loc.Seg
					lastR.LeadOffset = loc.Offset
					lastR.LeadLen = loc.Length
				} else if (rec.Kind == "assistant" || rec.Kind == "done") && !rec.IsStreaming {
					hadFinal := (lastR.Flags & roundFlagHasFinal) != 0
					lastR.FinalSeg = loc.Seg
					lastR.FinalOffset = loc.Offset
					lastR.FinalLen = loc.Length
					lastR.Flags |= roundFlagHasFinal
					if wasStreaming && !hadFinal && lastR.MidCount > 0 {
						lastR.MidCount--
					}
				}
			}
			ce.mu.Lock()
			ce.header.TotalVolume = idx.TotalVol
			ce.header.Revision++
			ce.mu.Unlock()
			ce.dirtyIndex = true
			ce.dirtyManifest = true
		}
	} else {
		if ce.liveEvents == nil {
			ce.liveEvents = make(map[string]*DiskEventRecord)
		}
		if ce.liveBaseline == nil {
			ce.liveBaseline = make(map[string]DiskEventRecord)
		}
		if _, hasBase := ce.liveBaseline[evID]; !hasBase {
			ce.liveBaseline[evID] = *diskBaseline
		}
		if rec.RawOutBlob != nil && rec.RawOutBlob.BlobID != "" {
			idx.BlobByEvID[evID] = rec.RawOutBlob.BlobID
		}
		cpRec := *rec
		ce.liveEvents[evID] = &cpRec
	}

	protoEv := ToProtoEvent(rec)
	ce.writeMu.Unlock()

	e.broadcastEventPatch(convID, protoEv)
	return protoEv, nil
}
