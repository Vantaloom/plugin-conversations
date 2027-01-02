package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

func (s *managedACPSession) finalizeTurn(expectedSeq uint64, turnErr error) {
	finalizeStarted := time.Now()
	var discardFlushedReplyID string
	// An agent that reports errors as replies (its launch plan declares the marker, e.g. Antigravity's "⚠ "): a reply
	// that is only the marker and a message is the turn's error; one that ends so is a broken stream.
	if marker := s.errorReplyMarker; turnErr == nil && marker != "" {
		s.mu.Lock()
		if ts := s.activeTurn; ts != nil && ts.seq == expectedSeq && ts.replyIsError {
			rawReply := ts.replyBuf.String()
			trimmed := strings.TrimSpace(rawReply)
			if ts.thoughtBuf.Len() == 0 && !ts.thoughtFlushed && strings.HasPrefix(trimmed, marker) {
				errBody := strings.TrimSpace(strings.TrimPrefix(trimmed, marker))
				if errBody != "" {
					turnErr = errors.New(errBody)
					if ts.replyFlushed && ts.replyEventID != "" {
						discardFlushedReplyID = ts.replyEventID
					}
					ts.replyEventID = ""
					ts.replyBuf.Reset()
					ts.replyDirty = false
					ts.replyFlushed = false
				}
			} else if idx := strings.LastIndex(rawReply, "\n"+marker); idx >= 0 {
				errBody := strings.TrimSpace(rawReply[idx+len("\n"+marker):])
				if errBody != "" {
					turnErr = errors.New("stream_interrupted: " + errBody)
					prefix := strings.TrimRight(rawReply[:idx], "\r\n")
					ts.replyBuf.Reset()
					if prefix != "" {
						ts.replyBuf.WriteString(prefix)
						ts.replyDirty = true
					} else {
						if ts.replyFlushed && ts.replyEventID != "" {
							discardFlushedReplyID = ts.replyEventID
						}
						ts.replyEventID = ""
						ts.replyDirty = false
						ts.replyFlushed = false
					}
				}
			}
		}
		s.mu.Unlock()
	}
	if discardFlushedReplyID != "" {
		s.host.removeConvEvent(s.conversationID, discardFlushedReplyID)
	}

	s.flushStreamingBuffers(expectedSeq, true)

	// A stop by the user (not a crash, not an error) — decides how tool calls left open end (W-09 below).
	var rpcErr *acp.RPCError
	isCancelled := errors.Is(turnErr, context.Canceled) || (errors.As(turnErr, &rpcErr) && rpcErr.Code == acp.CodeRequestCancelled)

	s.mu.Lock()
	ts := s.activeTurn
	var dangling []*trackedToolEvent
	var roundID, runID string
	var turnDurationMs uint64
	wasCurrentTurn := ts != nil && ts.seq == expectedSeq
	var orphanApprovals []*pendingApproval
	if wasCurrentTurn {
		roundID = ts.roundID
		runID = ts.runID
		if !ts.startedAt.IsZero() {
			turnDurationMs = uint64(time.Since(ts.startedAt).Milliseconds())
		}
		s.lastTurnReply = turnReply{roundID: ts.roundID, text: strings.TrimSpace(ts.lastReply)}
		for id, tc := range ts.openTools {
			if tc.status == "running" || tc.status == "pending" {
				tc.stoppedByUser = isCancelled
				dangling = append(dangling, tc)
				s.rememberClosedTool(id, tc)
			}
		}
		s.activeTurn = nil
		s.pendingPhases = nil
		for id, ap := range s.approvals {
			orphanApprovals = append(orphanApprovals, ap)
			delete(s.approvals, id)
		}
	}
	stderrSnap := s.turnStderrLocked()
	s.mu.Unlock()

	if !wasCurrentTurn {
		return
	}
	s.host.cancelTurnElicitations(s, ts)
	defer s.logTurnTiming(ts, "finalize_returned", finalizeStarted)
	s.host.timings.record("conversation=%s round=%s turn=%d stage=final_flush_returned finalize_start_ms=%d elapsed_ms=%d cancelled=%t failed=%t",
		timingID(s.conversationID), timingID(roundID), ts.seq, finalizeStarted.UnixMilli(), time.Since(finalizeStarted).Milliseconds(), isCancelled, turnErr != nil)
	snapshotStarted := time.Now()
	s.finishFileSnapshot(ts)
	s.logTurnTiming(ts, "snapshot_finished", snapshotStarted)
	mirrorsStarted := time.Now()
	s.finishSubagentMirrors()
	s.logTurnTiming(ts, "mirrors_finished", mirrorsStarted)

	// W-09: close the tool calls the turn left open. Cut by the user's stop they end as stopped — nothing failed
	// (Claude Code shows them as interrupted); cut by a crash or an error they end as failed.
	failedStatus := "failed"
	for _, tc := range dangling {
		s.host.patchConvEvent(closeDanglingTool(s.conversationID, tc))
	}
	for _, ap := range orphanApprovals {
		select {
		case ap.decisionCh <- acp.ApprovalDecisionOutcome{Cancelled: true}:
		default:
		}
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: s.conversationID,
			EventId:        ap.eventID,
			Status:         &failedStatus,
			FinalFlush:     true,
		})
	}

	roundTag := sanitizePathToken(adapterkit.FirstNonEmpty(roundID, s.conversationID))
	if turnErr != nil && !isCancelled {
		s.host.appendStructuredTurnError(
			s.conversationID,
			roundID,
			runID,
			s.runtimeID,
			fmt.Sprintf("err-%s-%d", roundTag, expectedSeq),
			turnErr,
			stderrSnap,
		)
	}

	if !s.superseded.Load() {
		// Cut for a command typed while it worked (inbox_commands.go): the command runs next.
		if isCancelled && !s.isClosed() {
			s.dropPendingAgentTurn()
			if commandID := s.takeCommandCut(); commandID != "" && s.host.runInboxCommand(s, commandID) {
				s.host.subagentTurnContinues(s.conversationID)
				return
			}
		}
		// The agent went on by itself right after this turn (agent_turn.go): its own turn opens now, before the inbox
		// would start one (what waits there reaches it as interjections, or after it).
		if !isCancelled && !s.isClosed() && s.openPendingAgentTurn(ts.reqSnap) {
			s.host.subagentTurnContinues(s.conversationID)
			return
		}
		// A turn that ended on its own hands whatever still waits in the inbox to the next turn (inbox.go).
		if turnErr == nil && !s.isClosed() && s.host.afterTurnSettled(s.conversationID, ts.reqSnap) {
			s.host.subagentTurnContinues(s.conversationID)
			return
		}
		// L82 Task Mode: record user stop / turn error, or run end-of-turn fork continuation reflection when active.
		if !s.isClosed() && s.host.maybeContinueTaskMode(s, roundID, ts.reqSnap, turnErr, isCancelled, turnDurationMs) {
			s.host.subagentTurnContinues(s.conversationID)
			return
		}
		// A failed turn does not swallow what was sent meanwhile: it starts the next turn (Claude Code likewise
		// submits its queued messages once the turn is over, error or not). A user stop holds everything instead.
		if turnErr != nil && !isCancelled && s.host.handOverWaiting(s.conversationID) {
			s.host.subagentTurnContinues(s.conversationID)
			return
		}
		s.host.sessMu.Lock()
		stillOwner := s.host.sessions[s.conversationID] == s && s.host.launchCancels[s.conversationID] == nil
		s.host.sessMu.Unlock()
		if stillOwner {
			started := time.Now()
			s.pendingMu.Lock()
			ok := s.host.setConversationRunning(s.conversationID, false, false)
			s.pendingMu.Unlock()
			s.host.timings.record("conversation=%s turn=%d stage=running_false elapsed_ms=%d ok=%t",
				timingID(s.conversationID), ts.seq, time.Since(started).Milliseconds(), ok)
		}
		// Sub-agent lifecycle (subagent_lifecycle.go): judge how a sub-agent's turn ended; a caller that now only
		// waits for its background sub-agents is watched. (Only the call that closed the turn gets here: a stop
		// finalizes twice, from the cancel and from the prompt's return.)
		var judgedErr error
		if !isCancelled {
			judgedErr = turnErr
		}
		s.host.subagentTurnEnded(s.conversationID, judgedErr, isCancelled, s.lastTurnReplyText())
		switch {
		case isCancelled:
			s.host.callerTurnCancelled(s.conversationID)
		case turnErr == nil:
			s.host.callerTurnEnded(s.conversationID)
		}
	}
}

