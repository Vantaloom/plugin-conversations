package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const sessionEventsDescription = "Read what another Vantaloom session (or your own pre-fork history) did without flooding your context: " +
	"overview TOC first, then specific round(s), drill into a large tool event by `event_id`, or search by keywords/kinds. " +
	"Pass optional `machine` (from `accessible_machines`) or a `vantaloom://machines/<nodeId>/sessions/<id>` link to read a session on " +
	"another machine; when `machine` is omitted and the session is not on this machine, your `accessible_machines` are searched automatically. " +
	"`action: \"overview\"` (default): `tail_rounds` (default 20, max 50, newest first; or `limit` default 10) with `before_round` or `offset` " +
	"for older pages — shows round number, round_id, deep link, time, model, user prompt, tool/error counts, and final reply preview. " +
	"`action: \"round\"`: pass `round_id` or 1-based `from_round`..`to_round` (at most 5 rounds per call); user/assistant messages are shown " +
	"up to `max_content_length` (default 4000, max 12000), while tool outputs >2KB fold into head/tail preview + byte/line counts + `event_id`. " +
	"`action: \"event\"` with `event_id` (and optional `round_id`, `offset`, `limit` default 8000 max 32000): reads full tool arguments and " +
	"paginated tool output. `action: \"search\"`: filter events of the last `limit` rounds (default 30, max 100) by `query` words and/or " +
	"`kinds` (`[\"user\",\"assistant\",\"tool\",\"error\"]`). A session dropped as @chat:\"title · id\" is read with that id. " + untrustedNotice

const (
	defaultOverviewRounds     = 10
	defaultTailOverviewRounds = 20
	maxOverviewRounds         = 50
	defaultSearchRounds       = 30
	maxSearchRounds           = 100
	defaultContentLength      = 4000
	maxContentLength          = 12000
	toolFoldByteThreshold     = 2048
	maxRoundRangeSpan         = 5
	defaultEventReadBytes     = 8000
	maxEventReadBytes         = 32000
	maxSearchHits             = 20
)

type eventsArgs struct {
	SessionID        string   `json:"session_id"`
	Machine          string   `json:"machine"`
	Action           string   `json:"action"`
	TailRounds       int      `json:"tail_rounds"`
	Order            string   `json:"order"`
	Offset           int      `json:"offset"`
	RoundID          string   `json:"round_id"`
	FromRound        int      `json:"from_round"`
	ToRound          int      `json:"to_round"`
	EventID          string   `json:"event_id"`
	Query            string   `json:"query"`
	Kinds            []string `json:"kinds"`
	Limit            int      `json:"limit"`
	BeforeRound      string   `json:"before_round"`
	MaxContentLength int      `json:"max_content_length"`
}

func (h *Handler) runSessionEvents(ctx context.Context, caller string, raw []byte) (string, error) {
	var p eventsArgs
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if _, _, rID, ok := parseSessionDeepLink(p.SessionID, h.selfNodeID()); ok && rID != "" && strings.TrimSpace(p.RoundID) == "" {
		p.RoundID = rID
		if strings.TrimSpace(p.Action) == "" {
			p.Action = "round"
		}
	}
	targetNode, _, _, c, err := h.resolveSessionTarget(ctx, caller, p.SessionID, p.Machine, true)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case "", "overview":
		return h.eventsOverview(ctx, caller, targetNode, c, p)
	case "round", "details":
		return h.eventsRound(ctx, caller, targetNode, c, p)
	case "event":
		return h.eventsSingleEvent(ctx, caller, targetNode, c, p)
	case "search":
		return h.eventsSearch(ctx, caller, targetNode, c, p)
	default:
		return "", fmt.Errorf("action must be overview, round, event or search, not %q", p.Action)
	}
}

func (h *Handler) sessionHeaderOnNode(targetNode string, c *conversationsv1.ConversationItem) string {
	selfID := h.selfNodeID()
	link := sessionLinkOnNode(targetNode, c.GetId(), selfID)
	if !node.IsLocal(targetNode, selfID) {
		return fmt.Sprintf("%s %q (%s on machine %s) — %s; %d rounds in total. %s",
			c.GetId(), titleOf(c), agentName(c), targetNode, stateOf(c).describe(), c.GetRoundCount(), link)
	}
	return fmt.Sprintf("%s %q (%s) — %s; %d rounds in total. %s",
		c.GetId(), titleOf(c), agentName(c), stateOf(c).describe(), c.GetRoundCount(), link)
}

func sessionProvenanceNote(caller string, c *conversationsv1.ConversationItem) string {
	if c.GetId() != caller {
		return ""
	}
	raw := strings.TrimSpace(c.GetForkSpecJson())
	if raw == "" {
		return ""
	}
	var spec struct {
		SourceRuntimeName string `json:"sourceRuntimeName"`
		SourceRuntime     string `json:"sourceRuntime"`
		ForkedRoundCount  uint32 `json:"forkedRoundCount"`
	}
	if json.Unmarshal([]byte(raw), &spec) != nil || spec.ForkedRoundCount == 0 {
		return "[Note: Earlier pre-fork rounds in this session are the authentic history between your user and the previous agent before you took over.]\n"
	}
	prevAgent := firstNonEmpty(spec.SourceRuntimeName, spec.SourceRuntime, "the previous agent")
	return fmt.Sprintf("[Note: Rounds #1–#%d in this session are the authentic pre-fork history between your user and %s before you took over.]\n", spec.ForkedRoundCount, prevAgent)
}

