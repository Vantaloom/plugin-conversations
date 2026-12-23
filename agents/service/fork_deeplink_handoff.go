package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

// maxDeepLinkHandoffBytes is the hard UTF-8 byte ceiling (< 2 KiB) for the Turn-1 fork handoff envelope.
const maxDeepLinkHandoffBytes = 2000

type parsedForkHandoffSpec struct {
	SourceConversationID string `json:"sourceConversationId"`
	SourceNodeID         string `json:"sourceNodeId"`
	SourceRuntime        string `json:"sourceRuntime"`
	SourceRuntimeName    string `json:"sourceRuntimeName"`
	SourceTrackMode      string `json:"sourceTrackMode"`
	HandoffDepth         string `json:"handoffDepth"`
	ForkedRoundCount     uint32 `json:"forkedRoundCount"`
	ForkedLastRoundID    string `json:"forkedLastRoundId"`
	RetainContext        bool   `json:"retainContext"`
}

func parseForkHandoffSpec(raw string) (parsedForkHandoffSpec, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedForkHandoffSpec{}, false
	}
	var spec parsedForkHandoffSpec
	if json.Unmarshal([]byte(trimmed), &spec) != nil || strings.TrimSpace(spec.SourceConversationID) == "" {
		return parsedForkHandoffSpec{}, false
	}
	return spec, true
}

// resolveLaunchHistory is what a cold-starting session knows of the conversation: the rounds since its latest
// compaction as they were (`PriorRounds`); for a conversation too long for that, its recent part
// (long_conversation_handoff.go); for a fork handed to another agent, a deterministic `< 2 KB` deep-link envelope
// (`deeplinkHandoff`) pointing to `vantaloom_session_events`, plus the rounds this agent itself already ran.
func (h *Handler) resolveLaunchHistory(
	ctx context.Context,
	convID string,
	excludeRoundID string,
	baseRtID string,
	requestedTrack acphostv1.AgentTrackMode,
) (priorRounds []*acphostv1.CanonicalRound, deeplinkHandoff string, err error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || h.convClient == nil {
		return nil, "", nil
	}

	convRes, gErr := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
	}))
	if gErr != nil {
		code := connect.CodeOf(gErr)
		if code == connect.CodeNotFound || code == connect.CodeUnimplemented {
			return nil, "", nil
		}
		return nil, "", gErr
	}
	conv := convRes.Msg.GetConversation()
	if conv == nil {
		return nil, "", nil
	}

	link := historyLink{convID: convID, selfNodeID: h.env.EffectiveNodeID(), depth: "standard"}
	spec, isFork := parseForkHandoffSpec(conv.GetForkSpecJson())
	useDeepLink := false
	if isFork && spec.RetainContext {
		if d := strings.ToLower(strings.TrimSpace(spec.HandoffDepth)); d == "link_only" || d == "standard" || d == "deep" {
			link.depth = d
		}
		srcBase := ""
		if strings.TrimSpace(spec.SourceRuntime) != "" {
			srcBase = h.resolveBaseRuntimeID(spec.SourceRuntime)
		}
		crossAgent := srcBase != "" && !strings.EqualFold(srcBase, baseRtID)
		srcTrack := parseTrackModeString(spec.SourceTrackMode)
		crossTrack := srcTrack != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED &&
			requestedTrack != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED &&
			srcTrack != requestedTrack
		explicitDepth := strings.TrimSpace(spec.HandoffDepth) != ""
		crossMachine := strings.TrimSpace(spec.SourceNodeID) != "" && !node.IsLocal(spec.SourceNodeID, h.env.EffectiveNodeID())
		useDeepLink = crossAgent || crossTrack || crossMachine || explicitDepth
	}

	scope := replayScope{excludeRound: excludeRoundID, maxRounds: maxReplayRounds, maxBytes: maxReplayBytes}
	if !useDeepLink {
		rep, err := h.replayConversation(ctx, convID, scope)
		if err != nil {
			return nil, "", err
		}
		note, err := h.contextCarryoverRound(ctx, convID, baseRtID, requestedTrack)
		if err != nil {
			return nil, "", err
		}
		if rep.leftOut {
			link.carryover = carryoverLineOf(note)
			return h.longConversationHistory(ctx, link, rep)
		}
		if len(rep.rounds) > 0 && note != nil {
			rep.rounds = append(rep.rounds, note)
		}
		return rep.rounds, "", nil
	}

	totalPriorRounds, err := h.countPriorRounds(ctx, convID, excludeRoundID)
	if err != nil || totalPriorRounds == 0 {
		return nil, "", err
	}
	link.rounds = totalPriorRounds
	if spec.ForkedRoundCount > 0 && spec.ForkedRoundCount < totalPriorRounds {
		link.rounds = spec.ForkedRoundCount
	}
	note, err := h.contextCarryoverRound(ctx, convID, baseRtID, requestedTrack)
	if err != nil {
		return nil, "", err
	}
	link.carryover = carryoverLineOf(note)

	// The rounds after the fork are this agent's own: it gets them back like any other conversation's. A compaction
	// among them already folded the fork's history into its summary, so the envelope has nothing to add.
	if link.rounds < totalPriorRounds {
		scope.fromIndex = link.rounds
		rep, err := h.replayConversation(ctx, convID, scope)
		if err != nil {
			return nil, "", err
		}
		if rep.compacted {
			return rep.rounds, "", nil
		}
		if rep.leftOut {
			return h.longConversationHistory(ctx, link, rep)
		}
		priorRounds = rep.rounds
	}

	link.fork = true
	link.sourceAgent = cmp.Or(strings.TrimSpace(spec.SourceRuntimeName), strings.TrimSpace(spec.SourceRuntime))
	if link.toc, err = h.roundsBefore(ctx, convID, link.rounds, excludeRoundID); err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(spec.SourceNodeID) != "" && !node.IsLocal(spec.SourceNodeID, link.selfNodeID) {
		link.sourceNodeID = node.NormalizeID(spec.SourceNodeID)
		if strings.TrimSpace(spec.SourceConversationID) != "" {
			link.convID = strings.TrimSpace(spec.SourceConversationID)
		}
	}
	return priorRounds, link.render(), nil
}

