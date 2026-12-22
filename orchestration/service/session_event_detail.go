package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func (h *Handler) roundSummary(ctx context.Context, targetNode, id, roundID string) (*conversationsv1.RoundSummary, error) {
	notFound := fmt.Errorf("no round %q in this session (take round ids from an overview)", roundID)
	res, err := h.listRounds(ctx, targetNode, id, &commonv1.PageRequest{Limit: 1, Direction: commonv1.PageDirection_PAGE_DIRECTION_AROUND, AroundId: roundID})
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	for _, r := range res.GetRounds() {
		if r.GetRoundId() == roundID {
			return r, nil
		}
	}
	return nil, notFound
}

func (h *Handler) roundSummariesRange(ctx context.Context, targetNode, id string, fromRound, toRound int) ([]*conversationsv1.RoundSummary, error) {
	if fromRound <= 0 && toRound > 0 {
		fromRound = toRound
	}
	if toRound <= 0 && fromRound > 0 {
		toRound = fromRound
	}
	if fromRound <= 0 || toRound < fromRound {
		return nil, errors.New("from_round and to_round must be positive 1-based round numbers with from_round <= to_round")
	}
	span := toRound - fromRound + 1
	if span > maxRoundRangeSpan {
		return nil, fmt.Errorf("round range #%d–#%d spans %d rounds; request at most %d rounds per call", fromRound, toRound, span, maxRoundRangeSpan)
	}
	res, err := h.listRounds(ctx, targetNode, id, &commonv1.PageRequest{
		Limit:  uint32(span),
		Cursor: strconv.Itoa(toRound),
	})
	if err != nil {
		return nil, err
	}
	var out []*conversationsv1.RoundSummary
	for _, r := range res.GetRounds() {
		num := int(r.GetRoundIndex()) + 1
		if num >= fromRound && num <= toRound {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no rounds in range #%d–#%d in this session", fromRound, toRound)
	}
	return out, nil
}

func (h *Handler) roundEvents(ctx context.Context, targetNode, id, roundID string) ([]*conversationsv1.ConversationEventItem, error) {
	selfID := h.selfNodeID()
	res, err := h.store.GetRoundEvents(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
		Target: targetForNode(targetNode, selfID), ConversationId: id, RoundId: roundID, Page: &commonv1.PageRequest{Limit: 500},
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetEvents(), nil
}

func foldPreview(text string, headRunes, tailRunes int) string {
	r := []rune(text)
	if len(r) <= headRunes+tailRunes+20 {
		return text
	}
	if tailRunes <= 0 {
		return string(r[:headRunes]) + "…"
	}
	return string(r[:headRunes]) + "\n…\n" + string(r[len(r)-tailRunes:])
}

func eventBlock(sessionID, roundID string, ev *conversationsv1.ConversationEventItem, maxChars int) string {
	kind := ev.GetKind()
	switch kind {
	case "user", "assistant":
		return fmt.Sprintf("[%s] %s", kind, clip(firstNonEmpty(ev.GetTitle(), ev.GetDetail()), maxChars))
	}
	head := fmt.Sprintf("[%s]", kind)
	if l := strings.TrimSpace(ev.GetActionLabel()); l != "" {
		head += " " + l
	}
	if t := strings.TrimSpace(ev.GetTitle()); t != "" {
		head += " " + oneLine(t, 200)
	}
	if s := strings.TrimSpace(ev.GetStatus()); s != "" && s != "done" {
		head += " — " + s
	}
	if eid := strings.TrimSpace(ev.GetId()); eid != "" {
		head += fmt.Sprintf(" (event_id=%s)", eid)
	}

	detail := strings.TrimSpace(ev.GetDetail())
	outBlob := ev.GetRawOutputBlob()
	if outBlob.GetBlobId() == "" {
		outBlob = ev.GetDetailBlob()
	}
	totalBytes := int(outBlob.GetByteLength())
	if totalBytes == 0 {
		totalBytes = len(detail)
	}
	totalLines := int(outBlob.GetLineCount())
	if totalLines == 0 && detail != "" {
		totalLines = strings.Count(detail, "\n") + 1
	}

	needsFold := outBlob.GetBlobId() != "" || len(detail) > toolFoldByteThreshold
	if !needsFold {
		if detail != "" {
			head += "\n" + clip(detail, maxChars)
		}
		return head
	}

	preview := detail
	if preview == "" && outBlob.GetInlinePreview() != "" {
		preview = strings.TrimSpace(outBlob.GetInlinePreview())
	}
	if preview != "" {
		if outBlob.GetBlobId() != "" && len(detail) <= toolFoldByteThreshold {
			head += "\n" + foldPreview(preview, 600, 0)
		} else {
			head += "\n" + foldPreview(preview, 600, 300)
		}
	}
	head += fmt.Sprintf(
		"\n[truncated: %d bytes, %d lines — read full input/output with vantaloom_session_events action=\"event\", session_id=%q, round_id=%q, event_id=%q]",
		totalBytes, totalLines, sessionID, roundID, ev.GetId(),
	)
	return head
}

func (h *Handler) eventsRound(ctx context.Context, caller, targetNode string, c *conversationsv1.ConversationItem, p eventsArgs) (string, error) {
	var summaries []*conversationsv1.RoundSummary
	roundID := strings.TrimSpace(p.RoundID)
	switch {
	case roundID != "":
		sum, err := h.roundSummary(ctx, targetNode, c.GetId(), roundID)
		if err != nil {
			return "", err
		}
		summaries = []*conversationsv1.RoundSummary{sum}
	case p.FromRound > 0 || p.ToRound > 0:
		var err error
		summaries, err = h.roundSummariesRange(ctx, targetNode, c.GetId(), p.FromRound, p.ToRound)
		if err != nil {
			return "", err
		}
	default:
		return "", errors.New("round_id (or 1-based from_round..to_round) is required for action \"round\"")
	}

	selfID := h.selfNodeID()
	maxChars := contentLimit(p)
	var b strings.Builder
	b.WriteString(h.sessionHeaderOnNode(targetNode, c) + "\n")
	if node.IsLocal(targetNode, selfID) {
		b.WriteString(sessionProvenanceNote(caller, c))
	}
	for idx, sum := range summaries {
		if idx > 0 {
			b.WriteString("---\n")
		}
		rid := sum.GetRoundId()
		events, err := h.roundEvents(ctx, targetNode, c.GetId(), rid)
		if err != nil {
			return "", fmt.Errorf("read round %s: %w", rid, err)
		}
		b.WriteString(roundLineOnNode(targetNode, selfID, c.GetId(), sum) + "\n\n")
		seen := map[string]bool{}
		write := func(ev *conversationsv1.ConversationEventItem) {
			if ev == nil || seen[ev.GetId()] {
				return
			}
			seen[ev.GetId()] = true
			b.WriteString(eventBlock(c.GetId(), rid, ev, maxChars) + "\n\n")
		}
		write(sum.GetLeadEvent())
		for _, ev := range events {
			write(ev)
		}
		write(sum.GetFinalReply())
	}
	b.WriteString(linkHint)
	return b.String(), nil
}

func (h *Handler) findEventInSession(ctx context.Context, targetNode, convID, hintRoundID, eventID string) (*conversationsv1.RoundSummary, *conversationsv1.ConversationEventItem, error) {
	checkRound := func(r *conversationsv1.RoundSummary) (*conversationsv1.ConversationEventItem, error) {
		if r == nil {
			return nil, nil
		}
		if r.GetLeadEvent().GetId() == eventID {
			return r.GetLeadEvent(), nil
		}
		if r.GetFinalReply().GetId() == eventID {
			return r.GetFinalReply(), nil
		}
		evs, err := h.roundEvents(ctx, targetNode, convID, r.GetRoundId())
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			if ev.GetId() == eventID {
				return ev, nil
			}
		}
		return nil, nil
	}

	if rid := strings.TrimSpace(hintRoundID); rid != "" {
		sum, err := h.roundSummary(ctx, targetNode, convID, rid)
		if err != nil {
			return nil, nil, err
		}
		ev, err := checkRound(sum)
		if err != nil {
			return nil, nil, err
		}
		if ev != nil {
			return sum, ev, nil
		}
	}

	cursor := ""
	for range 10 {
		res, err := h.listRounds(ctx, targetNode, convID, &commonv1.PageRequest{Limit: 50, Cursor: cursor})
		if err != nil {
			return nil, nil, err
		}
		rounds := res.GetRounds()
		for i := len(rounds) - 1; i >= 0; i-- {
			ev, err := checkRound(rounds[i])
			if err != nil {
				return nil, nil, err
			}
			if ev != nil {
				return rounds[i], ev, nil
			}
		}
		if !res.GetPageMeta().GetHasEarlier() || len(rounds) == 0 {
			break
		}
		cursor = roundCursor(rounds)
	}
	return nil, nil, fmt.Errorf("no event %q found in session %s", eventID, convID)
}

func (h *Handler) readEventInputText(ctx context.Context, targetNode, convID string, ev *conversationsv1.ConversationEventItem) string {
	selfID := h.selfNodeID()
	if bid := ev.GetRawInputBlob().GetBlobId(); bid != "" {
		zero := uint64(0)
		res, err := h.store.ReadConversationBlob(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
			Target: targetForNode(targetNode, selfID), ConversationId: convID, BlobId: bid, AfterOffset: &zero, MaxBytes: maxEventReadBytes,
		}))
		if err == nil {
			if txt := strings.TrimSpace(res.Msg.GetText()); txt != "" {
				return txt
			}
			if len(res.Msg.GetData()) > 0 {
				return strings.TrimSpace(string(res.Msg.GetData()))
			}
		}
	}
	if pj := strings.TrimSpace(ev.GetPayloadJson()); pj != "" {
		var parsed struct {
			ToolDiagnostics struct {
				RawInput string `json:"rawInput"`
			} `json:"toolDiagnostics"`
			ToolMeta struct {
				CanonicalArgs string `json:"canonicalArgs"`
			} `json:"toolMeta"`
		}
		if json.Unmarshal([]byte(pj), &parsed) == nil {
			if v := strings.TrimSpace(parsed.ToolDiagnostics.RawInput); v != "" {
				return v
			}
			if v := strings.TrimSpace(parsed.ToolMeta.CanonicalArgs); v != "" {
				return v
			}
		}
	}
	return ""
}

