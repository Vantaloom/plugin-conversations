package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/acp/adapterkit"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
)

// checkActionGrant enforces D-15 policy via `core.harness`.
// FAIL-CLOSED: When `harnessClient == nil`, always denies (`false`) rather than bypassing policy!
func (h *Handler) checkActionGrant(
	ctx context.Context,
	conversationID string,
	scopeKey string,
	title string,
	detail string,
	risk harnessv1.CapabilityRiskLevel,
) (bool, string, error) {
	allowed, reason, _, err := h.requestActionGrant(ctx, conversationID, scopeKey, title, detail, risk, false)
	return allowed, reason, err
}

// requestActionGrant is checkActionGrant; approved = the user already approved this very call when the agent asked
// (approved_calls.go): the user's deny rules still apply, but nobody is asked again.
func (h *Handler) requestActionGrant(
	ctx context.Context,
	conversationID, scopeKey, title, detail string,
	risk harnessv1.CapabilityRiskLevel,
	approved bool,
) (bool, string, *approvalTrail, error) {
	if h.harnessClient == nil {
		return false, "core.harness is unavailable (fail-closed)", nil, errors.New("core.harness is unavailable")
	}
	activeMode, turnCtx := h.activeTurnModeAndContext(conversationID)
	callCtx, cancel := mergeTurnContext(ctx, turnCtx)
	defer cancel()
	req := connect.NewRequest(&harnessv1.CheckActionGrantRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: conversationID,
		ScopeKey:       scopeKey,
		Title:          title,
		Detail:         detail,
		RiskLevel:      risk,
		ModeId:         activeMode,
	})
	if approved {
		req.Header().Set(node.HeaderHarnessStage2, "1")
	}
	res, err := h.harnessClient.CheckActionGrant(callCtx, req)
	if err != nil {
		return false, err.Error(), trailOfCall(res, err), err
	}
	return res.Msg.GetAllowed(), res.Msg.GetReason(), trailOfCall(res, nil), nil
}

