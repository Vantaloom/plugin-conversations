package service

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func isInternalProbeConvID(convID string) bool {
	return strings.HasPrefix(convID, "_probe_") || strings.HasPrefix(convID, "_quota_")
}

func (s *managedACPSession) getLastContextUsed() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastContextUsed
}

func (s *managedACPSession) recordMeasuredContextUsage(used uint64, size uint64, meta map[string]any) {
	if used == 0 || isInternalProbeConvID(s.conversationID) {
		return
	}
	segsJSON := contextSegmentsJSON(meta)
	unknown, _ := meta["contextWindowUnknown"].(bool)
	s.mu.Lock()
	if size == 0 && !unknown {
		size = s.lastContextWindow
	}
	// F8: the window is what the agent reports (Claude Code's result frames and context report, Codex's token usage,
	// agy's usage_update, the Vantaloom agent from the gateway channel) — never a guess from the model's name or the
	// agent; until it reports one the window is unknown (0) and the ring shows no ratio.
	changed := used != s.lastContextUsed || size != s.lastContextWindow || (segsJSON != "" && segsJSON != s.lastContextSegmentsJSON)
	s.lastContextUsed = used
	s.lastContextWindow = size
	if segsJSON != "" {
		s.lastContextSegmentsJSON = segsJSON
	} else {
		segsJSON = s.lastContextSegmentsJSON
	}
	finalWin := s.lastContextWindow
	s.mu.Unlock()

	if !changed || s.host.convClient == nil {
		return
	}
	s.host.writeContextUsage(s.conversationID, used, finalWin, unknown, segsJSON)
	s.host.evaluateContextGuardian(s, used, finalWin, "usage")
}

func contextSegmentsJSON(meta map[string]any) string {
	rawSegs, ok := meta["segments"]
	if !ok || rawSegs == nil {
		return ""
	}
	b, err := json.Marshal(rawSegs)
	if err != nil || string(b) == "null" || string(b) == "[]" {
		return ""
	}
	return string(b)
}

// writeContextUsage puts a measured usage on the conversation. A window of 0 is written only when the agent said it
// does not know it; otherwise the one the conversation has stays.
func (h *Handler) writeContextUsage(convID string, used, window uint64, windowUnknown bool, segmentsJSON string) {
	if h.convClient == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req := &conversationsv1.UpdateConversationRequest{
		Meta:              &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:    convID,
		ContextUsedTokens: &used,
	}
	if window > 0 || windowUnknown {
		req.ContextWindowTokens = &window
	}
	if segmentsJSON != "" {
		req.ContextSegmentsJson = &segmentsJSON
	}
	if _, err := h.convClient.UpdateConversation(ctx, connect.NewRequest(req)); err != nil {
		log.Printf("[acp-host] context usage of %s: %v", convID, err)
	}
}

// forgetMeasuredContextUsage: the context was just compacted or rolled back and the agent measured no new size, so the
// old figure is wrong and there is no right one yet — it is 0 (unknown) until the next request reports a measured value.
func (s *managedACPSession) forgetMeasuredContextUsage() {
	s.mu.Lock()
	s.lastContextUsed = 0
	s.lastContextSegmentsJSON = ""
	s.mu.Unlock()
	s.host.forgetContextUsage(s.conversationID)
}

func (h *Handler) forgetContextUsage(convID string) {
	if h.convClient == nil {
		return
	}
	zero := uint64(0)
	empty := ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:                &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:      convID,
		ContextUsedTokens:   &zero,
		ContextSegmentsJson: &empty,
	}))
}

func metaUint(meta map[string]any, key string) uint64 {
	switch v := meta[key].(type) {
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case int:
		if v > 0 {
			return uint64(v)
		}
	case uint64:
		return v
	case int64:
		if v > 0 {
			return uint64(v)
		}
	}
	return 0
}
