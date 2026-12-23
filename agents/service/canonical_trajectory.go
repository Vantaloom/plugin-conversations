package service

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const maxBlobReadBytes = 4 * 1024 * 1024 // 256 KiB cap per historical tool payload during cross-agent relay/export

// replayScope limits what replayConversation rebuilds. The zero value is the whole conversation (from its latest
// compaction on).
type replayScope struct {
	excludeRound string // the round about to be prompted
	fromIndex    uint32 // rounds before it are not wanted
	maxRounds    int    // 0 = no limit
	maxBytes     int    // 0 = no limit; the newest round is kept whatever its size
}

// conversationReplay is a conversation as an agent gets it back.
type conversationReplay struct {
	rounds  []*acphostv1.CanonicalRound // oldest first
	indexes []uint32                    // each round's index in the conversation
	// compacted: the first round starts from a compaction summary, which stands for everything before it.
	compacted bool
	// firstIndex is where the replayed part starts; leftOut means scope's limits (not the conversation's beginning or a
	// compaction) decided that.
	firstIndex uint32
	leftOut    bool
	title      string
	primaryCwd string
}

// loadCanonicalRounds reconstructs a lossless, vendor-neutral `CanonicalRound[]` trajectory directly
// from Vantaloom's single authoritative store (`ConversationsService`), reading externalized blobs from
// `blobs.pack` when needed. If `excludeRoundID` is non-empty, skips that round (e.g. the active prompt round).
func (h *Handler) loadCanonicalRounds(
	ctx context.Context,
	conversationID string,
	excludeRoundID string,
) (rounds []*acphostv1.CanonicalRound, title string, primaryCwd string, err error) {
	rep, err := h.replayConversation(ctx, conversationID, replayScope{excludeRound: excludeRoundID})
	return rep.rounds, rep.title, rep.primaryCwd, err
}

// replayConversation rebuilds the conversation from its end backwards and stops at the latest compaction: what was
// folded into a summary is never read again.
func (h *Handler) replayConversation(ctx context.Context, conversationID string, scope replayScope) (conversationReplay, error) {
	var rep conversationReplay
	convID := strings.TrimSpace(conversationID)
	if convID == "" || h.convClient == nil {
		return rep, nil
	}
	nodeTarget := &commonv1.NodeTarget{NodeId: node.TargetNodeFrom(ctx)}

	convRes, gErr := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         nodeTarget,
		ConversationId: convID,
	}))
	if gErr != nil {
		code := connect.CodeOf(gErr)
		if code != connect.CodeNotFound && code != connect.CodeUnimplemented {
			return rep, gErr
		}
	} else if convRes.Msg.GetConversation() != nil {
		rep.title = convRes.Msg.GetConversation().GetTitle()
		if roots := convRes.Msg.GetConversation().GetWorkspaceRoots(); len(roots) > 0 {
			rep.primaryCwd = roots[0]
		}
	}

	bytesUsed := 0
	err := h.eachRoundBackward(ctx, convID, func(rs *conversationsv1.RoundSummary) (bool, error) {
		rid := rs.GetRoundId()
		if rs.GetRoundIndex() < scope.fromIndex {
			return false, nil
		}
		if rid == "" || (scope.excludeRound != "" && rid == scope.excludeRound) {
			return true, nil
		}
		if scope.maxRounds > 0 && len(rep.rounds) >= scope.maxRounds {
			rep.leftOut = true
			return false, nil
		}
		round, err := h.replayRound(ctx, convID, nodeTarget, rs)
		if err != nil {
			return false, err
		}
		// L94: A dead failed round ([user, error] with zero thoughts, tools, compression, or assistant output)
		// never completed a turn; replaying its unanswered user prompt poisons PriorRounds on rebuild.
		if len(round.items) == 0 || round.dead() {
			return true, nil
		}
		size := replaySize(round.items)
		if scope.maxBytes > 0 && len(rep.rounds) > 0 && bytesUsed+size > scope.maxBytes {
			rep.leftOut = true
			return false, nil
		}
		bytesUsed += size
		rep.firstIndex = rs.GetRoundIndex()
		rep.indexes = append(rep.indexes, rs.GetRoundIndex())
		rep.rounds = append(rep.rounds, &acphostv1.CanonicalRound{
			RoundId:         rid,
			StartedAtUnixMs: rs.GetStartedAtUnixMs(),
			EndedAtUnixMs:   rs.GetEndedAtUnixMs(),
			SourceRuntimeId: round.sourceRuntime,
			SourceTrackMode: round.sourceTrack,
			Items:           round.items,
		})
		rep.compacted = round.compacted
		return !round.compacted, nil
	})
	slices.Reverse(rep.rounds)
	slices.Reverse(rep.indexes)
	return rep, err
}

