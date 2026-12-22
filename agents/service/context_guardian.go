package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/contextguardian"
)

func (s *managedACPSession) usesContextGuardian() bool {
	return s.acceptsContextGuardian && s.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
}

// evaluateContextGuardian hands one measured usage fact to the installed policy plugin. The host deliberately owns
// no threshold and no retry policy: those live in official.context-guardian (or whichever plugin wins the capability).
func (h *Handler) evaluateContextGuardian(s *managedACPSession, used, window uint64, phase string) {
	if h.env.KernelURL == "" || s == nil || !s.usesContextGuardian() || isInternalProbeConvID(s.conversationID) {
		return
	}
	if !s.guardianEvalRunning.CompareAndSwap(false, true) {
		return
	}
	s.mu.Lock()
	fact := contextguardian.UsageFact{
		ConversationID:       s.conversationID,
		RuntimeID:            s.runtimeID,
		BaseRuntimeID:        s.baseRuntimeID,
		UsedTokens:           used,
		WindowTokens:         window,
		TurnActive:           s.activeTurn != nil,
		Compacting:           s.compacting,
		LastCompactionUnixMs: s.guardianCompactedAt,
		Phase:                phase,
		MeasuredAtUnixMs:     time.Now().UnixMilli(),
	}
	s.mu.Unlock()
	go func() {
		defer s.guardianEvalRunning.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		raw, _ := json.Marshal(fact)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.env.KernelURL, "/")+contextguardian.EvaluatePath, bytes.NewReader(raw))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := h.env.CapabilityClient(contextguardian.Capability).Do(req)
		if err != nil {
			s.noteContextGuardianProblem("上下文守护插件不可达：" + err.Error())
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusServiceUnavailable {
			if bytes.Contains(body, []byte("capability provider unavailable")) || bytes.Contains(body, []byte("no provider")) {
				return // plugin not installed/enabled: the optional feature itself is absent, not a hidden fallback
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			s.noteContextGuardianProblem("上下文守护插件评估失败（HTTP " + resp.Status + "）：" + strings.TrimSpace(string(body)))
			return
		}
		var decision contextguardian.Decision
		if err := json.Unmarshal(body, &decision); err != nil {
			s.noteContextGuardianProblem("上下文守护插件返回了无法解析的决策：" + err.Error())
			return
		}
		if text := strings.TrimSpace(decision.ReminderText); text != "" {
			s.addContextGuardianReminder(text)
		}
	}()
}

func (s *managedACPSession) addContextGuardianReminder(text string) {
	s.mu.Lock()
	s.guardianReminder = text
	s.mu.Unlock()
}

func (s *managedACPSession) drainContextGuardianReminder() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := s.guardianReminder
	s.guardianReminder = ""
	return text
}

// noteContextGuardianProblem makes a broken installed plugin visible to the next agent turn instead of silently
// losing compression protection. A plugin that is simply absent produces no note.
func (s *managedACPSession) noteContextGuardianProblem(problem string) {
	problem = strings.TrimSpace(problem)
	if problem == "" {
		return
	}
	s.addContextGuardianReminder("<vantaloom_context_guardian_error>\n" + problem + "\n</vantaloom_context_guardian_error>")
}