func (s *managedACPSession) registerClientHandlers() {
	// 1. Streaming `session/update` notifications
	s.peer.OnNotify(acp.MethodSessionUpdate, func(_ context.Context, raw json.RawMessage) {
		u, err := acp.ParseSessionUpdate(raw)
		if err != nil {
			return
		}
		s.handleSessionUpdate(u)
	})
	// 1b. Turns the agent starts by itself (agent_turn.go): in wire order with its updates.
	s.peer.OnNotify(acp.MethodVantaloomAgentTurnStarted, s.handleAgentTurnStarted)
	s.peer.OnNotify(acp.MethodVantaloomAgentTurnEnded, s.handleAgentTurnEnded)

	// 2. `session/request_permission` (active BEFORE `session/new` returns for Auggie W-08!)
	s.peer.Handle(acp.MethodSessionRequestPermission, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.RequestPermissionParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		return s.handlePermissionRequest(ctx, p)
	})

	// 2b. `_vantaloom/inbox/take` — the agent picks up what arrived while it works (inbox.go).
	s.peer.Handle(acp.MethodVantaloomInboxTake, s.handleInboxTake)
	s.peer.Handle(acp.MethodVantaloomInboxReturn, s.handleInboxReturn)

	// 2c. `_vantaloom/subagent/run` — a tool call dispatches a sub-agent into a child conversation (subagent_run.go).
	s.peer.Handle(acp.MethodVantaloomSubagentRun, s.handleSubagentRun)
	// Sub-agent lifecycle and agent mail (subagent_lifecycle.go).
	s.peer.Handle(acp.MethodVantaloomSubagentFinish, s.handleSubagentFinish)
	s.peer.Handle(acp.MethodVantaloomAgentMessage, s.handleAgentMessage)
	s.peer.Handle(acp.MethodVantaloomSubagentStop, s.handleSubagentStop)
	s.peer.Handle(acp.MethodVantaloomWaitExpect, s.handleWaitExpect)

	// 3. `elicitation/create`
	s.peer.Handle(acp.MethodElicitationCreate, s.handleElicitation)

	// 4. ACP v1 `fs/read_text_file` — strictly delegates through `core.harness` `vantaloom_read_file`
	// (ZERO direct `editGuard.ReadFile` fallback!).
	s.peer.Handle(acp.MethodFsReadTextFile, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.FsReadTextFileParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		if !filepath.IsAbs(p.Path) {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "fs/read_text_file requires an absolute path"}
		}
		if len(s.workspaceRoots) == 0 {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "no workspace folder is selected for this conversation"}
		}
		abs, err := harness.ResolveSafePath(p.Path, s.workspaceRoot, s.workspaceRoots)
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		if s.host.harnessClient == nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "core.harness is unavailable"}
		}
		argsBytes, _ := json.Marshal(map[string]any{"path": abs, "raw": true})
		activeMode, turnCtx, roundID := s.host.activeTurnInfo(s.conversationID)
		callCtx, cancel := mergeTurnContext(ctx, turnCtx)
		defer cancel()
		readReq := connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: s.conversationID,
			SessionId:      s.acpSessionID,
			WorkspaceRoot:  s.workspaceRoot,
			WorkspaceRoots: s.workspaceRoots,
			ToolName:       "vantaloom_read_file",
			ArgumentsJson:  string(argsBytes),
			PreAuthorized:  false,
			ModeId:         activeMode,
			RoundId:        roundID,
		})
		res, cErr := s.host.harnessClient.CallCapabilityTool(callCtx, readReq)
		if cErr != nil {
			return nil, &acp.RPCError{Code: acp.CodeResourceNotFound, Message: cErr.Error()}
		}
		if res.Msg.GetIsError() {
			return nil, &acp.RPCError{Code: acp.CodeResourceNotFound, Message: res.Msg.GetContentText()}
		}
		sliced := harness.SliceLines(res.Msg.GetContentText(), p.Line, p.Limit)
		return acp.FsReadTextFileResult{Content: sliced}, nil
	})

	// 5. ACP v1 `fs/write_text_file` — strictly delegates through `core.harness` `vantaloom_write_file`
	// (ZERO direct `editGuard.WriteFile` fallback!).
	s.peer.Handle(acp.MethodFsWriteTextFile, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.FsWriteTextFileParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		if !filepath.IsAbs(p.Path) {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "fs/write_text_file requires an absolute path"}
		}
		if len(s.workspaceRoots) == 0 {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "no workspace folder is selected for this conversation"}
		}
		abs, err := harness.ResolveSafePath(p.Path, s.workspaceRoot, s.workspaceRoots)
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		if s.host.harnessClient == nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "core.harness is unavailable"}
		}
		preGranted := s.host.grants.ConsumeIfGranted(s.conversationID, "write", abs)
		if !preGranted {
			detailBytes, _ := json.Marshal(map[string]string{"path": abs})
			allowed, reason, gErr := s.host.checkActionGrant(
				ctx,
				s.conversationID,
				"vantaloom_write_file",
				"ACP fs/write_text_file: "+filepath.Base(abs),
				string(detailBytes),
				harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE,
			)
			if gErr != nil || !allowed {
				return nil, &acp.RPCError{
					Code:    acp.CodeInvalidParams,
					Message: "fs/write_text_file denied by Vantaloom Harness policy: " + adapterkit.FirstNonEmpty(reason, "permission denied"),
				}
			}
		}
		activeMode, turnCtx, roundID := s.host.activeTurnInfo(s.conversationID)
		callCtx, cancel := mergeTurnContext(ctx, turnCtx)
		defer cancel()
		argsBytes, _ := json.Marshal(map[string]any{
			"path":    abs,
			"content": p.Content,
		})
		writeReq := connect.NewRequest(&harnessv1.CallCapabilityToolRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: s.conversationID,
			SessionId:      s.acpSessionID,
			WorkspaceRoot:  s.workspaceRoot,
			WorkspaceRoots: s.workspaceRoots,
			ToolName:       "vantaloom_write_file",
			ArgumentsJson:  string(argsBytes),
			PreAuthorized:  true,
			ModeId:         activeMode,
			RoundId:        roundID,
		})
		writeReq.Header().Set(node.HeaderHarnessStage2, "1")
		res, cErr := s.host.harnessClient.CallCapabilityTool(callCtx, writeReq)
		if cErr != nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: cErr.Error()}
		}
		if res.Msg.GetIsError() {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: res.Msg.GetContentText()}
		}
		return acp.FsWriteTextFileResult{}, nil
	})

	// 6. ACP v1 `terminal/*` backed by `ProcessSupervisor` (strictly enforces D-15 `core.harness` policy + non-breakaway JobObject!)
	s.peer.Handle(acp.MethodTerminalCreate, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.TerminalCreateParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		cwd := s.workspaceRoot
		if cwd == "" {
			cwd = s.processCwd
		}
		if strings.TrimSpace(p.Cwd) != "" {
			allowedRoots := s.workspaceRoots
			baseRoot := s.workspaceRoot
			if len(allowedRoots) == 0 && s.processCwd != "" {
				allowedRoots = []string{s.processCwd}
				baseRoot = s.processCwd
			}
			safeCwd, err := harness.ResolveSafePath(p.Cwd, baseRoot, allowedRoots)
			if err != nil {
				return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
			}
			cwd = safeCwd
		}
		// What is approved, shown and reviewed is the whole command line, not the program alone.
		commandLine := strings.TrimSpace(strings.Join(append([]string{p.Command}, p.Args...), " "))
		if !s.host.grants.ConsumeIfGranted(s.conversationID, "exec", commandLine) {
			detail, _ := json.Marshal(map[string]string{"command": commandLine})
			allowed, reason, gErr := s.host.checkActionGrant(
				ctx,
				s.conversationID,
				p.Command,
				"ACP terminal/create: "+p.Command,
				string(detail),
				harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC,
			)
			if gErr != nil || !allowed {
				return nil, &acp.RPCError{
					Code:    acp.CodeInvalidParams,
					Message: "terminal/create denied by Vantaloom Harness policy: " + adapterkit.FirstNonEmpty(reason, "permission denied"),
				}
			}
		}
		var envSlice []string
		for _, kv := range p.Env {
			envSlice = append(envSlice, kv.Name+"="+kv.Value)
		}
		maxB := 0
		if p.OutputByteLimit != nil && *p.OutputByteLimit > 0 {
			maxB = *p.OutputByteLimit
		}
		snap, err := s.host.procSup.Start(ctx, harness.ExecSpec{
			ConversationID: s.conversationID,
			Command:        p.Command,
			Args:           p.Args,
			Cwd:            cwd,
			Env:            envSlice,
			WaitDuration:   5 * time.Millisecond,
			MaxReturnBytes: maxB,
		})
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
		}
		return acp.TerminalCreateResult{TerminalID: snap.ShellID}, nil
	})

	s.peer.Handle(acp.MethodTerminalOutput, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.TerminalIDParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		ctx = harness.WithConversationID(ctx, s.conversationID)
		snap, err := s.host.procSup.ReadOutput(ctx, p.TerminalID, 0, 0, 0)
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeResourceNotFound, Message: err.Error()}
		}
		var exitSt *acp.TerminalExitStatus
		if !snap.Running && snap.ExitCode != nil {
			exitSt = &acp.TerminalExitStatus{ExitCode: snap.ExitCode}
		}
		return acp.TerminalOutputResult{
			Output:     snap.Output,
			Truncated:  snap.Truncated,
			ExitStatus: exitSt,
		}, nil
	})

	s.peer.Handle(acp.MethodTerminalWaitForExit, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.TerminalIDParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		ctx = harness.WithConversationID(ctx, s.conversationID)
		code, err := s.host.procSup.WaitForExit(ctx, p.TerminalID)
		if err != nil {
			return nil, err
		}
		return acp.TerminalExitStatus{ExitCode: &code}, nil
	})

	s.peer.Handle(acp.MethodTerminalKill, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.TerminalIDParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		ctx = harness.WithConversationID(ctx, s.conversationID)
		if err := s.host.procSup.KillContext(ctx, p.TerminalID); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeResourceNotFound, Message: err.Error()}
		}
		return map[string]any{}, nil
	})

	s.peer.Handle(acp.MethodTerminalRelease, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acp.TerminalIDParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		ctx = harness.WithConversationID(ctx, s.conversationID)
		if err := s.host.procSup.ReleaseContext(ctx, p.TerminalID); err != nil {
			return nil, &acp.RPCError{Code: acp.CodeResourceNotFound, Message: err.Error()}
		}
		return map[string]any{}, nil
	})
}
