package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
	"vantaloom.dev/sdk/go/llmwire"
)

const (
	ContinueVerdictToolName = "task_continue_decision"
	continueRoundTimeout    = 90 * time.Second
	continueMaxOutputBytes  = 16 * 1024
	continueMaxReasonRunes  = 500
)

type ContinueVerdict int

const (
	VerdictUndecided ContinueVerdict = iota
	VerdictContinue
	VerdictStop
)

var continueTagRe = regexp.MustCompile(`(?is)<TaskContinueDecision>\s*(.*?)\s*</TaskContinueDecision>`)

type continueDecisionJSON struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

var continueVerdictToolDef = []*mgv1.CanonicalToolDefinition{{
	Name:            ContinueVerdictToolName,
	InputSchemaJson: `{"type":"object","properties":{"action":{"type":"string"},"reason":{"type":"string"}},"required":["action"]}`,
	Kind:            mgv1.CanonicalToolKind_CANONICAL_TOOL_KIND_FUNCTION,
}}

const continueOutputRuleTags = "\n只输出下面两个标签中的**一个**，不要输出别的内容。**不要调用任何工具**——这一次反思里工具不会被执行。\n"

const continueOutputRuleVerdictTool = "\n用下面两种方式中的**一种**给出结论，不要输出别的内容：输出下面两个标签中的**一个**，或者调用一次文末说明的「裁决」工具 task_continue_decision。除此之外**不要调用任何工具**——这一次反思里别的工具不会被执行。\n"

const continueVerdictToolTail = "\n\n「裁决」工具（只在这一次反思可用，不在你的工具列表里）：\n" +
	"- 名称：task_continue_decision\n" +
	"- 参数（JSON Schema）：{\"type\":\"object\",\"properties\":{\"action\":{\"type\":\"string\",\"enum\":[\"continue\",\"stop\"]},\"reason\":{\"type\":\"string\",\"description\":\"一句话说明下一步具体推进哪条 should / 做什么验证，或为什么确实该停下\"}},\"required\":[\"action\",\"reason\"]}"

// BuildContinueReflectionPrompt builds the end-of-turn fork reflection prompt (L82 §9, §14, §16).
// Prefix stays 100% untouched; this question is appended as one volatile user message in the fork.
func BuildContinueReflectionPrompt(rec *taskRecord, withVerdictTool bool) string {
	var b strings.Builder
	b.WriteString("任务模式轮末反思：你刚才准备结束当前这一轮。这次反思在独立分叉中进行，**不会写进对话记录**。\n\n")

	if obj := strings.TrimSpace(rec.Objective); obj != "" {
		fmt.Fprintf(&b, "总目标：%s\n", obj)
	}
	b.WriteString("当前运行环境\n")
	fmt.Fprintf(&b, "- 累计运行时长：%s\n", formatElapsedMs(rec.AccumulatedRunMs))
	fmt.Fprintf(&b, "- 已自动续跑轮数：%d / %d\n", rec.AutoContinueCount, MaxAutoContinueTurns)
	unfinished, doneCount := rec.counts()
	fmt.Fprintf(&b, "- should 进度：未完成 %d 项，已完成并归档 %d 项\n", unfinished, doneCount)
	if rec.ConsecutiveNoProgress > 0 {
		fmt.Fprintf(&b, "- 连续未更新计划或 should 的续跑轮数：%d / %d（满 %d 轮系统将强制暂停）\n",
			rec.ConsecutiveNoProgress, MaxConsecutiveNoProgress, MaxConsecutiveNoProgress)
	}

	b.WriteString("\n当前计划 · 总体框架\n")
	if fw := strings.TrimSpace(rec.Plan.Framework); fw != "" {
		b.WriteString(fw + "\n")
	} else {
		b.WriteString("（尚未记录）\n")
	}
	b.WriteString("\n当前计划 · 共同的决策与注意事项\n")
	if dn := strings.TrimSpace(rec.Plan.DecisionsAndNotes); dn != "" {
		b.WriteString(dn + "\n")
	} else {
		b.WriteString("（尚未记录）\n")
	}

	b.WriteString("\n仍未完成的 should 验证目标\n")
	b.WriteString(rec.formatActiveShouldTree() + "\n")

	b.WriteString("\n请诚实自检：现在是不是真的要结束？如果用户此时只回一句「继续」，你会不会继续推进下一步，还是确实该停了？\n")
	b.WriteString("- 选 **continue**：仍有未完成或未做真实证据验证的 should 目标（或刚进入任务模式还没把计划与 should 落完），且你能在当前职责与用户既定决策范围内直接做下一步（不要把需要自己验证的活推给用户）。在 reason 里写清楚下一轮紧接着要做什么。\n")
	b.WriteString("- 选 **stop**：所有 should 目标均已真实验证并调用 finish 归档、交付真正收口；或者遇到了计划里约定必须由用户拍板的分歧、缺少外部凭据/硬件等无法自行解除的阻碍。\n")

	if withVerdictTool {
		b.WriteString(continueOutputRuleVerdictTool)
	} else {
		b.WriteString(continueOutputRuleTags)
	}
	b.WriteString("<TaskContinueDecision>{\"action\":\"continue\",\"reason\":\"一句话：下一轮具体推进哪条 should 或做什么验证\"}</TaskContinueDecision>\n")
	b.WriteString("<TaskContinueDecision>{\"action\":\"stop\",\"reason\":\"一句话：为什么确实已经全部完成或必须停下等用户\"}</TaskContinueDecision>")
	if withVerdictTool {
		b.WriteString(continueVerdictToolTail)
	}
	return b.String()
}

