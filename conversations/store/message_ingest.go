package store

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

type sendCached struct {
	conv  *conversationsv1.ConversationItem
	ev    *conversationsv1.ConversationEventItem
	round *conversationsv1.RoundSummary
}

func (e *Engine) checkIdempotent(cmdID string) (any, bool) {
	if cmdID == "" {
		return nil, false
	}
	e.idemMu.Lock()
	defer e.idemMu.Unlock()
	v, ok := e.idemMap[cmdID]
	return v, ok
}

func (e *Engine) recordIdempotent(cmdID string, val any) {
	if cmdID == "" {
		return
	}
	e.idemMu.Lock()
	defer e.idemMu.Unlock()
	if old := e.idemRing[e.idemPos]; old != "" {
		delete(e.idemMap, old)
	}
	e.idemRing[e.idemPos] = cmdID
	e.idemMap[cmdID] = val
	e.idemPos = (e.idemPos + 1) % len(e.idemRing)
}

func (e *Engine) readExistingRoundResultLocked(
	ce *convEntry,
	idx *ConvIndex,
	rIdx uint32,
	evID string,
) (*conversationsv1.ConversationItem, *conversationsv1.ConversationEventItem, *conversationsv1.RoundSummary, error) {
	slot := idx.Rounds.Get(rIdx)
	roundID := idx.StrArena.String(slot.RoundIDRef)

	var leadRec *DiskEventRecord
	if ce.liveEvents != nil {
		leadRec = ce.liveEvents[roundID]
	}
	if leadRec == nil {
		var err error
		leadRec, err = ReadEventAt(ce.dir, e.fdPool, slot.LeadSeg, slot.LeadOffset, slot.LeadLen)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	var userProtoEv *conversationsv1.ConversationEventItem
	leadProtoEv := ToProtoEvent(leadRec)
	if evID == "" || evID == leadRec.ID {
		userProtoEv = CloneProtoEvent(leadProtoEv)
	} else {
		if ce.liveEvents != nil {
			if lr, ok := ce.liveEvents[evID]; ok {
				userProtoEv = ToProtoEvent(lr)
			}
		}
		if userProtoEv == nil {
			if loc, ok := idx.RecentLocs[evID]; ok {
				if rec, rErr := ReadEventAt(ce.dir, e.fdPool, loc.Seg, loc.Offset, loc.Length); rErr == nil {
					userProtoEv = ToProtoEvent(rec)
				}
			}
		}
		if userProtoEv == nil {
			userProtoEv = CloneProtoEvent(leadProtoEv)
		}
	}

	var finalProtoEv *conversationsv1.ConversationEventItem
	if (slot.Flags&roundFlagHasFinal) != 0 && slot.FinalLen > 0 {
		if fRec, fErr := ReadEventAt(ce.dir, e.fdPool, slot.FinalSeg, slot.FinalOffset, slot.FinalLen); fErr == nil {
			finalProtoEv = ToProtoEvent(fRec)
		}
	}

	ce.mu.RLock()
	convSnap := cloneConvItem(ce.header)
	isLive := int(rIdx) == idx.Rounds.Len()-1 && ce.header.GetRunning()
	ce.mu.RUnlock()

	roundSum := &conversationsv1.RoundSummary{
		RoundId:         roundID,
		RoundIndex:      rIdx,
		StartedAtUnixMs: slot.StartedAtMs,
		EndedAtUnixMs:   slot.EndedAtMs,
		DurationMs:      slot.DurationMs,
		Volume:          slot.Volume,
		TotalTokens:     slot.TotalTokens,
		MidEventCount:   slot.MidCount,
		ToolCount:       slot.ToolCount,
		ThoughtCount:    uint32(slot.ThoughtCount),
		ReadCount:       uint32(slot.ReadCount),
		EditCount:       uint32(slot.EditCount),
		SearchCount:     uint32(slot.SearchCount),
		CommandCount:    uint32(slot.CommandCount),
		HasError:        (slot.Flags & roundFlagHasError) != 0,
		Interrupted:     (slot.Flags & roundFlagInterrupted) != 0,
		Live:            isLive,
		LeadEvent:       leadProtoEv,
		FinalReply:      finalProtoEv,
	}
	return convSnap, userProtoEv, roundSum, nil
}

// SendMessage appends a clean LF-normalized user turn (creating the conversation on the fly if requested),
// enforces both CommandId and ClientEventId idempotency across active and cold-loaded conversations,
// updates rounds.idx & manifest.json in O(1), and broadcasts the delta.
func (e *Engine) SendMessage(req *conversationsv1.SendMessageRequest) (*conversationsv1.ConversationItem, *conversationsv1.ConversationEventItem, *conversationsv1.RoundSummary, error) {
	cmdID := req.GetMeta().GetCommandId()
	if cached, ok := e.checkIdempotent(cmdID); ok {
		sc := cached.(sendCached)
		return cloneConvItem(sc.conv), CloneProtoEvent(sc.ev), proto.Clone(sc.round).(*conversationsv1.RoundSummary), nil
	}

	id := strings.TrimSpace(req.GetConversationId())
	if id == "" {
		id = GenerateID("conv")
	}
	cleanText, _ := arena.NormalizeLF(req.GetText())

	ce := e.lookupEntry(id)
	if ce == nil {
		autoTitle := strings.TrimSpace(req.GetCreateTitleIfMissing())
		if autoTitle == "" {
			firstLine := strings.TrimSpace(strings.Split(cleanText, "\n")[0])
			if utf8.RuneCountInString(firstLine) > 36 {
				runes := []rune(firstLine)
				firstLine = string(runes[:36]) + "…"
			}
			autoTitle = firstLine
		}
		if _, err := e.CreateConversation(&conversationsv1.CreateConversationRequest{
			ConversationId: id,
			Title:          autoTitle,
		}); err != nil {
			return nil, nil, nil, err
		}
		ce = e.lookupEntry(id)
	}
	if ce == nil {
		return nil, nil, nil, ErrConversationNotFound
	}
	// A read-only mirror only takes the sub-agent's own prompt, written by the host that mirrors it.
	ce.mu.RLock()
	readOnly := ce.header.GetReadOnly()
	ce.mu.RUnlock()
	if readOnly && strings.TrimSpace(req.GetSource()) != "subagent" {
		return nil, nil, nil, ErrReadOnlyConversation
	}

	ce.writeMu.Lock()
	// Deleted while this waited for the lock (an expired temporary conversation's cleanup holds it to the end): the
	// prompt must not recreate the conversation's folder.
	ce.mu.RLock()
	gone := ce.deleted
	ce.mu.RUnlock()
	if gone {
		ce.writeMu.Unlock()
		return nil, nil, nil, ErrConversationNotFound
	}
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, nil, err
	}

	clientEvID := strings.TrimSpace(req.GetClientEventId())
	if clientEvID != "" {
		if existingRoundIdx, exists := idx.RoundByID[clientEvID]; exists {
			convSnap, protoEv, roundSum, rErr := e.readExistingRoundResultLocked(ce, idx, existingRoundIdx, clientEvID)
			ce.writeMu.Unlock()
			if rErr != nil {
				return nil, nil, nil, rErr
			}
			e.recordIdempotent(cmdID, sendCached{
				conv:  cloneConvItem(convSnap),
				ev:    CloneProtoEvent(protoEv),
				round: proto.Clone(roundSum).(*conversationsv1.RoundSummary),
			})
			return convSnap, protoEv, roundSum, nil
		}
		if loc, inRecent := idx.RecentLocs[clientEvID]; inRecent && (loc.Flags&1) == 0 {
			if rec, rErr := ReadEventAt(ce.dir, e.fdPool, loc.Seg, loc.Offset, loc.Length); rErr == nil && !rec.Tombstone {
				if existingRoundIdx, rOk := idx.RoundByID[rec.RoundID]; rOk {
					convSnap, protoEv, roundSum, resErr := e.readExistingRoundResultLocked(ce, idx, existingRoundIdx, clientEvID)
					ce.writeMu.Unlock()
					if resErr != nil {
						return nil, nil, nil, resErr
					}
					e.recordIdempotent(cmdID, sendCached{
						conv:  cloneConvItem(convSnap),
						ev:    CloneProtoEvent(protoEv),
						round: proto.Clone(roundSum).(*conversationsv1.RoundSummary),
					})
					return convSnap, protoEv, roundSum, nil
				}
			}
		}
	}

	// Settle any in-flight live events from an interrupted previous round
	e.flushLiveEventsLocked(ce, idx)
	if idx.Rounds.Len() > 0 {
		prev := idx.Rounds.Ptr(uint32(idx.Rounds.Len() - 1))
		if (prev.Flags & roundFlagHasFinal) == 0 {
			prev.Flags |= roundFlagInterrupted
		}
	}

	now := time.Now().UnixMilli()
	evID := clientEvID
	if evID == "" {
		evID = GenerateID("u")
	}
	seq := idx.NextSeq

	var payloadJSON json.RawMessage
	if src := strings.TrimSpace(req.GetSource()); src != "" && src != "user" {
		b, _ := json.Marshal(map[string]string{"source": src})
		payloadJSON = b
	}

	rec := &DiskEventRecord{
		ID:          evID,
		Seq:         seq,
		Rev:         1,
		RoundID:     evID,
		Kind:        "user",
		Title:       cleanText,
		CreatedAtMs: now,
		Attachments: protoAttsToDisk(req.GetAttachments()),
		Payload:     payloadJSON,
	}

	loc, err := e.appendJSONLRecordLocked(ce, idx, rec)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, nil, nil, err
	}
	idx.NextSeq++

	vol := RecordVolume(rec)
	idx.EventCount++
	idx.TotalVol += vol
	idx.RecentLocs[evID] = loc

	ref := idx.StrArena.AppendString(evID)
	slot := RoundSlot{
		RoundIDRef:  ref,
		LeadSeg:     loc.Seg,
		LeadOffset:  loc.Offset,
		LeadLen:     loc.Length,
		StartedAtMs: now,
		EndedAtMs:   now,
		Volume:      vol,
	}
	rIdx := idx.Rounds.Push(slot)
	idx.RoundByID[evID] = rIdx

	ce.mu.Lock()
	titleChanged := false
	if ce.header.GetRoundCount() == 0 && (ce.header.GetTitle() == "" || ce.header.GetTitle() == "新对话" || ce.header.GetTitle() == "New conversation") {
		firstLine := strings.TrimSpace(strings.Split(cleanText, "\n")[0])
		if firstLine != "" {
			if utf8.RuneCountInString(firstLine) > 36 {
				runes := []rune(firstLine)
				firstLine = string(runes[:36]) + "…"
			}
			ce.header.Title = firstLine
			titleChanged = true
		}
	}
	ce.header.RoundCount = uint32(idx.Rounds.Len())
	ce.header.EventCount = idx.EventCount
	ce.header.TotalVolume = idx.TotalVol
	ce.header.UpdatedAtUnixMs = now
	if isUserPromptSource(req.GetSource()) {
		noteUserPromptLocked(ce.header, now)
	}
	ce.header.Revision++
	convSnap := cloneConvItem(ce.header)
	ce.mu.Unlock()

	ce.dirtyIndex = true
	if titleChanged {
		_ = writeManifestLocked(ce, false)
		ce.dirtyManifest = false
	} else {
		ce.dirtyManifest = true
	}
	ce.writeMu.Unlock()

	protoEv := ToProtoEvent(rec)
	roundSum := &conversationsv1.RoundSummary{
		RoundId:         evID,
		RoundIndex:      rIdx,
		StartedAtUnixMs: now,
		EndedAtUnixMs:   now,
		Volume:          vol,
		LeadEvent:       CloneProtoEvent(protoEv),
	}

	e.recordIdempotent(cmdID, sendCached{
		conv:  cloneConvItem(convSnap),
		ev:    CloneProtoEvent(protoEv),
		round: proto.Clone(roundSum).(*conversationsv1.RoundSummary),
	})

	e.broadcastEventAppend(id, convSnap, protoEv)
	return convSnap, protoEv, roundSum, nil
}

