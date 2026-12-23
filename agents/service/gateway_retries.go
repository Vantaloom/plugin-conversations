package service

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
	"vantaloom.dev/sdk/go/acp"
)

// Policy is selected per turn. A session can outlive a model or settings change.
func (s *managedACPSession) gatewayRetriesHTTP(ctx context.Context, model string) bool {
	if s.trackMode != acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY || s.host.gatewayClient == nil {
		return false
	}
	s.mu.Lock()
	optedIn := s.agentCaps != nil && s.agentCaps.Meta[acp.AgentMetaGatewayRetries] == true
	s.mu.Unlock()
	if !optedIn || model == "" || model == "default" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := s.host.gatewayClient.ListModelChannels(ctx, connect.NewRequest(&mgv1.ListModelChannelsRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"},
	}))
	if err != nil {
		// Without a policy snapshot the adapter keeps its normal behaviour.
		return false
	}
	return gatewayRetriesForModel(res.Msg.GetRetrySettings(), model)
}

func gatewayRetriesForModel(settings *mgv1.RetrySettings, model string) bool {
	channel, name, qualified := strings.Cut(model, "::")
	if qualified {
		for _, override := range settings.GetOverrides() {
			if override.GetChannelId() == channel && override.GetModelId() == name {
				// Explicit zero is also a user-selected retry limit.
				return override.GetPolicy() != nil
			}
		}
	}
	p := settings.GetGlobal()
	return p.GetMaxRetries() > 0 || len(p.GetNeverRetry()) > 0
}
