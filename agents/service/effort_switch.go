package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// normalizeTurnEffort maps "" and "default" to "" (model default / no explicit override) and lowercases explicit levels.
func normalizeTurnEffort(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "default" {
		return ""
	}
	return v
}

func (s *managedACPSession) currentAppliedEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appliedEffort
}

func (s *managedACPSession) setAppliedEffort(eff string) {
	s.mu.Lock()
	s.appliedEffort = normalizeTurnEffort(eff)
	s.mu.Unlock()
}

func (s *managedACPSession) currentAppliedModelID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appliedModelID
}

func (s *managedACPSession) noteTurnModelApplied(modelID string) {
	clean := strings.TrimSpace(modelID)
	s.mu.Lock()
	changed := clean != "" && s.appliedModelID != "" && clean != s.appliedModelID
	if clean != "" {
		s.appliedModelID = clean
	}
	if changed {
		// Switching models resets model-scoped thinking options (e.g. Antigravity thought_level) to the new model's default.
		s.appliedEffort = ""
	}
	s.mu.Unlock()
}

// sessionEffortConfigID resolves the session/set_config_option configId used to set thinking effort on this session.
func (s *managedACPSession) sessionEffortConfigID() string {
	opts, _ := s.latestConfigOptions()
	if opt := acp.EffortConfigOption(opts); opt != nil {
		return opt.ID
	}
	if id := acp.AgentEffortConfigID(s.agentCaps); id != "" {
		return id
	}
	return effortConfigID(opts)
}

func (s *managedACPSession) supportsMidTurnEffort() bool {
	if acp.AgentSupportsMidTurnEffort(s.agentCaps) {
		return true
	}
	opts, _ := s.latestConfigOptions()
	opt := acp.EffortConfigOption(opts)
	return opt != nil && opt.Category == "thought_level"
}

func (s *managedACPSession) officialModelDefaultEffort(opts []acp.SessionConfigOption, modelID string) string {
	mo := acp.ModelConfigOption(opts)
	if modelID == "" || modelID == "default" {
		if mo != nil {
			modelID = mo.CurrentString()
		}
	}
	if mo != nil && modelID != "" {
		for _, ch := range mo.Choices() {
			if strings.TrimSpace(ch.Value) == modelID {
				if _, def, ok := acp.ChoiceEfforts(ch); ok && def != "" {
					return def
				}
			}
		}
	}
	if e, ok := s.host.officialModelEntry(s.runtimeID, s.baseRuntimeID, modelID); ok && e.EffortsReported && e.DefaultEffort != "" {
		return e.DefaultEffort
	}
	return ""
}

// wireEffortTarget determines the config option ID and wire value to send for wantEff (normalized, "" = default).
func (s *managedACPSession) wireEffortTarget(modelID, wantEff string) (configID, wireVal string) {
	opts, _ := s.latestConfigOptions()
	if wantEff == "" {
		if s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
			if levels, known := s.officialModelEfforts(opts, modelID); known && len(levels) == 0 {
				return "", ""
			}
			if def := s.officialModelDefaultEffort(opts, modelID); def != "" {
				return s.effortTarget(modelID, def), def
			}
		}
		return s.sessionEffortConfigID(), "default"
	}
	return s.effortTarget(modelID, wantEff), wantEff
}

// applyTurnEffort sends session/set_config_option when wantEff differs from s.appliedEffort.
// Returns (appliedEff, deferred, fatalErr):
//   - deferred == true: the agent refused mid-process change with CodeEffortDeferredToNextTurn (e.g. running background task);
//     appliedEff remains the previous active effort and pending effort stays queued for the next clean boundary.
func (s *managedACPSession) applyTurnEffort(ctx context.Context, modelID, rawWantEffort string) (string, bool, error) {
	wantEff := normalizeTurnEffort(rawWantEffort)
	prevEff := s.currentAppliedEffort()
	if wantEff == prevEff {
		return prevEff, false, nil
	}
	effConfigID, wireVal := s.wireEffortTarget(modelID, wantEff)
	if effConfigID == "" {
		// Model does not offer that level (or offers no thinking levels on official track): keep agent's level without failing.
		if s.trackMode == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION {
			return prevEff, false, nil
		}
		s.setAppliedEffort(wantEff)
		return wantEff, false, nil
	}
	var effRes json.RawMessage
	err := s.peer.Call(ctx, acp.MethodSessionSetConfig, acp.SessionSetConfigOptionParams{
		SessionID: s.acpSessionID,
		ConfigID:  effConfigID,
		Value:     wireVal,
	}, &effRes)
	if err == nil {
		s.adoptConfigOptions(configOptionsReply(effRes))
		s.setAppliedEffort(wantEff)
		return wantEff, false, nil
	}
	var rpcErr *acp.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeEffortDeferredToNextTurn {
		return prevEff, true, nil
	}
	lowerMsg := ""
	if errors.As(err, &rpcErr) {
		lowerMsg = strings.ToLower(rpcErr.Message)
	}
	isUnknownOpt := errors.As(err, &rpcErr) && (rpcErr.Code == acp.CodeMethodNotFound ||
		(rpcErr.Code == acp.CodeInvalidParams && (strings.Contains(lowerMsg, "unknown config option") || strings.Contains(lowerMsg, "unsupported configid"))))
	if isUnknownOpt {
		s.setAppliedEffort(wantEff)
		return wantEff, false, nil
	}
	return prevEff, false, err
}

