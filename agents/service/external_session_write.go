package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// writeImportedRounds writes the rounds into the new conversation: when only the trailing N rounds of a longer session
// were imported (totalSourceRounds > len(rounds)), an opening range banner marks the slice (`源会话共 M 轮，本次导入了第 K–M 轮`).
// Each round opens with its user message (or, when the session's turn began with a notice, that notice as a wake-up);
// thinking, tool calls (assimilated like live ones), replies (stored once on Title, matching live turns) and notices
// follow, each with its original time.
func (h *Handler) writeImportedRounds(
	ctx context.Context,
	convID, rtID, cwd string,
	roots []string,
	rounds []*acphostv1.CanonicalRound,
	totalSourceRounds uint32,
) (uint32, uint64, error) {
	profile := h.toolProfileForRuntime(ctx, rtID)
	token := sanitizePathToken(convID)
	lastTs := firstImportTime(rounds)
	var importedRounds uint32
	var importedEvents uint64
	appendEv := func(ev *conversationsv1.ConversationEventItem, fullDetail, rawIn, rawOut string) error {
		_, err := h.convClient.AppendConversationEvent(ctx, connect.NewRequest(&conversationsv1.AppendConversationEventRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
			Event:          ev,
			FullDetail:     fullDetail,
			RawInput:       rawIn,
			RawOutput:      rawOut,
		}))
		if err != nil {
			return fmt.Errorf("write imported event %s: %w", ev.GetId(), err)
		}
		importedEvents++
		return nil
	}
	at := func(ms int64) int64 {
		if ms > 0 {
			lastTs = ms
		}
		return lastTs
	}

	if totalSourceRounds > uint32(len(rounds)) {
		startRound := totalSourceRounds - uint32(len(rounds)) + 1
		rangeID := fmt.Sprintf("imp-%s-range", token)
		payload, _ := json.Marshal(map[string]any{
			"source":            "imported",
			"notice":            false,
			"noteKind":          "bg-wake",
			"importRange":       true,
			"totalSourceRounds": totalSourceRounds,
			"startRound":        startRound,
			"endRound":          totalSourceRounds,
		})
		rangeTitle := fmt.Sprintf("源会话共 %d 轮，本次导入了第 %d–%d 轮", totalSourceRounds, startRound, totalSourceRounds)
		if err := appendEv(&conversationsv1.ConversationEventItem{
			Id:              rangeID,
			RoundId:         rangeID,
			Kind:            "system-note",
			ActionLabel:     "导入",
			Title:           rangeTitle,
			Status:          "done",
			WakeAnchor:      true,
			PayloadJson:     string(payload),
			CreatedAtUnixMs: lastTs,
		}, "", "", ""); err != nil {
			return 0, importedEvents, err
		}
	}

	for rIdx, r := range rounds {
		roundID := fmt.Sprintf("imp-%s-r%d", token, rIdx+1)
		items := r.GetItems()
		lead := items[0]
		startTs := at(cmp.Or(lead.GetAtUnixMs(), r.GetStartedAtUnixMs()))
		rest := items[1:]
		var leadEv *conversationsv1.ConversationEventItem
		leadDetail := ""
		switch lead.GetKind() {
		case "user":
			text := lead.GetText()
			leadEv = &conversationsv1.ConversationEventItem{Id: roundID, RoundId: roundID, Kind: "user", Title: text, CreatedAtUnixMs: startTs}
		case "notice":
			leadEv = importedNotice(roundID, roundID, lead, startTs, true)
			leadDetail = lead.GetText()
		default:
			// The session's turn has no opening message (its start is not in the file): a wake-up line marks it.
			leadEv = importedNotice(roundID, roundID, &acphostv1.CanonicalTurnItem{Label: "导入"}, startTs, true)
			rest = items
		}
		if err := appendEv(leadEv, leadDetail, "", ""); err != nil {
			return importedRounds, importedEvents, err
		}
		importedRounds++

		for iIdx, it := range rest {
			if it == nil {
				continue
			}
			evID := fmt.Sprintf("imp-%s-r%d-e%d", token, rIdx+1, iIdx+1)
			ts := at(it.GetAtUnixMs())
			var err error
			switch it.GetKind() {
			case "thought":
				if strings.TrimSpace(it.GetText()) == "" {
					continue
				}
				err = appendEv(&conversationsv1.ConversationEventItem{
					Id: evID, RoundId: roundID, Kind: "thought", ActionLabel: "思考", Title: "思考",
					Detail: truncateInline(it.GetText(), 2048), Status: "done", ModelLabel: rtID, CreatedAtUnixMs: ts,
				}, it.GetText(), "", "")
			case "assistant":
				if strings.TrimSpace(it.GetText()) == "" {
					continue
				}
				// L90: match live session contract (project_text_segments.go): reply body lives once on Title.
				err = appendEv(&conversationsv1.ConversationEventItem{
					Id: evID, RoundId: roundID, Kind: "assistant", Title: it.GetText(), ModelLabel: rtID, CreatedAtUnixMs: ts,
				}, "", "", "")
			case "notice", "user":
				if strings.TrimSpace(it.GetText()) == "" {
					continue
				}
				err = appendEv(importedNotice(evID, roundID, it, ts, false), it.GetText(), "", "")
			case "tool":
				ev, fullDetail, argsStr := importedToolEvent(profile, evID, roundID, rtID, cwd, roots, r, it, ts)
				err = appendEv(ev, fullDetail, argsStr, it.GetOutputText())
			}
			if err != nil {
				return importedRounds, importedEvents, err
			}
		}
	}
	return importedRounds, importedEvents, nil
}