func (e *Engine) SetPromptQueue(convID string, expectedRev uint64, items []*conversationsv1.QueuedPromptItem) (uint64, []*conversationsv1.QueuedPromptItem, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return 0, nil, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	if ce.deleted {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return 0, nil, ErrConversationNotFound
	}
	if expectedRev > 0 && ce.header.GetQueueRevision() != expectedRev {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return 0, nil, ErrQueueCASConflict
	}

	now := time.Now().UnixMilli()
	cleaned := make([]*conversationsv1.QueuedPromptItem, 0, len(items))
	for _, it := range items {
		qid := strings.TrimSpace(it.GetId())
		if qid == "" {
			qid = GenerateID("q")
		}
		text, _ := arena.NormalizeLF(it.GetContent())
		ts := it.GetCreatedAtUnixMs()
		if ts == 0 {
			ts = now
		}
		kind, err := normalizeQueuedKind(it.GetKind())
		if err != nil {
			ce.mu.Unlock()
			ce.writeMu.Unlock()
			return 0, nil, err
		}
		cleaned = append(cleaned, &conversationsv1.QueuedPromptItem{
			Id:              qid,
			Content:         text,
			Attachments:     proto.Clone(it).(*conversationsv1.QueuedPromptItem).GetAttachments(),
			CreatedAtUnixMs: ts,
			Kind:            kind,
			Trigger:         cloneTrigger(it.GetTrigger()),
			Source:          strings.TrimSpace(it.GetSource()),
			SourceLabel:     strings.TrimSpace(it.GetSourceLabel()),
		})
	}
	ce.queued = cleaned
	ce.header.QueueRevision++
	ce.header.Revision++
	newQRev := ce.header.GetQueueRevision()
	snap := cloneQueuedSlice(ce.queued)
	ce.mu.Unlock()

	err := writeManifestLocked(ce, false)
	ce.dirtyManifest = false
	ce.writeMu.Unlock()
	if err != nil {
		return 0, nil, err
	}

	e.broadcastQueueUpdated(convID, newQRev, snap)
	return newQRev, snap, nil
}

