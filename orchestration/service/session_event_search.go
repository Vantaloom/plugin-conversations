package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func normalizeKindFilters(kinds []string) (map[string]bool, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	out := make(map[string]bool, len(kinds))
	for _, raw := range kinds {
		k := strings.ToLower(strings.TrimSpace(raw))
		switch k {
		case "user", "assistant", "tool", "error":
			out[k] = true
		case "":
		default:
			return nil, fmt.Errorf("kinds must be selected from user, assistant, tool, error (got %q)", raw)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func eventMatchesKindFilter(ev *conversationsv1.ConversationEventItem, filter map[string]bool) bool {
	if len(filter) == 0 {
		return true
	}
	k := ev.GetKind()
	st := strings.ToLower(strings.TrimSpace(ev.GetStatus()))
	if filter["user"] && k == "user" {
		return true
	}
	if filter["assistant"] && (k == "assistant" || k == "done") {
		return true
	}
	if filter["tool"] && slices.Contains([]string{
		"tool", "read", "search", "change", "plan",
		"browser", "agent", "subagent", "memory", "skill",
		"plan-question", "process", "mcp-install", "question",
	}, k) {
		return true
	}
	if filter["error"] && (k == "error" || st == "failed" || st == "error") {
		return true
	}
	return false
}

func (h *Handler) eventsSearch(ctx context.Context, caller, targetNode string, c *conversationsv1.ConversationItem, p eventsArgs) (string, error) {
	kindFilter, err := normalizeKindFilters(p.Kinds)
	if err != nil {
		return "", err
	}
	words := strings.Fields(strings.ToLower(p.Query))
	if len(words) == 0 && len(kindFilter) == 0 {
		return "", errors.New("query or kinds is required for action \"search\"")
	}
	limit := p.Limit
	if limit <= 0 {
		limit = defaultSearchRounds
	}
	limit = min(limit, maxSearchRounds)
	res, err := h.listRounds(ctx, targetNode, c.GetId(), &commonv1.PageRequest{Limit: uint32(limit), Cursor: strings.TrimSpace(p.BeforeRound)})
	if err != nil {
		return "", fmt.Errorf("read rounds: %w", err)
	}
	rounds := res.GetRounds()
	if len(rounds) == 0 {
		return h.sessionHeaderOnNode(targetNode, c) + "\nNo rounds yet.", nil
	}
	matches := func(ev *conversationsv1.ConversationEventItem) bool {
		if !eventMatchesKindFilter(ev, kindFilter) {
			return false
		}
		if len(words) == 0 {
			return true
		}
		hay := strings.ToLower(ev.GetActionLabel() + " " + ev.GetTitle() + " " + ev.GetDetail())
		for _, w := range words {
			if !strings.Contains(hay, w) {
				return false
			}
		}
		return true
	}
	selfID := h.selfNodeID()
	var hits []string
	full := false
	for i := len(rounds) - 1; i >= 0 && !full; i-- {
		r := rounds[i]
		evs, err := h.roundEvents(ctx, targetNode, c.GetId(), r.GetRoundId())
		if err != nil {
			return "", fmt.Errorf("read round %s: %w", r.GetRoundId(), err)
		}
		all := append([]*conversationsv1.ConversationEventItem{r.GetLeadEvent()}, evs...)
		all = append(all, r.GetFinalReply())
		seen := map[string]bool{}
		for _, ev := range all {
			if ev == nil || seen[ev.GetId()] || !matches(ev) {
				continue
			}
			seen[ev.GetId()] = true
			hits = append(hits, fmt.Sprintf("#%d round_id=%s %s %s", r.GetRoundIndex()+1, r.GetRoundId(), roundLinkOnNode(targetNode, c.GetId(), r.GetRoundId(), selfID), oneLine(eventBlock(c.GetId(), r.GetRoundId(), ev, 300), 320)))
			if len(hits) >= maxSearchHits {
				full = true
				break
			}
		}
	}
	var b strings.Builder
	b.WriteString(h.sessionHeaderOnNode(targetNode, c) + "\n")
	if node.IsLocal(targetNode, selfID) {
		b.WriteString(sessionProvenanceNote(caller, c))
	}
	first, last := rounds[0].GetRoundIndex()+1, rounds[len(rounds)-1].GetRoundIndex()+1
	if len(hits) == 0 {
		criteria := strings.Join(words, " ")
		if len(kindFilter) > 0 {
			criteria = strings.TrimSpace(criteria + fmt.Sprintf(" (kinds=%v)", p.Kinds))
		}
		fmt.Fprintf(&b, "No event in rounds #%d–#%d contains all of: %s.\n", first, last, criteria)
	} else {
		b.WriteString(strings.Join(hits, "\n") + "\n")
		if full {
			fmt.Fprintf(&b, "Stopped at %d hits (newest first); narrow the query for more.\n", maxSearchHits)
		}
	}
	if res.GetPageMeta().GetHasEarlier() {
		fmt.Fprintf(&b, "Scanned rounds #%d–#%d only; older rounds were not searched: pass before_round=%q.\n", first, last, roundCursor(rounds))
	} else {
		fmt.Fprintf(&b, "Scanned every round (#%d–#%d).\n", first, last)
	}
	b.WriteString(linkHint)
	return b.String(), nil
}
