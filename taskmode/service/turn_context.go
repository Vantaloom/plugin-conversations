package service

import (
	"context"
	"regexp"
	"strings"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
)

// TurnContext implements `agent.turn-context.task-mode`:
//   - activates Task Mode when the user starts a message with `/goal` (or `/goal <objective>`);
//   - injects the stable-format `<vantaloom_task_mode>` block whenever Task Mode is active (and re-injects it after
//     compaction once acp-host clears the session's turn-context fingerprints, L82 §14).
type TurnContext struct {
	acp_hostv1connect.UnimplementedAgentTurnContextServiceHandler
	s *Service
}

func (s *Service) TurnContext() *TurnContext { return &TurnContext{s: s} }

var goalSlashHeadRe = regexp.MustCompile(`(?i)^/goal(?:\s+(.*))?$`)

const exitedTaskModeText = "<vantaloom_task_mode>\nTask Mode is no longer active for this conversation; you do not need to maintain the task plan or should table unless re-entered.\n</vantaloom_task_mode>"

const enterBootstrapTurnHint = "<vantaloom_task_mode_bootstrap>\n用户已开启任务模式（/goal）。请先调用 `vantaloom_task_plan` 记录简短的两部分计划（总体框架 + 共同的决策与注意事项，切忌写假大空长清单），并用 `vantaloom_task_should` 按用户视角列出可验证的初始 should 目标，再开始动手执行与验证。\n</vantaloom_task_mode_bootstrap>"

func (t *TurnContext) ProvideTurnContext(_ context.Context, req *connect.Request[acphostv1.ProvideTurnContextRequest]) (*connect.Response[acphostv1.ProvideTurnContextResponse], error) {
	msg := req.Msg
	if msg.GetTrackMode() == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
		return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{}), nil
	}
	convID := strings.TrimSpace(msg.GetConversationId())
	if convID == "" {
		return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{}), nil
	}

	prompt := strings.TrimSpace(msg.GetPromptText())
	firstLine, restLines, _ := strings.Cut(prompt, "\n")
	enteredViaSlash := false
	slashObjective := ""
	if m := goalSlashHeadRe.FindStringSubmatch(strings.TrimSpace(firstLine)); m != nil {
		enteredViaSlash = true
		slashObjective = strings.TrimSpace(m[1])
		if slashObjective == "" {
			slashObjective = strings.TrimSpace(restLines)
		}
	}

	var snap *taskRecord
	t.s.mu.Lock()
	if enteredViaSlash {
		rec := t.s.getOrCreateLocked(convID)
		seedObj := ""
		if strings.TrimSpace(rec.Objective) == "" && slashObjective != "" {
			seedObj = slashObjective
		}
		t.s.activateRecordLocked(rec, seedObj)
		_ = t.s.saveRecordLocked(rec)
		snap = rec.clone()
	} else if rec := t.s.getRecordLocked(convID); rec != nil {
		snap = rec.clone()
	}
	t.s.mu.Unlock()

	if enteredViaSlash {
		t.s.notifyUpdated(convID)
	}

	if snap == nil || snap.Status != StatusActive {
		// Empty fingerprint: acp-host appends exitedTaskModeText only if this agent process previously received an active
		// <vantaloom_task_mode> block.
		return connect.NewResponse(&acphostv1.ProvideTurnContextResponse{Text: exitedTaskModeText}), nil
	}

	text, fp := snap.formatTurnContextBlock()
	out := &acphostv1.ProvideTurnContextResponse{
		Fingerprint: fp,
		Text:        text,
	}
	if enteredViaSlash && strings.TrimSpace(snap.Plan.Framework) == "" && len(snap.ShouldItems) == 0 {
		out.TurnText = enterBootstrapTurnHint
	}
	return connect.NewResponse(out), nil
}