var errHTTPStatusRe = regexp.MustCompile(`(?i)(?:\bHTTP[/ ]+|\bhttp_|\bstatus[: ]+)([45]\d{2})\b`)

func (h *Handler) appendStructuredTurnError(
	conversationID string,
	roundID string,
	runID string,
	runtimeID string,
	eventID string,
	turnErr error,
	stderrSnap string,
) {
	if turnErr == nil || strings.TrimSpace(conversationID) == "" {
		return
	}
	rawMsg := strings.TrimSpace(turnErr.Error())
	var httpCode int
	for _, m := range errHTTPStatusRe.FindAllStringSubmatch(rawMsg, -1) {
		if len(m) == 2 {
			code, _ := strconv.Atoi(m[1])
			if code != 424 || httpCode == 0 {
				httpCode = code
			}
		}
	}
	lower := strings.ToLower(rawMsg)
	isConnFailure := strings.Contains(lower, "connectex") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "econnrefused") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "enotfound") ||
		strings.Contains(lower, "connection_failed") ||
		strings.Contains(lower, "unable to connect") ||
		strings.Contains(lower, "dial tcp")
	if httpCode == 424 {
		// 424 is our internal fail-fast relay carrier code preventing 30-180s CLI retry loops.
		httpCode = 0
	}
	title := "执行中断"
	switch {
	case errors.Is(turnErr, errEmptyReply):
		title = errEmptyReply.Error()
	case strings.Contains(lower, "stream_truncated") || strings.Contains(lower, "stream_interrupted") || strings.Contains(lower, "unexpected_eof") || strings.Contains(lower, "unexpected eof") || strings.Contains(lower, "stream cut") || strings.Contains(lower, "incomplete chunked read"):
		title = "流式输出中途中断"
	case strings.Contains(lower, "no enabled model route matches"):
		title = "未匹配到可用模型路由"
	case strings.Contains(lower, "no enabled plugin speaks"):
		title = "模型协议插件未启用"
	case strings.Contains(lower, "not installed") || strings.Contains(lower, "not found on path"):
		title = "未找到智能体可执行程序"
	case strings.Contains(lower, "missing_base_url") || strings.Contains(lower, "direct base url"):
		title = "尚未配置直连 Base URL"
	case strings.Contains(lower, "outbound proxy"):
		title = "出站网络代理不可用"
	case isConnFailure:
		title = "无法连接模型服务"
	case httpCode == 401 || httpCode == 403 || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "invalid api key") || strings.Contains(lower, "authentication_error"):
		title = "鉴权失败或访问被拒绝"
	case httpCode == 404 || strings.Contains(lower, "model_not_found"):
		title = "模型不存在或端点不可用"
	case httpCode == 429 || strings.Contains(lower, "rate limit") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "too many requests"):
		title = "请求频率受限"
	case httpCode >= 500 || strings.Contains(lower, "internal server error") || strings.Contains(lower, "bad gateway") || strings.Contains(lower, "service unavailable"):
		title = "上游模型服务响应异常"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "ttft exceeded"):
		title = "上游响应超时"
	}

	detail := rawMsg
	if stderrSnap != "" && !strings.Contains(detail, stderrSnap) {
		detail = detail + "\n\n[stderr]\n" + truncateInline(stderrSnap, 1600)
	}
	metaStr := ""
	payloadMap := map[string]any{
		"retryable": true,
	}
	if httpCode >= 400 && httpCode <= 599 {
		metaStr = strconv.Itoa(httpCode)
		payloadMap["httpStatus"] = httpCode
	}
	payloadBytes, _ := json.Marshal(payloadMap)

	h.appendConvEvent(conversationID, &conversationsv1.ConversationEventItem{
		Id:              eventID,
		RoundId:         roundID,
		RunId:           runID,
		Kind:            "error",
		Title:           title,
		Detail:          detail,
		Status:          "failed",
		Meta:            metaStr,
		ModelLabel:      runtimeID,
		CreatedAtUnixMs: time.Now().UnixMilli(),
		PayloadJson:     string(payloadBytes),
	}, detail)
}