func replaySize(items []*acphostv1.CanonicalTurnItem) int {
	n := 0
	for _, it := range items {
		n += len(it.GetText()) + len(it.GetArgumentsJson()) + len(it.GetOutputText())
	}
	return n
}

// eachRoundBackward visits the conversation's rounds from the newest to the oldest until visit returns false. A
// conversation that does not exist has none.
func (h *Handler) eachRoundBackward(ctx context.Context, convID string, visit func(*conversationsv1.RoundSummary) (bool, error)) error {
	cursor := ""
	for {
		res, err := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
			Target:         &commonv1.NodeTarget{NodeId: node.TargetNodeFrom(ctx)},
			ConversationId: convID,
			Page:           &commonv1.PageRequest{Limit: 200, Cursor: cursor},
		}))
		if err != nil {
			code := connect.CodeOf(err)
			if code == connect.CodeNotFound || code == connect.CodeUnimplemented {
				return nil
			}
			return err
		}
		page := slices.Clone(res.Msg.GetRounds())
		slices.SortFunc(page, func(a, b *conversationsv1.RoundSummary) int {
			return cmp.Compare(b.GetRoundIndex(), a.GetRoundIndex())
		})
		for _, rs := range page {
			more, err := visit(rs)
			if err != nil || !more {
				return err
			}
		}
		// A page without a direction is the newest one before the cursor: the one before it is prev_cursor.
		meta := res.Msg.GetPageMeta()
		if !meta.GetHasEarlier() || meta.GetPrevCursor() == "" {
			return nil
		}
		cursor = meta.GetPrevCursor()
	}
}

// roundEvents is every event of a round in order, its lead message and final reply included.
func (h *Handler) roundEvents(ctx context.Context, convID string, target *commonv1.NodeTarget, rs *conversationsv1.RoundSummary) ([]*conversationsv1.ConversationEventItem, error) {
	byID := make(map[string]*conversationsv1.ConversationEventItem)
	add := func(ev *conversationsv1.ConversationEventItem) {
		if ev != nil && ev.GetId() != "" {
			byID[ev.GetId()] = ev
		}
	}
	add(rs.GetLeadEvent())
	for _, inl := range rs.GetInlineEvents() {
		add(inl)
	}
	if rs.GetMidEventCount() > 0 || len(rs.GetInlineEvents()) == 0 {
		cursor := ""
		for {
			res, err := h.convClient.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
				Target:         target,
				ConversationId: convID,
				RoundId:        rs.GetRoundId(),
				Page:           &commonv1.PageRequest{Limit: 500, Cursor: cursor},
			}))
			if err != nil {
				if connect.CodeOf(err) == connect.CodeUnimplemented {
					break
				}
				return nil, err
			}
			for _, ev := range res.Msg.GetEvents() {
				add(ev)
			}
			meta := res.Msg.GetPageMeta()
			if !meta.GetHasMore() || meta.GetNextCursor() == "" {
				break
			}
			cursor = meta.GetNextCursor()
		}
	}
	add(rs.GetFinalReply())

	events := make([]*conversationsv1.ConversationEventItem, 0, len(byID))
	for _, ev := range byID {
		events = append(events, ev)
	}
	slices.SortFunc(events, func(a, b *conversationsv1.ConversationEventItem) int {
		return cmp.Compare(a.GetSeq(), b.GetSeq())
	})
	return events, nil
}