// firstImportTime is the earliest time the session records (now when it records none).
func firstImportTime(rounds []*acphostv1.CanonicalRound) int64 {
	for _, r := range rounds {
		if r.GetStartedAtUnixMs() > 0 {
			return r.GetStartedAtUnixMs()
		}
		for _, it := range r.GetItems() {
			if it.GetAtUnixMs() > 0 {
				return it.GetAtUnixMs()
			}
		}
	}
	return time.Now().UnixMilli()
}

// importedNotice is a notice the session's model saw but nobody typed, as the conversation's inbox records one: inside
// a round a notice line, opening a round a wake-up. A rebuilt context hands it to the agent as a notice
// (canonical_trajectory.go).
func importedNotice(id, roundID string, it *acphostv1.CanonicalTurnItem, ts int64, lead bool) *conversationsv1.ConversationEventItem {
	noteKind, action := "notice", "通知"
	if lead {
		noteKind, action = "bg-wake", "唤醒"
	}
	label := strings.TrimSpace(it.GetLabel())
	if label == "" {
		label = "通知"
	}
	payload, _ := json.Marshal(map[string]any{"source": "imported", "notice": true, "noteKind": noteKind})
	return &conversationsv1.ConversationEventItem{
		Id:              id,
		RoundId:         roundID,
		Kind:            "system-note",
		ActionLabel:     action,
		Title:           label,
		Detail:          truncateInline(it.GetText(), 2048),
		Status:          "done",
		WakeAnchor:      lead,
		PayloadJson:     string(payload),
		CreatedAtUnixMs: ts,
	}
}

// importedToolEvent assimilates an imported tool call like a live one (same rows, same payload).
func importedToolEvent(
	profile *harness.ToolAssimilationProfile,
	evID, roundID, rtID, cwd string,
	roots []string,
	r *acphostv1.CanonicalRound,
	it *acphostv1.CanonicalTurnItem,
	ts int64,
) (*conversationsv1.ConversationEventItem, string, string) {
	callID := cmp.Or(it.GetCallId(), evID)
	toolName := cmp.Or(it.GetToolName(), "tool")
	acpStatus, status := "completed", "done"
	if it.GetIsError() {
		acpStatus, status = "failed", "failed"
	}
	outJSON, _ := json.Marshal(it.GetOutputText())
	argsStr := cmp.Or(strings.TrimSpace(it.GetArgumentsJson()), "{}")
	assim := harness.AssimilateToolUpdateWithProfile(
		profile,
		acp.NormalizedUpdate{
			ToolCallID: callID,
			ToolKind:   it.GetAcpKind(),
			Title:      toolName,
			Status:     acpStatus,
			RawInput:   json.RawMessage(argsStr),
			RawOutput:  outJSON,
			Meta:       map[string]any{"toolName": toolName},
		},
		toolName,
		it.GetAcpKind(),
		argsStr,
		ts,
		it.GetDurationMs(),
		cwd,
		roots,
	)
	detail := cmp.Or(assim.Detail, it.GetOutputText())
	return &conversationsv1.ConversationEventItem{
		Id:              evID,
		RoundId:         roundID,
		Kind:            assim.FlowKind,
		ActionLabel:     assim.ActionLabel,
		Title:           assim.Title,
		Detail:          truncateInline(detail, 2048),
		Status:          status,
		ModelLabel:      rtID,
		DurationMs:      it.GetDurationMs(),
		CreatedAtUnixMs: ts,
		PayloadJson:     assim.BuildPayloadJSON(callID, rtID, trackModeLabel(r.GetSourceTrackMode()), argsStr),
	}, detail, argsStr
}