func (h *Handler) listRounds(ctx context.Context, targetNode, id string, page *commonv1.PageRequest) (*conversationsv1.ListRoundsResponse, error) {
	selfID := h.selfNodeID()
	res, err := h.store.ListRounds(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         targetForNode(targetNode, selfID),
		ConversationId: id,
		Page:           page,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func roundModelName(r *conversationsv1.RoundSummary) string {
	if fr := r.GetFinalReply(); fr != nil && strings.TrimSpace(fr.GetModelLabel()) != "" {
		return strings.TrimSpace(fr.GetModelLabel())
	}
	if lead := r.GetLeadEvent(); lead != nil && strings.TrimSpace(lead.GetModelLabel()) != "" {
		return strings.TrimSpace(lead.GetModelLabel())
	}
	return ""
}

func roundLineOnNode(targetNode, selfID, sessionID string, r *conversationsv1.RoundSummary) string {
	parts := []string{fmt.Sprintf("#%d round_id=%s", r.GetRoundIndex()+1, r.GetRoundId())}
	if ms := r.GetStartedAtUnixMs(); ms > 0 {
		parts = append(parts, time.UnixMilli(ms).Format("01-02 15:04"))
	}
	if mdl := roundModelName(r); mdl != "" {
		parts = append(parts, "model="+mdl)
	}
	if lead := r.GetLeadEvent(); lead != nil {
		who := "user"
		if lead.GetKind() != "user" {
			who = firstNonEmpty(lead.GetActionLabel(), lead.GetKind())
		}
		parts = append(parts, fmt.Sprintf("%s: %q", who, oneLine(firstNonEmpty(lead.GetTitle(), lead.GetDetail()), 140)))
	}
	if n := r.GetToolCount(); n > 0 {
		parts = append(parts, fmt.Sprintf("%d tool calls (%d edits, %d commands, %d reads, %d searches)", n, r.GetEditCount(), r.GetCommandCount(), r.GetReadCount(), r.GetSearchCount()))
	}
	if r.GetHasError() {
		parts = append(parts, "error")
	}
	if r.GetInterrupted() {
		parts = append(parts, "stopped by its user")
	}
	if r.GetLive() {
		parts = append(parts, "in progress")
	}
	if fr := r.GetFinalReply(); fr != nil {
		parts = append(parts, fmt.Sprintf("reply: %q", oneLine(firstNonEmpty(fr.GetTitle(), fr.GetDetail()), 200)))
	}
	parts = append(parts, roundLinkOnNode(targetNode, sessionID, r.GetRoundId(), selfID))
	return strings.Join(parts, " · ")
}

func resolveBackwardCursor(c *conversationsv1.ConversationItem, beforeRound string, offset int) (string, bool) {
	if cur := strings.TrimSpace(beforeRound); cur != "" {
		return cur, true
	}
	if offset <= 0 {
		return "", true
	}
	total := int(c.GetRoundCount())
	if total > 0 && offset >= total {
		return "", false
	}
	if total > 0 {
		return strconv.Itoa(total - offset), true
	}
	return "", true
}

func (h *Handler) eventsOverview(ctx context.Context, caller, targetNode string, c *conversationsv1.ConversationItem, p eventsArgs) (string, error) {
	limit := p.Limit
	reverse := strings.EqualFold(strings.TrimSpace(p.Order), "desc")
	if p.TailRounds > 0 {
		limit = p.TailRounds
		if !strings.EqualFold(strings.TrimSpace(p.Order), "asc") {
			reverse = true
		}
	} else if limit <= 0 {
		if reverse {
			limit = defaultTailOverviewRounds
		} else {
			limit = defaultOverviewRounds
		}
	}
	limit = min(limit, maxOverviewRounds)

	selfID := h.selfNodeID()
	var b strings.Builder
	b.WriteString(h.sessionHeaderOnNode(targetNode, c) + "\n")
	if node.IsLocal(targetNode, selfID) {
		b.WriteString(sessionProvenanceNote(caller, c))
	}

	cursor, hasWindow := resolveBackwardCursor(c, p.BeforeRound, p.Offset)
	if !hasWindow {
		b.WriteString("No older rounds at that offset.\n" + linkHint)
		return b.String(), nil
	}
	res, err := h.listRounds(ctx, targetNode, c.GetId(), &commonv1.PageRequest{Limit: uint32(limit), Cursor: cursor})
	if err != nil {
		return "", fmt.Errorf("read rounds: %w", err)
	}
	rounds := slices.Clone(res.GetRounds())
	if len(rounds) == 0 {
		b.WriteString("No rounds yet.")
		return b.String(), nil
	}
	oldestCursor := roundCursor(rounds)
	if reverse {
		slices.Reverse(rounds)
	}
	for _, r := range rounds {
		b.WriteString(roundLineOnNode(targetNode, selfID, c.GetId(), r) + "\n")
	}
	if meta := res.GetPageMeta(); meta.GetHasEarlier() && meta.GetPrevCursor() != "" {
		fmt.Fprintf(&b, "Older rounds: before_round=%q. Read round(s) in detail: action \"round\" with round_id or from_round..to_round.\n", oldestCursor)
	} else {
		b.WriteString("That is the whole session. Read round(s) in detail: action \"round\" with round_id or from_round..to_round.\n")
	}
	b.WriteString(linkHint)
	return b.String(), nil
}

func roundCursor(rounds []*conversationsv1.RoundSummary) string {
	return strconv.Itoa(int(rounds[0].GetRoundIndex()))
}

func contentLimit(p eventsArgs) int {
	if p.MaxContentLength <= 0 {
		return defaultContentLength
	}
	return min(p.MaxContentLength, maxContentLength)
}