// countPriorRounds is how many rounds the conversation has before the one about to be prompted.
func (h *Handler) countPriorRounds(ctx context.Context, convID, excludeRoundID string) (uint32, error) {
	count := uint32(0)
	err := h.eachRoundBackward(ctx, convID, func(rs *conversationsv1.RoundSummary) (bool, error) {
		if rs.GetRoundId() == "" || (excludeRoundID != "" && rs.GetRoundId() == excludeRoundID) {
			return true, nil
		}
		count = rs.GetRoundIndex() + 1
		return false, nil
	})
	return count, err
}

// roundsBefore is the last few rounds in front of index, oldest first, for a table of contents.
func (h *Handler) roundsBefore(ctx context.Context, convID string, index uint32, excludeRoundID string) ([]*conversationsv1.RoundSummary, error) {
	const tocRounds = 4
	res, err := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
		Page:           &commonv1.PageRequest{Limit: tocRounds + 1, Cursor: strconv.FormatUint(uint64(index), 10)},
	}))
	if err != nil {
		return nil, err
	}
	toc := slices.DeleteFunc(slices.Clone(res.Msg.GetRounds()), func(rs *conversationsv1.RoundSummary) bool {
		return rs == nil || rs.GetRoundId() == "" || rs.GetRoundIndex() >= index || (excludeRoundID != "" && rs.GetRoundId() == excludeRoundID)
	})
	slices.SortFunc(toc, func(a, b *conversationsv1.RoundSummary) int {
		return cmp.Compare(a.GetRoundIndex(), b.GetRoundIndex())
	})
	return toc[max(0, len(toc)-tocRounds):], nil
}

func carryoverLineOf(note *acphostv1.CanonicalRound) string {
	if len(note.GetItems()) == 0 {
		return ""
	}
	return compactCarryoverPaths(note.GetItems()[0].GetText())
}

func compactCarryoverPaths(carryoverBlock string) string {
	var paths []string
	for _, line := range strings.Split(carryoverBlock, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") {
			paths = append(paths, strings.TrimPrefix(trimmed, "- "))
			if len(paths) >= 4 {
				break
			}
		}
	}
	if len(paths) == 0 {
		return ""
	}
	return "Source agent instruction/memory files (read if needed): " + clipUTF8Bytes(strings.Join(paths, "; "), 240)
}

// historyLink is the deep-link envelope: which rounds the agent does not have in its context, and how to read them.
type historyLink struct {
	convID       string
	selfNodeID   string
	sourceNodeID string // the machine convID is on, when that is another one
	rounds       uint32 // rounds #1–#rounds
	fork         bool   // they are another agent's, from before the fork
	sourceAgent  string
	depth        string
	toc          []*conversationsv1.RoundSummary
	summarized   bool // the context starts from a compaction summary (long_conversation_handoff.go)
	carryover    string
}

