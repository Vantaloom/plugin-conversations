package service

import (
	"testing"

	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
)

func TestGatewayRetriesForModel(t *testing.T) {
	s := &mgv1.RetrySettings{Global: &mgv1.RetryPolicy{}, Overrides: []*mgv1.RetryPolicyOverride{
		{ChannelId: "a", ModelId: "m", Policy: &mgv1.RetryPolicy{MaxRetries: 2}},
		{ChannelId: "b", ModelId: "m", Policy: &mgv1.RetryPolicy{}},
	}}
	for model, want := range map[string]bool{"a::m": true, "b::m": true, "a::other": false, "m": false} {
		if got := gatewayRetriesForModel(s, model); got != want {
			t.Errorf("model %q: got %v, want %v", model, got, want)
		}
	}
	s.Global.MaxRetries = 1000
	if !gatewayRetriesForModel(s, "a::other") || gatewayRetriesForModel(nil, "a::m") {
		t.Fatal("global or absent retry policy")
	}
}
