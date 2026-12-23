package service

import (
	"context"
	"slices"
	"strconv"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Restarting an agent in a conversation too long to give back whole. What counts is what would be replayed, not the
// conversation's size: one that compacts regularly stays short here however long it gets. When even the part since the
// latest compaction is too much, the agent gets the summary that compaction left, the most recent rounds, and an
// envelope that says how to read the rest — without the first two it would not know what it was doing.

const (
	maxReplayRounds = 200
	maxReplayBytes  = 4 * 1024 * 1024
	// recentReplayBytes is how much of the latest rounds goes with the envelope: about 40k tokens, which leaves room to
	// work in the smallest context windows agents run with.
	recentReplayBytes = 128 * 1024
)

func (h *Handler) longConversationHistory(ctx context.Context, link historyLink, rep conversationReplay) ([]*acphostv1.CanonicalRound, string, error) {
	summary, err := h.compactionSummaryBefore(ctx, link.convID, rep.firstIndex)
	if err != nil {
		return nil, "", err
	}
	first, used := len(rep.rounds)-1, 0
	for i := first; i >= 0; i-- {
		used += replaySize(rep.rounds[i].GetItems())
		if used > recentReplayBytes {
			break
		}
		first = i
	}
	recent := slices.Clone(rep.rounds[first:])
	if first == len(rep.rounds)-1 {
		recent[0] = recent[0].CloneVT()
		recent[0].Items = recentItems(recent[0].GetItems(), recentReplayBytes)
	}

	link.fork = false
	link.rounds = rep.indexes[first]
	if link.toc, err = h.roundsBefore(ctx, link.convID, link.rounds, ""); err != nil {
		return nil, "", err
	}
	if summary != "" {
		link.summarized = true
		recent = slices.Insert(recent, 0, &acphostv1.CanonicalRound{
			RoundId: compactionSummaryRoundID,
			Items:   []*acphostv1.CanonicalTurnItem{compactedSummaryItem(summary)},
		})
	}
	return recent, link.render(), nil
}

const compactionSummaryRoundID = "compaction-summary"

// recentItems keeps the end of a round within budget, and always the message it works on.
func recentItems(items []*acphostv1.CanonicalTurnItem, budget int) []*acphostv1.CanonicalTurnItem {
	first, used := len(items), 0
	for i := len(items) - 1; i >= 0; i-- {
		used += replaySize(items[i : i+1])
		if used > budget {
			break
		}
		first = i
	}
	task := slices.IndexFunc(items, func(it *acphostv1.CanonicalTurnItem) bool { return it.GetKind() == "user" })
	if task < 0 || task >= first {
		return items[first:]
	}
	return append([]*acphostv1.CanonicalTurnItem{items[task]}, items[first:]...)
}

// compactionSummaryBefore is the summary of the latest compaction in the rounds before index; "" when there is none.
func (h *Handler) compactionSummaryBefore(ctx context.Context, convID string, index uint32) (string, error) {
	cursor := strconv.FormatUint(uint64(index), 10)
	for index > 0 {
		// Without a round id the store pages through the events of whole rounds, from the newest back.
		res, err := h.convClient.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: convID,
			Page:           &commonv1.PageRequest{Cursor: cursor},
		}))
		if err != nil {
			return "", err
		}
		for _, ev := range slices.Backward(res.Msg.GetEvents()) {
			if cut, ok := compactionCut(ev); ok {
				return cut.summary, nil
			}
		}
		meta := res.Msg.GetPageMeta()
		if !meta.GetHasEarlier() || meta.GetPrevCursor() == "" {
			return "", nil
		}
		cursor = meta.GetPrevCursor()
	}
	return "", nil
}