func (l historyLink) render() string {
	const closeTag = "\n</vantaloom_fork_handoff>"
	var b strings.Builder
	b.WriteString("<vantaloom_fork_handoff>\n")
	deepLink := formatSessionDeepLink(l.sourceNodeID, l.convID, "", l.selfNodeID)
	machinePrefix := ""
	if strings.TrimSpace(l.sourceNodeID) != "" && !node.IsLocal(l.sourceNodeID, l.selfNodeID) {
		machinePrefix = fmt.Sprintf(`"machine":%q,`, node.NormalizeID(l.sourceNodeID))
	}
	if l.fork {
		fromWho := cmp.Or(l.sourceAgent, "the previous agent")
		fmt.Fprintf(&b, "Pre-fork history: %s (session_id=%q, authentic pre-fork rounds #1–#%d from %s).\n", deepLink, l.convID, l.rounds, fromWho)
		b.WriteString("The canvas keeps those rounds visible to your user; your context starts clean without raw transcript stuffing.\n")
	} else {
		fmt.Fprintf(&b, "Earlier session history: %s (session_id=%q, rounds #1–#%d).\n", deepLink, l.convID, l.rounds)
		held := "the most recent rounds"
		if l.summarized {
			held = "the summary of your last context compaction and the most recent rounds"
		}
		b.WriteString("This session was restarted and is too long to be given back whole. Your context holds " + held + "; carry on from there. Your user still sees everything.\n")
	}

	sampleRoundID := "<round_id>"
	if len(l.toc) > 0 && l.toc[len(l.toc)-1].GetRoundId() != "" {
		sampleRoundID = l.toc[len(l.toc)-1].GetRoundId()
	}

	if l.depth != "link_only" && len(l.toc) > 0 {
		if l.fork {
			b.WriteString("Recent rounds TOC:\n")
		} else {
			b.WriteString("The last rounds you do not have:\n")
		}
		for _, r := range l.toc {
			uTxt := clipOneLineRunes(firstSummaryText(r.GetLeadEvent()), 28)
			aTxt := clipOneLineRunes(firstSummaryText(r.GetFinalReply()), 32)
			errTag := ""
			if r.GetHasError() {
				errTag = ",error"
			}
			fmt.Fprintf(&b, "- #%d (round_id=%s): user=%q -> reply=%q [tools=%d%s]\n",
				r.GetRoundIndex()+1, r.GetRoundId(), uTxt, aTxt, r.GetToolCount(), errTag)
		}
	}

	switch {
	case !l.fork:
		b.WriteString("Read them only when something you need is not in your context.\n")
	case l.depth == "link_only":
		b.WriteString("Reading depth (link_only): Do NOT pre-read earlier rounds unless the user's message refers to prior context you must verify.\n")
	case l.depth == "deep":
		b.WriteString("Reading depth (deep): Before acting, call `vantaloom_session_events` to review the round overview TOC, search all user instructions (`kinds:[\"user\"]`) and errors (`kinds:[\"error\"]`), and inspect key rounds in full.\n")
	default:
		b.WriteString("Reading depth (standard): Before acting, call `vantaloom_session_events` to inspect the latest 1–2 relevant rounds (or search specific decisions/errors) to confirm context, drilling into older rounds or tool outputs by `event_id` only as needed.\n")
	}

	fmt.Fprintf(&b, "How to read (`vantaloom_session_events`):\n"+
		"1. TOC: `{%s\"session_id\":%q,\"action\":\"overview\",\"tail_rounds\":20}`\n"+
		"2. Round: `{%s\"session_id\":%q,\"action\":\"round\",\"round_id\":%q}` (or `\"from_round\":1,\"to_round\":3`)\n"+
		"3. Tool output / search: `{%s\"session_id\":%q,\"action\":\"event\",\"event_id\":\"<id>\"}` | `{%s\"session_id\":%q,\"action\":\"search\",\"kinds\":[\"user\"]}`",
		machinePrefix, l.convID, machinePrefix, l.convID, sampleRoundID, machinePrefix, l.convID, machinePrefix, l.convID)

	if l.carryover != "" {
		rem := maxDeepLinkHandoffBytes - len(closeTag) - b.Len() - 1
		if rem > 64 {
			b.WriteString("\n" + clipUTF8Bytes(l.carryover, rem))
		}
	}

	body := b.String()
	maxBody := maxDeepLinkHandoffBytes - len(closeTag)
	if len(body) > maxBody {
		body = clipUTF8Bytes(body, maxBody)
	}
	return body + closeTag
}

func firstSummaryText(ev *conversationsv1.ConversationEventItem) string {
	if ev == nil {
		return ""
	}
	if t := strings.TrimSpace(ev.GetTitle()); t != "" {
		return t
	}
	return strings.TrimSpace(ev.GetDetail())
}

func clipOneLineRunes(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(s), " ")
	r := []rune(clean)
	if len(r) <= maxRunes {
		return clean
	}
	return string(r[:maxRunes]) + "…"
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := max(0, maxBytes-len("…"))
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
