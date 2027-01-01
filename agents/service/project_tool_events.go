package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
)

type trackedToolEvent struct {
	eventID         string
	roundID         string
	kind            string // "read" | "search" | "change" | "tool" | "plan"
	actionLabel     string
	acpKind         string
	toolName        string
	rawInput        string
	title           string
	status          string // "running" | "done" | "failed"
	startedAt       time.Time
	startedAtUnixMs int64
	stoppedByUser   bool
	trail           *approvalTrail // how it was approved (approval_trail.go)
	mounted         bool           // it has reached Vantaloom's mount (mounted_call_id.go)
}

func (s *managedACPSession) handleSessionUpdate(u acp.NormalizedUpdate) {
	if parentToolCallID := u.ParentToolCallID(); parentToolCallID != "" {
		s.mirrorSubagentUpdate(parentToolCallID, u)
		return
	}
	if u.UpdateKind == "session_model_resolved" {
		resolved := ""
		if u.Meta != nil {
			if raw, ok := u.Meta["modelId"].(string); ok {
				resolved = strings.TrimSpace(raw)
			}
		}
		if resolved == "" {
			resolved = strings.TrimSpace(u.Title)
		}
		if resolved != "" && resolved != "<synthetic>" {
			s.mu.Lock()
			s.resolvedModelID = resolved
			if s.activeTurn != nil {
				s.activeTurn.resolvedModelID = resolved
			}
			s.mu.Unlock()
		}
		return
	}

	if u.UpdateKind == acp.UpdateAvailableCommands {
		s.recordAgentCommands(u.AvailableCommands)
		return
	}

	if dirs, ok := acp.ExtractNativeDirsUpdate(u); ok {
		s.recordDynamicNativeDirs(dirs)
		return
	}

	// The agent switched its own mode (Antigravity entering plan mode): recorded, not shown (L81).
	if u.UpdateKind == "current_mode_update" {
		if mode := strings.TrimSpace(u.CurrentModeID); mode != "" {
			s.mu.Lock()
			s.agentModeID = mode
			s.mu.Unlock()
		}
		return
	}

	if u.UpdateKind == "config_option_update" || u.UpdateKind == "config_options_update" {
		// The agent's full config state: the session's latest, written back on the official track (model_efforts.go).
		s.adoptConfigOptions(u.ConfigOptions)
		return
	}

	switch u.UpdateKind {
	case "usage_update":
		s.mu.Lock()
		suppress := s.suppressUsageCapture
		if !suppress && u.UsedTokens > 0 && s.activeTurn != nil {
			s.activeTurn.sawUsageUpdate = true
		}
		s.mu.Unlock()
		if !suppress {
			s.recordMeasuredContextUsage(u.UsedTokens, u.SizeTokens, u.Meta)
		}
		return
	case "context_compaction":
		s.mu.Lock()
		if s.activeTurn != nil {
			s.activeTurn.sawOutput = true
		}
		s.mu.Unlock()
		s.handleCompactionUpdate(u)
		return
	case "quota_update":
		s.recordLiveQuotaUpdate(u.SubscriptionType, u.QuotaWindows)
		return
	}

	s.mu.Lock()
	if s.compactCaptureBuf != nil && u.UpdateKind == "agent_message_chunk" && u.Content != nil && u.Content.Text != "" {
		s.compactCaptureBuf.WriteString(u.Content.Text)
	}
	if s.handingOverHistory {
		s.mu.Unlock()
		return
	}
	ts := s.activeTurn
	if ts == nil {
		if (u.UpdateKind == "tool_call_update" || u.UpdateKind == "tool_call") && u.ToolCallID != "" {
			if tc, ok := s.closedTool(u.ToolCallID); ok {
				s.mu.Unlock()
				s.patchLateToolUpdate(tc, u)
				return
			}
		}
		s.mu.Unlock()
		return
	}
	seq := ts.seq
	roundTag := sanitizePathToken(adapterkit.FirstNonEmpty(ts.roundID, s.conversationID))
	switch u.UpdateKind {
	case "agent_thought_chunk", "agent_message_chunk":
		ts.sawOutput = ts.sawOutput || u.Content != nil && (u.Content.Type != "text" || strings.TrimSpace(u.Content.Text) != "")
	case "api_retry":
	default:
		ts.sawOutput = true
	}

	switch u.UpdateKind {
	case "agent_thought_chunk":
		if u.Content != nil && u.Content.Text != "" {
			if ts.thoughtEventID == "" {
				ts.thoughtEventID = fmt.Sprintf("th-%s-%d-%d", roundTag, seq, ts.segmentSeq)
			}
			ts.thoughtBuf.WriteString(u.Content.Text)
			ts.thoughtDirty = true
		}
		if len(u.Meta) > 0 {
			metaHit := false
			if sig, _ := u.Meta["thinkingSignature"].(string); strings.TrimSpace(sig) != "" {
				ts.thoughtSignature = sig
				metaHit = true
			}
			if red, _ := u.Meta["redactedData"].(string); strings.TrimSpace(red) != "" {
				ts.thoughtRedactedData = red
				metaHit = true
			}
			if iid, _ := u.Meta["itemId"].(string); strings.TrimSpace(iid) != "" {
				ts.thoughtItemID = iid
				metaHit = true
			}
			if metaHit {
				if ts.thoughtEventID == "" {
					ts.thoughtEventID = fmt.Sprintf("th-%s-%d-%d", roundTag, seq, ts.segmentSeq)
				}
				ts.thoughtDirty = true
			}
		}
		s.mu.Unlock()

	case "agent_message_chunk":
		if u.Content != nil && u.Content.Text != "" {
			if ts.replyEventID == "" {
				ts.replyEventID = fmt.Sprintf("asst-%s-%d-%d", roundTag, seq, ts.segmentSeq)
			}
			ts.replyBuf.WriteString(u.Content.Text)
			ts.lastReplyAt = time.Now()
			ts.replyDirty = true
			ts.hadAnyReply = true
			// The agent sends an error as a chunk of its own; more of the model's text means that it went on.
			if marker := s.errorReplyMarker; marker != "" {
				ts.replyIsError = strings.HasPrefix(strings.TrimLeft(u.Content.Text, "\r\n"), marker) || ts.replyIsError && u.MessageID == ""
			}
			ts.lastReply = ts.replyBuf.String()
		}
		var replySoFar string
		if s.host.inboxHasMatchers(s.conversationID) {
			replySoFar = ts.replyBuf.String()
		}
		s.mu.Unlock()
		if replySoFar != "" {
			s.host.checkOutputMatch(s.conversationID, replySoFar)
		}

	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			s.mu.Unlock()
			return
		}
		rawInStr := extractNonNullRawJSON(u.RawInput)
		existing, isKnown := ts.openTools[u.ToolCallID]
		trackLbl := trackModeLabel(s.trackMode)
		profile := s.effectiveToolProfile()

		if !isKnown {
			ts.replyIsError = false
			var sealedThoughtID, sealedThoughtTxt, sealedThoughtPayload string
			var sealedThoughtNew, hasSealedThought bool
			if ts.thoughtEventID != "" && (ts.thoughtDirty || ts.thoughtFlushed) {
				sealedThoughtID = ts.thoughtEventID
				sealedThoughtTxt = ts.thoughtBuf.String()
				sealedThoughtPayload = buildThoughtPayloadJSON(ts.thoughtSignature, ts.thoughtRedactedData, ts.thoughtItemID)
				sealedThoughtNew = !ts.thoughtFlushed
				hasSealedThought = true
				ts.thoughtEventID = ""
				ts.thoughtBuf.Reset()
				ts.thoughtSignature = ""
				ts.thoughtRedactedData = ""
				ts.thoughtItemID = ""
				ts.thoughtDirty = false
				ts.thoughtFlushed = false
			}
			var sealedReplyID, sealedReplyTxt string
			var sealedReplyNew, hasSealedReply bool
			if ts.replyEventID != "" && (ts.replyDirty || ts.replyFlushed) {
				sealedReplyID = ts.replyEventID
				sealedReplyTxt = ts.replyBuf.String()
				sealedReplyNew = !ts.replyFlushed
				hasSealedReply = true
				ts.replyEventID = ""
				ts.replyBuf.Reset()
				ts.replyDirty = false
				ts.replyFlushed = false
			}
			if hasSealedThought || hasSealedReply {
				ts.segmentSeq++
			}

			now := time.Now()
			nowMs := now.UnixMilli()
			assim := harness.AssimilateToolUpdateWithProfile(
				profile,
				u,
				extractUpdateToolName(u),
				u.ToolKind,
				rawInStr,
				nowMs,
				0,
				s.workspaceRoot,
				s.workspaceRoots,
			)
			if prefix := s.mountScope.batchPrefix; prefix != "" && harness.UnwrapToolNameWithProfile(profile, assim.OriginTool) == prefix+"_dispatch" {
				assim.FlowKind = "subagent"
			}
			evID := fmt.Sprintf("tc-%s-%d-%s", roundTag, seq, sanitizePathToken(u.ToolCallID))
			status := mapACPStatusToFlow(u.Status)
			storedInput := rawInStr
			if storedInput == "" {
				storedInput = assim.CanonicalArgsJSON
			}
			existing = &trackedToolEvent{
				eventID:         evID,
				roundID:         ts.roundID,
				kind:            assim.FlowKind,
				actionLabel:     assim.ActionLabel,
				acpKind:         assim.ACPKind,
				toolName:        assim.OriginTool,
				rawInput:        storedInput,
				title:           assim.Title,
				status:          status,
				startedAt:       now,
				startedAtUnixMs: nowMs,
			}
			existing.trail = s.rowTrail(nil, u.ToolCallID, assim.OriginTool, storedInput, ts.modeID, assim, status != "running")
			trail := existing.trail
			ts.openTools[u.ToolCallID] = existing
			// A phase set before the row existed (danger_reflection.go MarkToolCallPhase).
			pendingPhase := s.pendingPhases[u.ToolCallID]
			delete(s.pendingPhases, u.ToolCallID)
			if pendingPhase == "" {
				pendingPhase = acpToolPhase(u.Status)
			}
			if profile.IsSubagentDispatch(assim.OriginTool) {
				if s.dispatches == nil {
					s.dispatches = make(map[string]subagentDispatchRow)
				}
				s.dispatches[u.ToolCallID] = subagentDispatchRow{eventID: evID, rawInput: storedInput, title: assim.Title, toolName: assim.OriginTool}
			}
			runID := ts.runID
			roundID := ts.roundID
			turnModelRef := s.resolveTurnModelRefLocked(ts)
			s.mu.Unlock()

			if hasSealedThought {
				s.emitThoughtSnapshot(roundID, runID, sealedThoughtID, sealedThoughtTxt, sealedThoughtPayload, sealedThoughtNew, true)
			}
			if hasSealedReply {
				s.emitReplySnapshot(roundID, runID, sealedReplyID, sealedReplyTxt, turnModelRef, sealedReplyNew, true)
			}

			s.host.applyRealChanges(s.conversationID, u.ToolCallID, &assim, false)
			payloadJSON := withApprovalTrail(assim.BuildPayloadJSON(u.ToolCallID, s.runtimeID, trackLbl, storedInput), trail)
			s.host.appendConvEventWithIO(s.conversationID, &conversationsv1.ConversationEventItem{
				Id:              evID,
				RoundId:         roundID,
				RunId:           runID,
				Kind:            assim.FlowKind,
				ActionLabel:     assim.ActionLabel,
				Title:           assim.Title,
				Detail:          truncateInline(assim.Detail, 2048),
				Status:          status,
				ModelLabel:      s.runtimeID,
				CreatedAtUnixMs: nowMs,
				PayloadJson:     payloadJSON,
				ToolPhase:       pendingPhase,
			}, assim.Detail, storedInput, assim.Detail)
			return
		}

		prevTool := existing.toolName
		if prevTool == "" {
			prevTool = extractUpdateToolName(u)
		}
		prevACPKind := existing.acpKind
		if rawInStr != "" {
			existing.rawInput = rawInStr
		}
		durMs := uint64(time.Since(existing.startedAt).Milliseconds())
		startedMs := existing.startedAtUnixMs
		assim := harness.AssimilateToolUpdateWithProfile(
			profile,
			u,
			prevTool,
			prevACPKind,
			existing.rawInput,
			startedMs,
			durMs,
			s.workspaceRoot,
			s.workspaceRoots,
		)
		if prefix := s.mountScope.batchPrefix; prefix != "" && harness.UnwrapToolNameWithProfile(profile, prevTool) == prefix+"_dispatch" {
			assim.FlowKind = "subagent"
		}
		if assim.Title != "" && (u.HasTitle || rawInStr != "" || existing.title == "" || existing.title == u.ToolCallID) {
			existing.title = assim.Title
		}
		if assim.ACPKind != "" {
			existing.acpKind = assim.ACPKind
		}
		if assim.OriginTool != "" {
			existing.toolName = assim.OriginTool
		}
		if assim.FlowKind != "" {
			existing.kind = assim.FlowKind
			existing.actionLabel = assim.ActionLabel
		}
		if u.Status != "" {
			existing.status = mapACPStatusToFlow(u.Status)
		}
		evID := existing.eventID
		title := existing.title
		status := existing.status
		storedInput := existing.rawInput
		// P0-06: Keep `s.dispatches` synchronized when streaming `tool_call_update` frames deliver the real
		// `prompt`, `description`, and `run_in_background: true` arguments after an empty initial `tool_call` frame!
		if profile.IsSubagentDispatch(existing.toolName) {
			if s.dispatches == nil {
				s.dispatches = make(map[string]subagentDispatchRow)
			}
			s.dispatches[u.ToolCallID] = subagentDispatchRow{
				eventID:  evID,
				rawInput: storedInput,
				title:    title,
				toolName: existing.toolName,
			}
		}
		final := status == "done" || status == "failed"
		existing.trail = s.rowTrail(existing.trail, u.ToolCallID, existing.toolName, storedInput, ts.modeID, assim, final)
		trail := existing.trail
		s.mu.Unlock()
		if final {
			s.finishSubagentMirror(u.ToolCallID)
		}

		s.host.applyRealChanges(s.conversationID, u.ToolCallID, &assim, final)
		payloadJSON := withApprovalTrail(assim.BuildPayloadJSON(u.ToolCallID, s.runtimeID, trackLbl, storedInput), trail)
		patch := &conversationsv1.PatchConversationEventRequest{
			ConversationId: s.conversationID,
			EventId:        evID,
			Title:          &title,
			Status:         &status,
			DurationMs:     &durMs,
			FinalFlush:     final,
		}
		if phase := acpToolPhase(u.Status); phase != "" {
			patch.ToolPhase = &phase
		}
		if rawInStr != "" {
			patch.RawInput = &rawInStr
		}
		if assim.Detail != "" {
			inline := truncateInline(assim.Detail, 2048)
			patch.Detail = &inline
			patch.RawOutput = &assim.Detail
		}
		if payloadJSON != "" {
			patch.PayloadJson = &payloadJSON
		}
		s.host.patchConvEvent(patch)
		if final {
			s.checkLazyNativeDirs()
		}

	case "plan", "plan_update":
		evID := fmt.Sprintf("plan-%s-%d-%d", roundTag, seq, ts.planSeq)
		ts.planSeq++
		roundID := ts.roundID
		runID := ts.runID
		s.mu.Unlock()

		steps := make([]harness.AssimilatedPlanStep, 0, len(u.PlanEntries))
		allDone := len(u.PlanEntries) > 0
		activeTitle := ""
		for _, e := range u.PlanEntries {
			txt := strings.TrimSpace(e.Content)
			if txt == "" {
				continue
			}
			st := "pending"
			switch e.Status {
			case "completed", "done":
				st = "completed"
			case "in_progress":
				st = "in_progress"
				if activeTitle == "" {
					activeTitle = txt
				}
				allDone = false
			default:
				if activeTitle == "" {
					activeTitle = txt
				}
				allDone = false
			}
			steps = append(steps, harness.AssimilatedPlanStep{Text: txt, Status: st})
		}
		if activeTitle == "" && len(steps) > 0 {
			activeTitle = steps[len(steps)-1].Text
		}
		if activeTitle == "" {
			activeTitle = "更新计划"
		}
		planStatus := "running"
		if allDone {
			planStatus = "done"
		}
		tasksJSON, _ := json.Marshal(map[string]any{
			"planEntries": u.PlanEntries,
			"planSteps":   steps,
		})
		s.host.appendPlanEvent(s.conversationID, roundID, runID, evID, activeTitle, planStatus, string(tasksJSON))

	case "api_retry":
		evID := fmt.Sprintf("retry-%s-%d", roundTag, seq)
		roundID := ts.roundID
		runID := ts.runID
		s.mu.Unlock()

		s.host.timings.record("conversation=%s round=%s turn=%d stage=api_retry", timingID(s.conversationID), timingID(roundID), seq)
		s.host.showRetry(s.conversationID, roundID, runID, s.runtimeID, evID, u)

	default:
		s.mu.Unlock()
	}
}

// ACP pending and in_progress both keep the call open, but only the latter
// confirms execution. Content-only updates must preserve the previous phase.
func acpToolPhase(status string) string {
	switch status {
	case "pending", "queued":
		return "queued"
	case "in_progress", "executing":
		return "executing"
	case "preparing":
		return "preparing"
	default:
		return ""
	}
}

func mapACPStatusToFlow(st string) string {
	switch st {
	case "completed":
		return "done"
	case "failed", "cancelled":
		return "failed"
	default:
		return "running"
	}
}

func extractNonNullRawJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	return string(trimmed)
}

func extractUpdateToolName(u acp.NormalizedUpdate) string {
	if u.Meta != nil {
		for _, k := range []string{"toolName", "name", "tool"} {
			if v, ok := u.Meta[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

func extractMetaInt(meta map[string]any, keys ...string) int {
	if meta == nil {
		return 0
	}
	for _, k := range keys {
		switch v := meta[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		case json.Number:
			if n, err := v.Int64(); err == nil {
				return int(n)
			}
		}
	}
	return 0
}

func truncateInline(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}