// needsRespawnForEffort reports whether an idle session must respawn before starting a new turn so the target effort
// takes effect (sessions declaring AgentLiveEffortSubset when switching outside their in-process subset and no
// background agent task is running).
func (s *managedACPSession) needsRespawnForEffort(req *acphostv1.StartTurnRequest) bool {
	subset, restricted := acp.AgentLiveEffortSubset(s.agentCaps)
	if !restricted {
		return false
	}
	wantEff := normalizeTurnEffort(req.GetEffort())
	prevEff := s.currentAppliedEffort()
	if wantEff == prevEff || slices.Contains(subset, wantEff) {
		return false
	}
	return len(s.runningAgentTasks()) == 0
}

func hasUserInterjection(items []*conversationsv1.QueuedPromptItem) bool {
	return slices.ContainsFunc(items, func(it *conversationsv1.QueuedPromptItem) bool {
		return it.GetKind() == inboxKindInterjection
	})
}

func sameSessionTurnModel(nextModel, curModel string, track acphostv1.AgentTrackMode) bool {
	a, b := strings.TrimSpace(nextModel), strings.TrimSpace(curModel)
	if a == "" || b == "" || a == b {
		return true
	}
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT {
		if idx := strings.Index(a, "::"); idx >= 0 && idx+2 < len(a) {
			a = a[idx+2:]
		}
		if idx := strings.Index(b, "::"); idx >= 0 && idx+2 < len(b) {
			b = b[idx+2:]
		}
		return a == b
	}
	return false
}

// trySwitchEffortOnInterjectionTake applies pending next-turn effort mid-turn when a user interjection is taken
// (`_vantaloom/inbox/take`), if and only if the live agent supports mid-turn effort switching for the requested level.
func (s *managedACPSession) trySwitchEffortOnInterjectionTake(
	ctx context.Context,
	taken []*conversationsv1.QueuedPromptItem,
) (prevEffort, appliedEffort string, switched bool) {
	if !hasUserInterjection(taken) || !s.supportsMidTurnEffort() || s.host == nil {
		return "", "", false
	}
	next, ok := s.host.nextTurn.peek(s.conversationID)
	if !ok {
		return "", "", false
	}
	curModel := s.currentAppliedModelID()
	if !sameSessionTurnModel(next.modelID, curModel, s.trackMode) {
		return "", "", false
	}
	wantEff := normalizeTurnEffort(next.effort)
	prevEff := s.currentAppliedEffort()
	if wantEff == prevEff {
		return "", "", false
	}
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	gotEff, deferred, err := s.applyTurnEffort(cCtx, curModel, wantEff)
	if err != nil {
		log.Printf("acp-host: mid-turn effort switch on %s failed (deferred to next turn): %v", s.conversationID, err)
		return "", "", false
	}
	if deferred || gotEff != wantEff {
		return "", "", false
	}
	s.host.commitMidTurnEffortSwitch(s.conversationID, wantEff)
	return prevEff, wantEff, true
}

func (h *Handler) commitMidTurnEffortSwitch(convID, appliedEff string) {
	norm := normalizeTurnEffort(appliedEff)
	var activeModel, activeMode string
	if h.inbox != nil {
		h.inbox.mu.Lock()
		if last := h.inbox.lastReq[convID]; last != nil {
			cloned := last.CloneVT()
			cloned.Effort = norm
			h.inbox.lastReq[convID] = cloned
			activeModel = strings.TrimSpace(cloned.GetModelId())
			activeMode = strings.TrimSpace(cloned.GetModeId())
		}
		h.inbox.mu.Unlock()
	}
	if next, ok := h.nextTurn.peek(convID); ok {
		sameModel := next.modelID == "" || (activeModel != "" && next.modelID == activeModel)
		sameMode := next.modeID == "" || (activeMode != "" && next.modeID == activeMode)
		if sameModel && sameMode {
			_ = h.nextTurn.clear(convID)
		} else {
			_ = h.nextTurn.set(convID, turnSettings{modelID: next.modelID, modeID: next.modeID, effort: norm})
		}
	}
	h.recordActiveEffort(convID, norm)
}

func (h *Handler) rollbackMidTurnEffortSwitch(s *managedACPSession, convID, prevEff, revertedPendingEff string) {
	prevNorm := normalizeTurnEffort(prevEff)
	pendNorm := normalizeTurnEffort(revertedPendingEff)
	if s != nil {
		s.setAppliedEffort(prevNorm)
	}
	var activeModel, activeMode string
	if h.inbox != nil {
		h.inbox.mu.Lock()
		if last := h.inbox.lastReq[convID]; last != nil {
			cloned := last.CloneVT()
			cloned.Effort = prevNorm
			h.inbox.lastReq[convID] = cloned
			activeModel = strings.TrimSpace(cloned.GetModelId())
			activeMode = strings.TrimSpace(cloned.GetModeId())
		}
		h.inbox.mu.Unlock()
	}
	if next, ok := h.nextTurn.peek(convID); ok {
		_ = h.nextTurn.set(convID, turnSettings{modelID: next.modelID, modeID: next.modeID, effort: pendNorm})
	} else {
		_ = h.nextTurn.set(convID, turnSettings{modelID: activeModel, modeID: activeMode, effort: pendNorm})
	}
	h.recordActiveEffort(convID, prevNorm)
}

func (h *Handler) recordActiveEffort(convID, effort string) {
	if h.convClient == nil || strings.TrimSpace(convID) == "" {
		return
	}
	norm := normalizeTurnEffort(effort)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		ActiveEffort:   &norm,
	})); err != nil {
		log.Printf("acp-host: record active effort of %s: %v", convID, err)
	}
}
