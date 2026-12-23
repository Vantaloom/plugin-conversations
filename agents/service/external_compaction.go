package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"

	"vantaloom.dev/sdk/go/acp"
)

const externalACPCompactSummaryPrompt = "Summarize our entire conversation history so far into a concise technical handoff (<context_compaction_summary>) under 350 words covering: (1) user goals & constraints, (2) files inspected or modified and exact changes made, (3) commands executed & verified results, and (4) remaining open tasks. Do NOT call any tools."

// compactExternalACPSessionViaRotation performs genuine LLM-summarized context compaction on external ACP servers
// (such as `agy acp`) that do not implement a native `session/compact` RPC:
//  1. Summarizes the current session history via `sess.peer` itself (preserving the agent's own auth, alias & proxy)
//     while suppressing intermediate token-spike capture and transient UI chunks.
//  2. Opens a fresh `session/new` on the SAME running `sess.peer` process (closing the bloated old `acpSessionID`),
//     re-applies `mode`/`model`/`effort`, and primes the fresh session with `<context_compaction_summary>`,
//     capturing the real reduced API-measured `postTokens` on the fresh session.
//
// The stop button cancels compactCtx; it only stops the summarizing step (the old session is untouched then). Once the
// summary is there the rotation completes, so the agent is never left on a fresh session without its context.
func (h *Handler) compactExternalACPSessionViaRotation(
	ctx context.Context,
	compactCtx context.Context,
	sess *managedACPSession,
	convID, roundID, modelID, modeID, effort string,
	preTokens uint64,
) (*connect.Response[acphostv1.CompactSessionResponse], error) {
	evID := fmt.Sprintf("cmp-%s-%d", sanitizePathToken(convID), time.Now().UnixMilli())
	started := time.Now()
	elapsedMs := func() uint64 { return uint64(time.Since(started).Milliseconds()) }
	h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "正在压缩上下文…", "", "running", 0, "")

	var summaryBuf strings.Builder
	sess.mu.Lock()
	oldSID := sess.acpSessionID
	newParams := sess.sessionNewParams
	sess.suppressUsageCapture = true
	sess.compactCaptureBuf = &summaryBuf
	sess.mu.Unlock()

	cleanupCapture := func() {
		sess.mu.Lock()
		sess.suppressUsageCapture = false
		sess.compactCaptureBuf = nil
		sess.mu.Unlock()
	}
	defer cleanupCapture()

	var sumRes acp.SessionPromptResult
	if err := sess.peer.Call(compactCtx, acp.MethodSessionPrompt, acp.SessionPromptParams{
		SessionID: oldSID,
		Prompt:    []acp.ContentBlock{acp.TextBlock(externalACPCompactSummaryPrompt)},
	}, &sumRes); err != nil {
		if stoppedByUser(ctx, compactCtx) {
			return h.compactionStopped(sess, convID, evID, preTokens), nil
		}
		h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文压缩失败", err.Error(), "failed", elapsedMs(), "")
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	sess.mu.Lock()
	summaryText := strings.TrimSpace(summaryBuf.String())
	sess.compactCaptureBuf = nil
	sess.mu.Unlock()
	if summaryText == "" {
		// Nothing to go on with: the agent keeps the session it has.
		err := errors.New("the agent returned no summary; its context is unchanged")
		h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文压缩失败", err.Error(), "failed", elapsedMs(), "")
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	var freshRes acp.SessionNewResult
	if err := sess.peer.Call(ctx, acp.MethodSessionNew, newParams, &freshRes); err != nil {
		h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文压缩失败", err.Error(), "failed", elapsedMs(), "")
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	freshSID := strings.TrimSpace(freshRes.SessionID)
	if freshSID == "" {
		err := errors.New("acp session/new returned empty sessionId during compaction")
		h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文压缩失败", err.Error(), "failed", elapsedMs(), "")
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	if oldSID != "" && oldSID != freshSID {
		closeCtx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		_ = sess.peer.Call(closeCtx, acp.MethodSessionClose, acp.SessionCloseParams{SessionID: oldSID}, nil)
		cancel()
	}

	sess.mu.Lock()
	sess.acpSessionID = freshSID
	sess.advertisedModes = extractAdvertisedModeIDs(freshRes.Modes)
	sess.configOptionIDs = extractConfigOptionIDs(freshRes.ConfigOptions)
	sess.configOptions = slices.Clone(freshRes.ConfigOptions)
	sess.configOptionsSeq++
	trimmedModels := bytes.TrimSpace(freshRes.Models)
	sess.hasLegacyModels = len(trimmedModels) > 0 && !bytes.Equal(trimmedModels, []byte("null"))
	sess.suppressUsageCapture = false
	sess.mu.Unlock()
	if sess.setACPSess != nil {
		sess.setACPSess(freshSID)
	}

	// Re-apply mode / model / effort on the fresh session before priming compacted context
	if reqMode := strings.TrimSpace(modeID); reqMode != "" && !sess.isV2 {
		if wireMode, skipWire := sess.resolveWireModeID(reqMode); !skipWire {
			_ = sess.peer.Call(ctx, acp.MethodSessionSetMode, acp.SessionSetModeParams{
				SessionID: freshSID,
				ModeID:    wireMode,
			}, nil)
		}
	}
	if mID := strings.TrimSpace(modelID); mID != "" && mID != "default" {
		if sess.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
			if idx := strings.Index(mID, "::"); idx >= 0 && idx+2 < len(mID) {
				mID = mID[idx+2:]
			}
		}
		useLegacy := len(sess.configOptionIDs) > 0 && !slices.Contains(sess.configOptionIDs, "model") && sess.hasLegacyModels
		if useLegacy {
			_ = sess.peer.Call(ctx, "session/set_model", map[string]any{"sessionId": freshSID, "modelId": mID}, nil)
		} else {
			var setRes json.RawMessage
			if err := sess.peer.Call(ctx, acp.MethodSessionSetConfig, acp.SessionSetConfigOptionParams{
				SessionID: freshSID, ConfigID: sess.modelConfigID(), Value: mID,
			}, &setRes); err != nil {
				if sess.hasLegacyModels {
					_ = sess.peer.Call(ctx, "session/set_model", map[string]any{"sessionId": freshSID, "modelId": mID}, nil)
				}
			} else {
				sess.adoptConfigOptions(configOptionsReply(setRes))
			}
		}
	}
	if eff := strings.TrimSpace(effort); eff != "" && eff != "default" {
		effCfg := "effort"
		if slices.Contains(sess.configOptionIDs, "reasoning_effort") {
			effCfg = "reasoning_effort"
		}
		// L87: an agent with its own thinking-effort option gets it there, and only a level it offers (model_efforts.go).
		if opts, _ := sess.latestConfigOptions(); acp.EffortConfigOption(opts) != nil {
			effCfg = sess.effortTarget(strings.TrimSpace(modelID), eff)
		}
		if effCfg != "" {
			_ = sess.peer.Call(ctx, acp.MethodSessionSetConfig, acp.SessionSetConfigOptionParams{
				SessionID: freshSID, ConfigID: effCfg, Value: eff,
			}, nil)
		}
	}

	handoffPrompt := "<context_compaction_summary>\n" + summaryText + "\n</context_compaction_summary>\n\n" +
		"The prior conversation context was compacted into the technical handoff summary above. Reply with ONLY the single word READY and do NOT call any tools."
	var primeRes acp.SessionPromptResult
	if pErr := sess.peer.Call(ctx, acp.MethodSessionPrompt, acp.SessionPromptParams{
		SessionID: freshSID,
		Prompt:    []acp.ContentBlock{acp.TextBlock(handoffPrompt)},
	}, &primeRes); pErr != nil {
		// The old session is closed and the new one knows nothing: the next turn starts over from the conversation.
		h.dropSession(convID)
		h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文压缩失败", pErr.Error(), "failed", elapsedMs(), "")
		return nil, connect.NewError(connect.CodeInternal, pErr)
	}
	if primeRes.Usage != nil {
		uTok := primeRes.Usage.TotalTokens
		if uTok == 0 {
			uTok = primeRes.Usage.InputTokens + primeRes.Usage.OutputTokens
		}
		if uTok > 0 {
			sess.recordMeasuredContextUsage(uTok, 0, nil)
		}
	}

	postTokens := sess.getLastContextUsed()
	detail := ""
	if preTokens > 0 && postTokens > 0 {
		detail = fmt.Sprintf("%d → %d tokens", preTokens, postTokens)
	}
	h.upsertCompactionEvent(convID, roundID, "", sess.runtimeID, evID, "上下文已压缩", detail, "done", elapsedMs(), compactionPayload(map[string]any{
		"trigger": "manual", "preTokens": preTokens, "postTokens": postTokens, "summary": summaryText,
	}))
	sess.clearInjectedTurnContext()

	sess.mu.Lock()
	winTok := sess.lastContextWindow
	sess.mu.Unlock()
	return connect.NewResponse(&acphostv1.CompactSessionResponse{
		ConversationId:      convID,
		Compacted:           true,
		PreTokens:           preTokens,
		PostTokens:          postTokens,
		ContextWindowTokens: winTok,
		SummaryMessage:      detail,
	}), nil
}
