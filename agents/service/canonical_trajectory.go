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

// loadCanonicalRounds reconstructs a lossless, vendor-neutral `CanonicalRound[]` trajectory directly
// from Vantaloom's single authoritative store (`ConversationsService`), reading externalized blobs from
// `blobs.pack` when needed. If `excludeRoundID` is non-empty, skips that round (e.g. the active prompt round).
func (h *Handler) loadCanonicalRounds(
	ctx context.Context,
	conversationID string,
	excludeRoundID string,
) (rounds []*acphostv1.CanonicalRound, title string, primaryCwd string, err error) {
	convID := strings.TrimSpace(conversationID)
	if convID == "" || h.convClient == nil {
		return nil, "", "", nil
	}
	targetNode := node.TargetNodeFrom(ctx)
	nodeTarget := &commonv1.NodeTarget{NodeId: targetNode}

	convRes, gErr := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         nodeTarget,
		ConversationId: convID,
	}))
	if gErr != nil {
		code := connect.CodeOf(gErr)
		if code != connect.CodeNotFound && code != connect.CodeUnimplemented {
			return nil, "", "", gErr
		}
	} else if convRes.Msg.GetConversation() != nil {
		title = convRes.Msg.GetConversation().GetTitle()
		if roots := convRes.Msg.GetConversation().GetWorkspaceRoots(); len(roots) > 0 {
			primaryCwd = roots[0]
		}
	}

	var summaries []*conversationsv1.RoundSummary
	cursor := ""
	for {
		lRes, lErr := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
			Target:         nodeTarget,
			ConversationId: convID,
			Page: &commonv1.PageRequest{
				Limit:  200,
				Cursor: cursor,
			},
		}))
		if lErr != nil {
			code := connect.CodeOf(lErr)
			if code == connect.CodeNotFound || code == connect.CodeUnimplemented {
				return nil, title, primaryCwd, nil
			}
			return nil, title, primaryCwd, lErr
		}
		summaries = append(summaries, lRes.Msg.GetRounds()...)
		if lRes.Msg.GetPageMeta() == nil || !lRes.Msg.GetPageMeta().GetHasMore() || lRes.Msg.GetPageMeta().GetNextCursor() == "" {
			break
		}
		cursor = lRes.Msg.GetPageMeta().GetNextCursor()
	}
	if len(summaries) == 0 {
		return nil, title, primaryCwd, nil
	}

	slices.SortFunc(summaries, func(a, b *conversationsv1.RoundSummary) int {
		return cmp.Compare(a.GetRoundIndex(), b.GetRoundIndex())
	})

	for _, rs := range summaries {
		rid := rs.GetRoundId()
		if rid == "" || (excludeRoundID != "" && rid == excludeRoundID) {
			continue
		}

		byID := make(map[string]*conversationsv1.ConversationEventItem)
		if rs.GetLeadEvent() != nil && rs.GetLeadEvent().GetId() != "" {
			byID[rs.GetLeadEvent().GetId()] = rs.GetLeadEvent()
		}
		for _, inl := range rs.GetInlineEvents() {
			if inl != nil && inl.GetId() != "" {
				byID[inl.GetId()] = inl
			}
		}
		if rs.GetMidEventCount() > 0 || len(rs.GetInlineEvents()) == 0 {
			evCursor := ""
			for {
				eRes, eErr := h.convClient.GetRoundEvents(ctx, connect.NewRequest(&conversationsv1.GetRoundEventsRequest{
					Target:         nodeTarget,
					ConversationId: convID,
					RoundId:        rid,
					Page:           &commonv1.PageRequest{Limit: 500, Cursor: evCursor},
				}))
				if eErr != nil {
					if connect.CodeOf(eErr) == connect.CodeUnimplemented {
						break
					}
					return nil, title, primaryCwd, eErr
				}
				for _, ev := range eRes.Msg.GetEvents() {
					if ev != nil && ev.GetId() != "" {
						byID[ev.GetId()] = ev
					}
				}
				if eRes.Msg.GetPageMeta() == nil || !eRes.Msg.GetPageMeta().GetHasMore() || eRes.Msg.GetPageMeta().GetNextCursor() == "" {
					break
				}
				evCursor = eRes.Msg.GetPageMeta().GetNextCursor()
			}
		}
		if rs.GetFinalReply() != nil && rs.GetFinalReply().GetId() != "" {
			byID[rs.GetFinalReply().GetId()] = rs.GetFinalReply()
		}

		events := make([]*conversationsv1.ConversationEventItem, 0, len(byID))
		for _, ev := range byID {
			events = append(events, ev)
		}
		slices.SortFunc(events, func(a, b *conversationsv1.ConversationEventItem) int {
			return cmp.Compare(a.GetSeq(), b.GetSeq())
		})

		var items []*acphostv1.CanonicalTurnItem
		var leadUser *acphostv1.CanonicalTurnItem
		hasErrorEvent := rs.GetHasError()
		hasModelProgress := false
		sourceRuntime := ""
		sourceTrack := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED

		for _, ev := range events {
			if sourceRuntime == "" && strings.TrimSpace(ev.GetModelLabel()) != "" {
				sourceRuntime = strings.TrimSpace(ev.GetModelLabel())
			}
			switch ev.GetKind() {
			case "user", "nudge":
				txt, bErr := h.resolveEventFullText(ctx, convID, ev, true)
				if bErr != nil {
					return nil, title, primaryCwd, bErr
				}
				// The agent got the message's attachments listed after it (prompt_attachments.go); so does a rebuilt context.
				txt += storedAttachmentLines(ev.GetAttachments())
				imgArgsJSON := encodeUserImageAttachmentsJSON(ev.GetAttachments())
				if strings.TrimSpace(txt) != "" || imgArgsJSON != "" {
					item := &acphostv1.CanonicalTurnItem{
						Kind:          "user",
						Text:          txt,
						ArgumentsJson: imgArgsJSON,
					}
					if leadUser == nil {
						leadUser = item
					}
					items = append(items, item)
				}

			case "system-note":
				// A notice the inbox handed over (background command result, plugin wake): the agent read it, so a
				// rebuilt context has it too, worded as the agent got it (inbox.go formatNotice).
				label, isNotice := noticeLabel(ev)
				if !isNotice {
					continue
				}
				txt, bErr := h.resolveEventDetailText(ctx, convID, ev)
				if bErr != nil {
					return nil, title, primaryCwd, bErr
				}
				if strings.TrimSpace(txt) == "" {
					continue
				}
				item := &acphostv1.CanonicalTurnItem{Kind: "user", Text: formatNoticeText(label, txt)}
				if leadUser == nil {
					leadUser = item
				}
				items = append(items, item)

			case "compression":
				// The agent folded everything up to here into a summary: start over from it (compaction_relay.go).
				if summary, trigger, ok := compactionCut(ev); ok {
					hasModelProgress = true
					rounds = rounds[:0]
					items = compactedRoundItems(summary, trigger, leadUser)
				}

			case "thought":
				txt, bErr := h.resolveEventDetailText(ctx, convID, ev)
				if bErr != nil {
					return nil, title, primaryCwd, bErr
				}
				thoughtMetaJSON := strings.TrimSpace(ev.GetPayloadJson())
				if strings.TrimSpace(txt) != "" || thoughtMetaJSON != "" {
					hasModelProgress = true
					items = append(items, &acphostv1.CanonicalTurnItem{
						Kind:          "thought",
						Text:          txt,
						ArgumentsJson: thoughtMetaJSON,
					})
				}

			case "error", "permission":
				if ev.GetKind() == "error" {
					hasErrorEvent = true
				}

			case "assistant", "done":
				txt, bErr := h.resolveEventFullText(ctx, convID, ev, true)
				if bErr != nil {
					return nil, title, primaryCwd, bErr
				}
				if strings.TrimSpace(txt) != "" {
					hasModelProgress = true
					items = append(items, &acphostv1.CanonicalTurnItem{
						Kind: "assistant",
						Text: txt,
					})
				}

			default:
				if !isAssimilatedToolFlowEvent(ev) {
					continue
				}
				callID, toolName, acpKind, trackStr := parseStoredToolMeta(ev)
				if sourceTrack == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_UNSPECIFIED {
					sourceTrack = parseTrackModeString(trackStr)
				}
				if ev.GetKind() == "plan" && toolName == "" {
					txt, bErr := h.resolveEventDetailText(ctx, convID, ev)
					if bErr != nil {
						return nil, title, primaryCwd, bErr
					}
					if strings.TrimSpace(txt) != "" {
						hasModelProgress = true
						items = append(items, &acphostv1.CanonicalTurnItem{
							Kind: "thought",
							Text: txt,
						})
					}
					continue
				}
				argsJSON, inErr := h.resolveEventRawInputJSON(ctx, convID, ev)
				if inErr != nil {
					return nil, title, primaryCwd, inErr
				}
				outText, outErr := h.resolveEventRawOutputText(ctx, convID, ev)
				if outErr != nil {
					return nil, title, primaryCwd, outErr
				}
				// A call the user's stop cut did not finish: the agent reads it as interrupted (an error result, the
				// way Claude Code records it), while the workbench shows it as stopped, not failed.
				stopped := ev.GetToolPhase() == toolPhaseStopped
				if stopped && strings.TrimSpace(outText) == "" {
					outText = "[Request interrupted by user for tool use]"
				}
				hasModelProgress = true
				items = append(items, &acphostv1.CanonicalTurnItem{
					Kind:          "tool",
					CallId:        callID,
					ToolName:      toolName,
					AcpKind:       acpKind,
					ArgumentsJson: argsJSON,
					OutputText:    outText,
					IsError:       ev.GetStatus() == "failed" || stopped,
					DurationMs:    ev.GetDurationMs(),
				})
			}
		}

		// L94: A dead failed round ([user, error] with zero thoughts, tools, compression, or assistant output)
		// never completed a turn; replaying its unanswered user prompt poisons PriorRounds on rebuild.
		if hasErrorEvent && !hasModelProgress {
			continue
		}

		if len(items) > 0 {
			rounds = append(rounds, &acphostv1.CanonicalRound{
				RoundId:         rid,
				StartedAtUnixMs: rs.GetStartedAtUnixMs(),
				EndedAtUnixMs:   rs.GetEndedAtUnixMs(),
				SourceRuntimeId: sourceRuntime,
				SourceTrackMode: sourceTrack,
				Items:           items,
			})
		}
	}

	return rounds, title, primaryCwd, nil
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
