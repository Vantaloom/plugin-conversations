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

const (
	// maxDeepLinkHandoffBytes is the hard UTF-8 byte ceiling (< 2 KiB) for the Turn-1 fork handoff envelope.
	maxDeepLinkHandoffBytes = 2000
	// autoDeepLinkRoundThreshold / autoDeepLinkVolumeThreshold switch extremely large conversations
	// to deep-link handoff so Turn 1 never overflows the context window, while preserving normal lossless rollback.
	autoDeepLinkRoundThreshold  = 200
	autoDeepLinkVolumeThreshold = 4 * 1024 * 1024
)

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

// resolveLaunchHistory decides whether a cold-starting session receives raw `PriorRounds` (small same-agent relay)
// or a deterministic `< 2 KB` deep-link handoff envelope (`deeplinkHandoff`) pointing to `vantaloom_session_events`
// (plus any post-fork rounds the target agent itself already ran).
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

	spec, isFork := parseForkHandoffSpec(conv.GetForkSpecJson())
	useDeepLink := false
	depth := "standard"

	if isFork && spec.RetainContext {
		if d := strings.ToLower(strings.TrimSpace(spec.HandoffDepth)); d == "link_only" || d == "standard" || d == "deep" {
			depth = d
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
		overBudget := conv.GetRoundCount() > autoDeepLinkRoundThreshold || conv.GetTotalVolume() > autoDeepLinkVolumeThreshold
		useDeepLink = crossAgent || crossTrack || crossMachine || explicitDepth || overBudget
	} else if conv.GetRoundCount() > autoDeepLinkRoundThreshold || conv.GetTotalVolume() > autoDeepLinkVolumeThreshold {
		useDeepLink = true
	}

	if !useDeepLink {
		priorRounds, _, _, err = h.loadCanonicalRounds(ctx, convID, excludeRoundID)
		if err != nil {
			return nil, "", err
		}
		if len(priorRounds) > 0 {
			note, cErr := h.contextCarryoverRound(ctx, convID, baseRtID, requestedTrack)
			if cErr != nil {
				return nil, "", cErr
			}
			if note != nil {
				priorRounds = append(priorRounds, note)
			}
		}
		return priorRounds, "", nil
	}

	// Fetch a lightweight tail page of RoundSummary entries (O(1), reads rounds.idx without hydrating blobs).
	tailRes, lErr := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: convID,
		Page:           &commonv1.PageRequest{Limit: 10},
	}))
	if lErr != nil {
		code := connect.CodeOf(lErr)
		if code == connect.CodeNotFound || code == connect.CodeUnimplemented {
			return nil, "", nil
		}
		return nil, "", lErr
	}
	tail := slices.DeleteFunc(slices.Clone(tailRes.Msg.GetRounds()), func(rs *conversationsv1.RoundSummary) bool {
		return rs == nil || rs.GetRoundId() == "" || (excludeRoundID != "" && rs.GetRoundId() == excludeRoundID)
	})
	if len(tail) == 0 && !tailRes.Msg.GetPageMeta().GetHasEarlier() {
		return nil, "", nil
	}
	slices.SortFunc(tail, func(a, b *conversationsv1.RoundSummary) int {
		return cmp.Compare(a.GetRoundIndex(), b.GetRoundIndex())
	})

	totalPriorRounds := uint32(0)
	if len(tail) > 0 {
		totalPriorRounds = tail[len(tail)-1].GetRoundIndex() + 1
	} else if conv.GetRoundCount() > 0 {
		totalPriorRounds = conv.GetRoundCount() - 1
	}
	if totalPriorRounds == 0 {
		return nil, "", nil
	}

	handoffRounds := totalPriorRounds
	if isFork && spec.ForkedRoundCount > 0 && spec.ForkedRoundCount < totalPriorRounds {
		handoffRounds = spec.ForkedRoundCount
	}

	// Fetch the up to 4 summaries ending right at handoffRounds for the compact TOC.
	tocSummaries := tail
	if handoffRounds < totalPriorRounds {
		tocRes, tErr := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: convID,
			Page:           &commonv1.PageRequest{Limit: 4, Cursor: strconv.FormatUint(uint64(handoffRounds), 10)},
		}))
		if tErr == nil {
			tocSummaries = slices.DeleteFunc(slices.Clone(tocRes.Msg.GetRounds()), func(rs *conversationsv1.RoundSummary) bool {
				return rs == nil || rs.GetRoundIndex() >= handoffRounds
			})
			slices.SortFunc(tocSummaries, func(a, b *conversationsv1.RoundSummary) int {
				return cmp.Compare(a.GetRoundIndex(), b.GetRoundIndex())
			})
			if len(tocSummaries) > 4 {
				tocSummaries = tocSummaries[len(tocSummaries)-4:]
			}
		} else {
			tocSummaries = nil
		}
	} else if len(tocSummaries) > 4 {
		tocSummaries = tocSummaries[len(tocSummaries)-4:]
	}

	// If the target agent already ran post-fork rounds (#handoffRounds+1 .. #totalPriorRounds) and later restarted,
	// load only those post-fork rounds into PriorRounds.
	if totalPriorRounds > handoffRounds {
		allRounds, _, _, loadErr := h.loadCanonicalRounds(ctx, convID, excludeRoundID)
		if loadErr != nil {
			return nil, "", loadErr
		}
		// If a post-fork compaction already folded history into a summary, len(allRounds) was reset to the summary:
		// in that case the compaction summary already covers the session, so no extra pre-fork envelope is needed.
		if uint32(len(allRounds)) < totalPriorRounds {
			return allRounds, "", nil
		}
		if int(handoffRounds) < len(allRounds) {
			priorRounds = allRounds[handoffRounds:]
		}
	}

	var carryoverLine string
	if isFork {
		if note, cErr := h.contextCarryoverRound(ctx, convID, baseRtID, requestedTrack); cErr != nil {
			return nil, "", cErr
		} else if note != nil && len(note.GetItems()) > 0 {
			carryoverLine = compactCarryoverPaths(note.GetItems()[0].GetText())
		}
	}

	sourceLabel := ""
	targetConvID := convID
	sourceNodeID := ""
	if isFork {
		sourceLabel = cmp.Or(strings.TrimSpace(spec.SourceRuntimeName), strings.TrimSpace(spec.SourceRuntime))
		if strings.TrimSpace(spec.SourceNodeID) != "" && !node.IsLocal(spec.SourceNodeID, h.env.EffectiveNodeID()) {
			sourceNodeID = node.NormalizeID(spec.SourceNodeID)
			if strings.TrimSpace(spec.SourceConversationID) != "" {
				targetConvID = strings.TrimSpace(spec.SourceConversationID)
			}
		}
	}
	envelope := renderDeepLinkHandoffEnvelopeOnNode(sourceNodeID, targetConvID, h.env.EffectiveNodeID(), handoffRounds, isFork, sourceLabel, depth, tocSummaries, carryoverLine)
	return priorRounds, envelope, nil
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

