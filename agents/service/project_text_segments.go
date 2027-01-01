package service

import (
	"encoding/json"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func (s *managedACPSession) flushStreamingBuffers(expectedSeq uint64, final bool) {
	s.mu.Lock()
	ts := s.activeTurn
	if ts == nil || ts.seq != expectedSeq {
		s.mu.Unlock()
		return
	}

	var thoughtID, thoughtTxt, thoughtPayload string
	var thoughtNew, doThought bool
	if ts.thoughtEventID != "" && (ts.thoughtDirty || (final && ts.thoughtFlushed)) {
		thoughtID = ts.thoughtEventID
		thoughtTxt = ts.thoughtBuf.String()
		thoughtPayload = buildThoughtPayloadJSON(ts.thoughtSignature, ts.thoughtRedactedData, ts.thoughtItemID)
		thoughtNew = !ts.thoughtFlushed
		ts.thoughtFlushed = true
		ts.thoughtDirty = false
		doThought = true
	}

	var replyID, replyTxt string
	var replyNew, doReply bool
	if ts.replyEventID != "" && (ts.replyDirty || (final && ts.replyFlushed)) {
		replyID = ts.replyEventID
		replyTxt = ts.replyBuf.String()
		replyNew = !ts.replyFlushed
		ts.replyFlushed = true
		ts.replyDirty = false
		doReply = true
	}
	roundID := ts.roundID
	runID := ts.runID
	turnModelRef := s.resolveTurnModelRefLocked(ts)
	s.mu.Unlock()

	if doThought {
		s.emitThoughtSnapshot(roundID, runID, thoughtID, thoughtTxt, thoughtPayload, thoughtNew, final)
	}
	if doReply {
		s.emitReplySnapshot(roundID, runID, replyID, replyTxt, turnModelRef, replyNew, final)
	}
}

func (s *managedACPSession) resolveTurnModelRefLocked(ts *turnState) string {
	if ts != nil && strings.TrimSpace(ts.resolvedModelID) != "" {
		return strings.TrimSpace(ts.resolvedModelID)
	}
	reqModel := ""
	if ts != nil && ts.reqSnap != nil {
		reqModel = strings.TrimSpace(ts.reqSnap.GetModelId())
	}
	if (reqModel == "" || reqModel == "default") && strings.TrimSpace(s.resolvedModelID) != "" {
		return strings.TrimSpace(s.resolvedModelID)
	}
	if reqModel != "" && reqModel != "default" {
		if idx := strings.Index(reqModel, "::"); idx >= 0 && idx+2 < len(reqModel) {
			return strings.TrimSpace(reqModel[idx+2:])
		}
		return reqModel
	}
	if strings.TrimSpace(s.resolvedModelID) != "" {
		return strings.TrimSpace(s.resolvedModelID)
	}
	if s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION && s.host != nil {
		for _, m := range s.host.getCachedOfficialModels(s.runtimeID) {
			if m.GetIsDefault() && m.GetId() != "" && m.GetId() != "default" {
				return m.GetId()
			}
		}
	}
	return reqModel
}

func buildReplyPayloadJSON(modelRef string) string {
	trimmed := strings.TrimSpace(modelRef)
	if trimmed == "" {
		return ""
	}
	raw, err := json.Marshal(map[string]string{"modelRef": trimmed})
	if err != nil {
		return ""
	}
	return string(raw)
}

func buildThoughtPayloadJSON(signature, redactedData, itemID string) string {
	m := map[string]string{}
	if strings.TrimSpace(signature) != "" {
		m["thinkingSignature"] = signature
	}
	if strings.TrimSpace(redactedData) != "" {
		m["redactedData"] = redactedData
	}
	if strings.TrimSpace(itemID) != "" {
		m["itemId"] = itemID
	}
	if len(m) == 0 {
		return ""
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *managedACPSession) emitThoughtSnapshot(roundID, runID, thoughtID, thoughtTxt, payloadJSON string, isNew, final bool) {
	st := "running"
	streaming := true
	if final {
		st = "done"
		streaming = false
	}
	durationMs := s.trackThoughtDuration(thoughtID, isNew, final)
	if isNew {
		s.host.appendConvEvent(s.conversationID, &conversationsv1.ConversationEventItem{
			Id:              thoughtID,
			RoundId:         roundID,
			RunId:           runID,
			DurationMs:      durationMs,
			Kind:            "thought",
			ActionLabel:     "思考",
			Title:           "思考",
			Detail:          thoughtTxt,
			Status:          st,
			ModelLabel:      s.runtimeID,
			IsStreaming:     streaming,
			CreatedAtUnixMs: time.Now().UnixMilli(),
			PayloadJson:     payloadJSON,
		}, thoughtTxt)
		return
	}
	title := "思考"
	patch := &conversationsv1.PatchConversationEventRequest{
		ConversationId: s.conversationID,
		EventId:        thoughtID,
		Title:          &title,
		Detail:         &thoughtTxt,
		Status:         &st,
		IsStreaming:    &streaming,
		FinalFlush:     final,
	}
	if payloadJSON != "" {
		patch.PayloadJson = &payloadJSON
	}
	if final {
		patch.DurationMs = &durationMs
	}
	s.host.patchConvEvent(patch)
}

func (s *managedACPSession) trackThoughtDuration(thoughtID string, isNew, final bool) uint64 {
	now := time.Now()
	s.thoughtStartMu.Lock()
	defer s.thoughtStartMu.Unlock()
	if s.thoughtStarts == nil {
		s.thoughtStarts = make(map[string]time.Time)
	}
	if isNew {
		s.thoughtStarts[thoughtID] = now
	}
	if !final {
		return 0
	}
	started, ok := s.thoughtStarts[thoughtID]
	delete(s.thoughtStarts, thoughtID)
	if !ok {
		return 0
	}
	return uint64(now.Sub(started).Milliseconds())
}

func (s *managedACPSession) emitReplySnapshot(roundID, runID, replyID, replyTxt, modelRef string, isNew, final bool) {
	var saved bool
	if final {
		started := time.Now()
		defer func() {
			s.host.timings.record("conversation=%s round=%s event=%s stage=reply_final_write elapsed_ms=%d ok=%t",
				timingID(s.conversationID), timingID(roundID), timingID(replyID), time.Since(started).Milliseconds(), saved)
		}()
	}
	streaming := !final
	payloadJSON := buildReplyPayloadJSON(modelRef)
	if isNew {
		saved = s.host.appendConvEvent(s.conversationID, &conversationsv1.ConversationEventItem{
			Id:              replyID,
			RoundId:         roundID,
			RunId:           runID,
			Kind:            "assistant",
			Title:           replyTxt,
			ModelLabel:      s.runtimeID,
			IsStreaming:     streaming,
			CreatedAtUnixMs: time.Now().UnixMilli(),
			PayloadJson:     payloadJSON,
		}, "")
		return
	}
	patchReq := &conversationsv1.PatchConversationEventRequest{
		ConversationId: s.conversationID,
		EventId:        replyID,
		Title:          &replyTxt,
		IsStreaming:    &streaming,
		FinalFlush:     final,
	}
	if payloadJSON != "" {
		patchReq.PayloadJson = &payloadJSON
	}
	saved = s.host.patchConvEvent(patchReq)
}