func retryContinuePrompt(base, problem, prev string, withVerdictTool bool) string {
	var b strings.Builder
	b.WriteString(base)
	b.WriteString("\n\n——\n上一次回复没有给出合法结论：")
	b.WriteString(problem)
	b.WriteString("。")
	if prev = strings.TrimSpace(prev); prev != "" {
		runes := []rune(prev)
		if len(runes) > 300 {
			prev = string(runes[:300]) + "…"
		}
		b.WriteString("\n上一次回复：\n" + prev)
	}
	if withVerdictTool {
		b.WriteString("\n最后一次机会：只输出一个 <TaskContinueDecision> 标签，或只调用一次 task_continue_decision，不要调用别的工具。")
	} else {
		b.WriteString("\n最后一次机会：只输出一个 <TaskContinueDecision> 标签，不要调用任何工具。")
	}
	return b.String()
}

func parseContinueJSON(raw string) (ContinueVerdict, string, bool) {
	var d continueDecisionJSON
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &d) != nil {
		return VerdictUndecided, "", false
	}
	reason := strings.TrimSpace(d.Reason)
	if r := []rune(reason); len(r) > continueMaxReasonRunes {
		reason = string(r[:continueMaxReasonRunes]) + "…"
	}
	switch strings.ToLower(strings.TrimSpace(d.Action)) {
	case "continue":
		return VerdictContinue, reason, true
	case "stop":
		return VerdictStop, reason, true
	default:
		return VerdictUndecided, "", false
	}
}

// ParseContinueAnswer parses either `<TaskContinueDecision>` tags or a `task_continue_decision` tool call (native or text-recovered).
func ParseContinueAnswer(text string, calls []*acphostv1.ReflectionToolCall) (ContinueVerdict, string, string) {
	matches := continueTagRe.FindAllStringSubmatch(text, -1)
	if len(matches) > 0 {
		valid := 0
		var verdict ContinueVerdict
		var reason string
		for _, m := range matches {
			v, r, ok := parseContinueJSON(m[1])
			if !ok {
				continue
			}
			if valid > 0 && v != verdict {
				return VerdictUndecided, "", "出现了互相矛盾的多个 <TaskContinueDecision> 标签"
			}
			valid++
			verdict, reason = v, r
		}
		if valid > 0 {
			return verdict, reason, ""
		}
		return VerdictUndecided, "", "<TaskContinueDecision> 标签不是合法 JSON（action 只能是 continue 或 stop）"
	}
	for _, c := range calls {
		if c.GetName() == ContinueVerdictToolName {
			if v, r, ok := parseContinueJSON(c.GetArgumentsJson()); ok {
				return v, r, ""
			}
		}
	}
	if strings.Contains(text, ContinueVerdictToolName) {
		if _, recovered := llmwire.RecoverTextToolCalls(text, continueVerdictToolDef); len(recovered) > 0 {
			for _, rc := range recovered {
				if rc.Name == ContinueVerdictToolName {
					if v, r, ok := parseContinueJSON(rc.ArgumentsJSON); ok {
						return v, r, ""
					}
				}
			}
		}
	}
	if len(calls) > 0 {
		return VerdictUndecided, "", "反思中调用了其他工具"
	}
	if strings.TrimSpace(text) == "" {
		return VerdictUndecided, "", "回复为空"
	}
	return VerdictUndecided, "", "回复里没有 <TaskContinueDecision> 标签"
}