func renderDeepLinkHandoffEnvelope(
	convID string,
	handoffRounds uint32,
	isFork bool,
	sourceAgent string,
	depth string,
	toc []*conversationsv1.RoundSummary,
	carryoverLine string,
) string {
	return renderDeepLinkHandoffEnvelopeOnNode("", convID, node.LocalID, handoffRounds, isFork, sourceAgent, depth, toc, carryoverLine)
}

func renderDeepLinkHandoffEnvelopeOnNode(
	sourceNodeID string,
	convID string,
	selfNodeID string,
	handoffRounds uint32,
	isFork bool,
	sourceAgent string,
	depth string,
	toc []*conversationsv1.RoundSummary,
	carryoverLine string,
) string {
	const closeTag = "\n</vantaloom_fork_handoff>"
	var b strings.Builder
	b.WriteString("<vantaloom_fork_handoff>\n")
	deepLink := formatSessionDeepLink(sourceNodeID, convID, "", selfNodeID)
	machinePrefix := ""
	if strings.TrimSpace(sourceNodeID) != "" && !node.IsLocal(sourceNodeID, selfNodeID) {
		machinePrefix = fmt.Sprintf(`"machine":%q,`, node.NormalizeID(sourceNodeID))
	}
	if isFork {
		fromWho := cmp.Or(strings.TrimSpace(sourceAgent), "the previous agent")
		fmt.Fprintf(&b, "Pre-fork history: %s (session_id=%q, authentic pre-fork rounds #1–#%d from %s).\n", deepLink, convID, handoffRounds, fromWho)
	} else {
		fmt.Fprintf(&b, "Earlier session history: %s (session_id=%q, rounds #1–#%d).\n", deepLink, convID, handoffRounds)
	}
	b.WriteString("The canvas keeps those rounds visible to your user; your context starts clean without raw transcript stuffing.\n")

	sampleRoundID := "<round_id>"
	if len(toc) > 0 && toc[len(toc)-1].GetRoundId() != "" {
		sampleRoundID = toc[len(toc)-1].GetRoundId()
	}

	if depth != "link_only" && len(toc) > 0 {
		b.WriteString("Recent rounds TOC:\n")
		for _, r := range toc {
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

	switch depth {
	case "link_only":
		b.WriteString("Reading depth (link_only): Do NOT pre-read earlier rounds unless the user's message refers to prior context you must verify.\n")
	case "deep":
		b.WriteString("Reading depth (deep): Before acting, call `vantaloom_session_events` to review the round overview TOC, search all user instructions (`kinds:[\"user\"]`) and errors (`kinds:[\"error\"]`), and inspect key rounds in full.\n")
	default:
		b.WriteString("Reading depth (standard): Before acting, call `vantaloom_session_events` to inspect the latest 1–2 relevant rounds (or search specific decisions/errors) to confirm context, drilling into older rounds or tool outputs by `event_id` only as needed.\n")
	}

	fmt.Fprintf(&b, "How to read (`vantaloom_session_events`):\n"+
		"1. TOC: `{%s\"session_id\":%q,\"action\":\"overview\",\"tail_rounds\":20}`\n"+
		"2. Round: `{%s\"session_id\":%q,\"action\":\"round\",\"round_id\":%q}` (or `\"from_round\":1,\"to_round\":3`)\n"+
		"3. Tool output / search: `{%s\"session_id\":%q,\"action\":\"event\",\"event_id\":\"<id>\"}` | `{%s\"session_id\":%q,\"action\":\"search\",\"kinds\":[\"user\"]}`",
		machinePrefix, convID, machinePrefix, convID, sampleRoundID, machinePrefix, convID, machinePrefix, convID)

	if carryoverLine != "" {
		rem := maxDeepLinkHandoffBytes - len(closeTag) - b.Len() - 1
		if rem > 64 {
			b.WriteString("\n" + clipUTF8Bytes(carryoverLine, rem))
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