func (h *Handler) eventsSingleEvent(ctx context.Context, caller, targetNode string, c *conversationsv1.ConversationItem, p eventsArgs) (string, error) {
	eventID := strings.TrimSpace(p.EventID)
	if eventID == "" {
		return "", errors.New("event_id is required for action \"event\" (take it from a folded tool line in action \"round\")")
	}
	if p.Offset < 0 {
		return "", errors.New("offset must not be negative")
	}
	limit := p.Limit
	if limit <= 0 {
		limit = defaultEventReadBytes
	}
	limit = min(limit, maxEventReadBytes)

	sum, ev, err := h.findEventInSession(ctx, targetNode, c.GetId(), p.RoundID, eventID)
	if err != nil {
		return "", err
	}

	selfID := h.selfNodeID()
	var b strings.Builder
	b.WriteString(h.sessionHeaderOnNode(targetNode, c) + "\n")
	if node.IsLocal(targetNode, selfID) {
		b.WriteString(sessionProvenanceNote(caller, c))
	}
	fmt.Fprintf(&b, "round: #%d round_id=%s · %s\n", sum.GetRoundIndex()+1, sum.GetRoundId(), roundLinkOnNode(targetNode, c.GetId(), sum.GetRoundId(), selfID))
	fmt.Fprintf(&b, "event: id=%s kind=%s", ev.GetId(), ev.GetKind())
	if act := strings.TrimSpace(ev.GetActionLabel()); act != "" {
		fmt.Fprintf(&b, " action=%q", act)
	}
	if st := strings.TrimSpace(ev.GetStatus()); st != "" {
		fmt.Fprintf(&b, " status=%s", st)
	}
	if ev.GetDurationMs() > 0 {
		fmt.Fprintf(&b, " duration_ms=%d", ev.GetDurationMs())
	}
	b.WriteString("\n")
	if t := strings.TrimSpace(ev.GetTitle()); t != "" && ev.GetKind() != "user" && ev.GetKind() != "assistant" {
		fmt.Fprintf(&b, "title: %s\n", t)
	}
	if inTxt := h.readEventInputText(ctx, targetNode, c.GetId(), ev); inTxt != "" {
		fmt.Fprintf(&b, "input:\n%s\n", clip(inTxt, maxContentLength))
	}

	outBlob := ev.GetRawOutputBlob()
	if outBlob.GetBlobId() == "" {
		outBlob = ev.GetDetailBlob()
	}
	if outBlob.GetBlobId() != "" {
		off := uint64(p.Offset)
		res, err := h.store.ReadConversationBlob(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.ReadConversationBlobRequest{
			Target: targetForNode(targetNode, selfID), ConversationId: c.GetId(), BlobId: outBlob.GetBlobId(), AfterOffset: &off, MaxBytes: uint32(limit),
		}))
		if err != nil {
			return "", fmt.Errorf("read event blob %s: %w", outBlob.GetBlobId(), err)
		}
		chunk := res.Msg.GetText()
		if chunk == "" && len(res.Msg.GetData()) > 0 {
			chunk = string(res.Msg.GetData())
		}
		fmt.Fprintf(&b, "output [bytes %d–%d of %d]:\n%s\n", res.Msg.GetStartOffset(), res.Msg.GetEndOffset(), res.Msg.GetTotalBytes(), chunk)
		if res.Msg.GetHasMore() {
			fmt.Fprintf(&b, "[more output remains: pass offset=%d with action=\"event\", round_id=%q, event_id=%q]\n", res.Msg.GetEndOffset(), sum.GetRoundId(), ev.GetId())
		}
	} else {
		body := ev.GetDetail()
		if body == "" && (ev.GetKind() == "user" || ev.GetKind() == "assistant") {
			body = ev.GetTitle()
		}
		total := len(body)
		start := min(p.Offset, total)
		for start < total && !utf8.RuneStart(body[start]) {
			start++
		}
		end := min(total, start+limit)
		for end < total && !utf8.RuneStart(body[end]) {
			end++
		}
		fmt.Fprintf(&b, "output [bytes %d–%d of %d]:\n%s\n", start, end, total, body[start:end])
		if end < total {
			fmt.Fprintf(&b, "[more output remains: pass offset=%d with action=\"event\", round_id=%q, event_id=%q]\n", end, sum.GetRoundId(), ev.GetId())
		}
	}
	b.WriteString(linkHint)
	return b.String(), nil
}