// replayedRound is one round as an agent gets it back.
type replayedRound struct {
	items     []*acphostv1.CanonicalTurnItem
	compacted bool // a compaction in it stands for everything before
	progress  bool // the agent did something in it: thought, called a tool, answered, compacted
	// failure is the error the round ended with; nil when the agent got further after its last error, or had none.
	failure       *conversationsv1.ConversationEventItem
	failed        bool // it has an error, whatever came after
	sourceRuntime string
	sourceTrack   acphostv1.AgentTrackMode
}

// dead: the round failed before the agent did anything.
func (r *replayedRound) dead() bool { return r.failed && !r.progress }

func (h *Handler) replayRound(ctx context.Context, convID string, target *commonv1.NodeTarget, rs *conversationsv1.RoundSummary) (*replayedRound, error) {
	events, err := h.roundEvents(ctx, convID, target, rs)
	if err != nil {
		return nil, err
	}
	round := &replayedRound{failed: rs.GetHasError()}

	// Only the last compaction counts, and what it folded away is not read: its outputs can be megabytes.
	start := 0
	var cut contextCut
	for i, ev := range events {
		if c, ok := compactionCut(ev); ok {
			start, cut, round.compacted = i+1, c, true
		}
	}
	if round.compacted {
		round.progress = true
		var task *acphostv1.CanonicalTurnItem
		for _, ev := range events[:start] {
			if task, err = h.replayInputEvent(ctx, convID, ev); err != nil {
				return nil, err
			}
			if task != nil {
				break
			}
		}
		round.items = compactedRoundItems(cut, task)
	}

	for i, ev := range events {
		if round.sourceRuntime == "" {
			round.sourceRuntime = strings.TrimSpace(ev.GetModelLabel())
		}
		if i < start {
			continue
		}
		if ev.GetKind() == "error" {
			// "retried" is a request the agent repeated by itself, not the end of the attempt.
			if ev.GetStatus() != "retried" {
				round.failed, round.failure = true, ev
			}
			continue
		}
		input, err := h.replayInputEvent(ctx, convID, ev)
		if err != nil {
			return nil, err
		}
		if input != nil {
			round.items = append(round.items, input)
			continue
		}
		item, err := h.replayAgentEvent(ctx, convID, ev, round)
		if err != nil {
			return nil, err
		}
		if item != nil {
			round.progress, round.failure = true, nil
			round.items = append(round.items, item)
		}
	}
	return round, nil
}

// replayInputEvent is what the agent was given by this event (a message of the user, a notice); nil for anything else.
func (h *Handler) replayInputEvent(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem) (*acphostv1.CanonicalTurnItem, error) {
	switch ev.GetKind() {
	case "user", "nudge":
		txt, err := h.resolveEventFullText(ctx, convID, ev, true)
		if err != nil {
			return nil, err
		}
		// The agent got the message's attachments listed after it (prompt_attachments.go); so does a rebuilt context.
		txt += storedAttachmentLines(ev.GetAttachments())
		imgArgsJSON := encodeUserImageAttachmentsJSON(ev.GetAttachments())
		if strings.TrimSpace(txt) == "" && imgArgsJSON == "" {
			return nil, nil
		}
		return &acphostv1.CanonicalTurnItem{Kind: "user", Text: txt, ArgumentsJson: imgArgsJSON}, nil

	case "system-note":
		// A notice the inbox handed over (background command result, plugin wake): the agent read it, so a
		// rebuilt context has it too, worded as the agent got it (inbox.go formatNotice).
		label, isNotice := noticeLabel(ev)
		if !isNotice {
			return nil, nil
		}
		txt, err := h.resolveEventDetailText(ctx, convID, ev)
		if err != nil || strings.TrimSpace(txt) == "" {
			return nil, err
		}
		return &acphostv1.CanonicalTurnItem{Kind: "user", Text: formatNoticeText(label, txt)}, nil
	}
	return nil, nil
}