func formatElapsedMs(ms uint64) string {
	sec := ms / 1000
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	if min < 60 {
		return fmt.Sprintf("%dm %ds", min, sec%60)
	}
	return fmt.Sprintf("%dh %dm", min/60, min%60)
}

func buildContinuationTurnPrompt(reason string, rec *taskRecord) string {
	var b strings.Builder
	b.WriteString("[任务模式自动续跑]\n")
	if strings.TrimSpace(reason) != "" {
		fmt.Fprintf(&b, "你在上一轮结束前反思决定继续推进，理由：%s\n", strings.TrimSpace(reason))
	}
	unfinished, _ := rec.counts()
	if unfinished > 0 {
		fmt.Fprintf(&b, "当前仍有 %d 项未完成的 should 验证目标。请直接按计划与共同决策继续执行、验证，并在验证通过后调用 vantaloom_task_should(action=\"finish\", evidence=...) 归档。", unfinished)
	} else {
		b.WriteString("请完成收尾核验；若所有目标均已验证完毕，直接给出简明最终总结。")
	}
	return b.String()
}

func (s *Service) NotifyTurnStarted(_ context.Context, req *connect.Request[tmv1.NotifyTurnStartedRequest]) (*connect.Response[tmv1.NotifyTurnStartedResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return connect.NewResponse(&tmv1.NotifyTurnStartedResponse{}), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.getRecordLocked(convID)
	if rec == nil || rec.Status != StatusActive {
		return connect.NewResponse(&tmv1.NotifyTurnStartedResponse{}), nil
	}
	rec.TurnStartRevision = rec.Revision
	rec.TurnAutoContinued = req.Msg.GetAutoContinued()
	return connect.NewResponse(&tmv1.NotifyTurnStartedResponse{
		Active:        true,
		StartRevision: rec.TurnStartRevision,
	}), nil
}

func (s *Service) EvaluateTurnEnd(ctx context.Context, req *connect.Request[tmv1.EvaluateTurnEndRequest]) (*connect.Response[tmv1.EvaluateTurnEndResponse], error) {
	msg := req.Msg
	convID := strings.TrimSpace(msg.GetConversationId())
	roundID := strings.TrimSpace(msg.GetRoundId())
	if convID == "" {
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{}), nil
	}

	s.mu.Lock()
	rec := s.getRecordLocked(convID)
	if rec == nil || rec.Status == StatusInactive {
		s.mu.Unlock()
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(newTaskRecord(convID))}), nil
	}
	rec.AccumulatedRunMs += msg.GetTurnDurationMs()

	// 1. User clicked Stop: immediately pause Task Mode auto-continuation so we never run behind a user stop.
	if msg.GetCancelled() {
		if rec.Status == StatusActive {
			rec.Status = StatusPaused
			rec.LastHaltReason = "用户手动停止，已暂停自动续跑"
			_ = s.saveRecordLocked(rec)
		}
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}

	// 2. Turn ended with an error: count consecutive errors and stop if threshold reached; never auto-continue an error turn.
	if errText := strings.TrimSpace(msg.GetTurnError()); errText != "" {
		rec.ConsecutiveErrors++
		if rec.ConsecutiveErrors >= MaxConsecutiveErrors && rec.Status == StatusActive {
			rec.Status = StatusBlocked
			rec.LastHaltReason = fmt.Sprintf("连续 %d 轮执行出错，已暂停自动续跑", rec.ConsecutiveErrors)
		}
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}

	rec.ConsecutiveErrors = 0
	if rec.Status != StatusActive || !rec.AutoContinue {
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}

	// Track whether this turn updated the plan or should table (`Revision > TurnStartRevision`).
	madeLedgerProgress := rec.TurnStartRevision == 0 || rec.Revision > rec.TurnStartRevision
	if rec.TurnAutoContinued {
		if madeLedgerProgress {
			rec.ConsecutiveNoProgress = 0
		} else {
			rec.ConsecutiveNoProgress++
		}
	} else if madeLedgerProgress {
		rec.ConsecutiveNoProgress = 0
	}

	// 3. Hard exit guards (L82 §14): 3 consecutive no-progress auto-continued turns, or turn/time ceiling.
	if rec.ConsecutiveNoProgress >= MaxConsecutiveNoProgress {
		rec.Status = StatusBlocked
		rec.LastHaltReason = fmt.Sprintf("连续 %d 轮自动续跑未更新计划或完成任何 should 目标，已自动停下", rec.ConsecutiveNoProgress)
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}
	if rec.AutoContinueCount >= MaxAutoContinueTurns || rec.AccumulatedRunMs >= MaxAccumulatedRunMs {
		rec.Status = StatusBudgetLimited
		rec.LastHaltReason = fmt.Sprintf("已达到自动续跑上限（%d 轮 / %s）", rec.AutoContinueCount, formatElapsedMs(rec.AccumulatedRunMs))
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}

	promptSnap := rec.clone()
	s.mu.Unlock()

	if s.agents == nil {
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(promptSnap)}), nil
	}

	// 4. Fork reflection via acp-host (all 5 agents, prefix cache untouched, transcript untouched).
	baseQ := BuildContinueReflectionPrompt(promptSnap, false)
	baseQTool := BuildContinueReflectionPrompt(promptSnap, true)
	q, qTool := baseQ, baseQTool
	verdict := VerdictStop
	reason := ""
	stoppedByUser := false

	for attempt := 1; attempt <= 2; attempt++ {
		rctx, cancel := context.WithTimeout(ctx, continueRoundTimeout+5*time.Second)
		res, err := s.agents.AskPendingCallReflection(rctx, connect.NewRequest(&acphostv1.AskPendingCallReflectionRequest{
			ConversationId:      convID,
			ToolCallId:          "", // post-turn reflection
			Question:            q,
			QuestionVerdictTool: qTool,
			TimeoutMs:           uint32(continueRoundTimeout.Milliseconds()),
			MaxOutputBytes:      continueMaxOutputBytes,
		}))
		cancel()
		if ctx.Err() != nil || (err == nil && res.Msg.GetStopped()) {
			stoppedByUser = true
			break
		}
		if err != nil || strings.TrimSpace(res.Msg.GetUnsupportedReason()) != "" {
			break
		}
		v, r, problem := ParseContinueAnswer(res.Msg.GetReplyText(), res.Msg.GetToolCalls())
		if problem == "" {
			verdict, reason = v, r
			break
		}
		if strings.TrimSpace(res.Msg.GetError()) != "" {
			break
		}
		q = retryContinuePrompt(baseQ, problem, res.Msg.GetReplyText(), false)
		qTool = retryContinuePrompt(baseQTool, problem, res.Msg.GetReplyText(), true)
	}

	s.mu.Lock()
	rec = s.getRecordLocked(convID)
	if rec == nil || rec.Status != StatusActive || !rec.AutoContinue {
		var cur *tmv1.TaskModeState
		if rec != nil {
			cur = s.stateProto(rec)
		} else {
			cur = s.stateProto(newTaskRecord(convID))
		}
		s.mu.Unlock()
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: cur}), nil
	}

	if stoppedByUser {
		rec.Status = StatusPaused
		rec.LastHaltReason = "反思期间用户手动停止，已暂停自动续跑"
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{State: s.stateProto(snap)}), nil
	}

	rec.LastReflectionReason = reason
	if verdict != VerdictContinue {
		unfinished, doneCount := rec.counts()
		if unfinished == 0 && doneCount > 0 {
			rec.Status = StatusComplete
		}
		_ = s.saveRecordLocked(rec)
		snap := rec.clone()
		s.mu.Unlock()
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
		return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{
			ShouldContinue:   false,
			ReflectionReason: reason,
			State:            s.stateProto(snap),
		}), nil
	}

	rec.AutoContinueCount++
	seq := rec.AutoContinueCount
	_ = s.saveRecordLocked(rec)
	snap := rec.clone()
	s.mu.Unlock()

	nextRoundID := s.appendContinuationDividerEvent(ctx, convID, strings.TrimSpace(msg.GetRuntimeId()), reason, seq)
	s.notifyUpdated(convID)
	return connect.NewResponse(&tmv1.EvaluateTurnEndResponse{
		ShouldContinue:     true,
		NextRoundId:        nextRoundID,
		ContinuationPrompt: buildContinuationTurnPrompt(reason, snap),
		ReflectionReason:   reason,
		State:              s.stateProto(snap),
	}), nil
}
