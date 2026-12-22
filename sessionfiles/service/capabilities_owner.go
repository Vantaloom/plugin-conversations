package service

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// A sub-agent inherits everything from the conversation that dispatched it (G8, user decision 2026-12-11): its
// session-level skills, memory and MCP servers are its caller's — the capabilities/ folder resolves to the top of the
// sub-agent chain, live (a skill the caller adds, a memory a sub-agent writes, are the family's). The scratchpad,
// downloads and drafts stay the sub-agent's own. The chain never changes, so the answer is kept.

const maxSubagentDepth = 8

// capabilitiesOwner is the conversation whose capabilities/ convID uses (itself unless it is a sub-agent).
func (s *Store) capabilitiesOwner(ctx context.Context, convID string) string {
	convID = strings.TrimSpace(convID)
	if convID == "" || s.conv == nil {
		return convID
	}
	if v, ok := s.capOwners.Load(convID); ok {
		return v.(string)
	}
	owner := convID
	for i := 0; i < maxSubagentDepth; i++ {
		gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res, err := s.conv.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
			Target:         &commonv1.NodeTarget{NodeId: "local"},
			ConversationId: owner,
		}))
		cancel()
		if err != nil {
			return owner // not known (yet): its own folder; not kept, asked again next time
		}
		parent := strings.TrimSpace(res.Msg.GetConversation().GetParentConversationId())
		if parent == "" {
			break
		}
		owner = parent
	}
	s.capOwners.Store(convID, owner)
	return owner
}