// replayAgentEvent is what the agent did in this event; nil when it is nothing an agent's context holds.
func (h *Handler) replayAgentEvent(ctx context.Context, convID string, ev *conversationsv1.ConversationEventItem, round *replayedRound) (*acphostv1.CanonicalTurnItem, error) {
	switch ev.GetKind() {
	case "thought":
		txt, err := h.resolveEventDetailText(ctx, convID, ev)
		if err != nil {
			return nil, err
		}
		thoughtMetaJSON := strings.TrimSpace(ev.GetPayloadJson())
		if strings.TrimSpace(txt) == "" && thoughtMetaJSON == "" {
			return nil, nil
		}
		return &acphostv1.CanonicalTurnItem{Kind: "thought", Text: txt, ArgumentsJson: thoughtMetaJSON}, nil

	case "assistant", "done":
		txt, err := h.resolveEventFullText(ctx, convID, ev, true)
		if err != nil || strings.TrimSpace(txt) == "" {
			return nil, err
		}
		return &acphostv1.CanonicalTurnItem{Kind: "assistant", Text: txt}, nil
	}

	if !isAssimilatedToolFlowEvent(ev) {
		return nil, nil
	}
	callID, toolName, acpKind, trackStr := parseStoredToolMeta(ev)
	if round.sourceTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
		round.sourceTrack = parseTrackModeString(trackStr)
	}
	if ev.GetKind() == "plan" && toolName == "" {
		txt, err := h.resolveEventDetailText(ctx, convID, ev)
		if err != nil || strings.TrimSpace(txt) == "" {
			return nil, err
		}
		return &acphostv1.CanonicalTurnItem{Kind: "thought", Text: txt}, nil
	}
	argsJSON, err := h.resolveEventRawInputJSON(ctx, convID, ev)
	if err != nil {
		return nil, err
	}
	outText, err := h.resolveEventRawOutputText(ctx, convID, ev)
	if err != nil {
		return nil, err
	}
	// A call the user's stop cut did not finish: the agent reads it as interrupted (an error result, the
	// way Claude Code records it), while the workbench shows it as stopped, not failed.
	stopped := ev.GetToolPhase() == toolPhaseStopped
	if stopped && strings.TrimSpace(outText) == "" {
		outText = "[Request interrupted by user for tool use]"
	}
	return &acphostv1.CanonicalTurnItem{
		Kind:          "tool",
		CallId:        callID,
		ToolName:      toolName,
		AcpKind:       acpKind,
		ArgumentsJson: argsJSON,
		OutputText:    outText,
		IsError:       ev.GetStatus() == "failed" || stopped,
		DurationMs:    ev.GetDurationMs(),
	}, nil
}

type canonicalImageRef struct {
	MediaType string `json:"mediaType"`
	Path      string `json:"path"`
}

func encodeUserImageAttachmentsJSON(atts []*conversationsv1.ConversationAttachment) string {
	var imgs []canonicalImageRef
	for _, a := range atts {
		if a == nil {
			continue
		}
		mime := strings.TrimSpace(a.GetMimeType())
		p := strings.TrimSpace(a.GetLocalPath())
		if p == "" || !strings.HasPrefix(strings.ToLower(mime), "image/") {
			continue
		}
		imgs = append(imgs, canonicalImageRef{MediaType: mime, Path: p})
	}
	if len(imgs) == 0 {
		return ""
	}
	raw, err := json.Marshal(map[string]any{"images": imgs})
	if err != nil {
		return ""
	}
	return string(raw)
}