func (e *Engine) NudgeQueuedMessage(convID, msgID string) (*conversationsv1.ConversationItem, uint64, []*conversationsv1.QueuedPromptItem, *conversationsv1.ConversationEventItem, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, 0, nil, nil, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	var target *conversationsv1.QueuedPromptItem
	rem := make([]*conversationsv1.QueuedPromptItem, 0, len(ce.queued))
	for _, q := range ce.queued {
		if target == nil && q.GetId() == msgID {
			target = proto.Clone(q).(*conversationsv1.QueuedPromptItem)
			continue
		}
		rem = append(rem, q)
	}
	if target != nil {
		ce.queued = rem
		ce.header.QueueRevision++
	}
	qRev := ce.header.GetQueueRevision()
	qSnap := cloneQueuedSlice(ce.queued)
	ce.mu.Unlock()
	if target != nil {
		if err := writeManifestLocked(ce, false); err != nil {
			ce.dirtyManifest = true
			ce.writeMu.Unlock()
			return nil, 0, nil, nil, err
		}
		ce.dirtyManifest = false
	}
	ce.writeMu.Unlock()

	if target == nil {
		conv, q, _, err := e.GetConversation(convID)
		return conv, qRev, q, nil, err
	}

	e.broadcastQueueUpdated(convID, qRev, qSnap)

	conv, ev, _, err := e.SendMessage(&conversationsv1.SendMessageRequest{
		ConversationId: convID,
		Text:           target.GetContent(),
		Source:         "nudge",
		Attachments:    target.GetAttachments(),
	})
	return conv, qRev, qSnap, ev, err
}
