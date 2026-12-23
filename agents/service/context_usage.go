package service

import (
	"context"
	"encoding/json"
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
	var segsJSON string
	if meta != nil {
		if rawSegs, ok := meta["segments"]; ok && rawSegs != nil {
			if b, err := json.Marshal(rawSegs); err == nil && string(b) != "null" && string(b) != "[]" {
				segsJSON = string(b)
			}
		}
	}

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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	updReq := &conversationsv1.UpdateConversationRequest{
		Meta:              &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:    s.conversationID,
		ContextUsedTokens: &used,
	}
	if finalWin > 0 || unknown {
		updReq.ContextWindowTokens = &finalWin
	}
	if segsJSON != "" {
		updReq.ContextSegmentsJson = &segsJSON
	}
	_, _ = s.host.convClient.UpdateConversation(ctx, connect.NewRequest(updReq))
	s.host.evaluateContextGuardian(s, used, finalWin, "usage")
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
