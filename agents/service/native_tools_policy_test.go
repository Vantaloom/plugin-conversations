package service

import (
	"testing"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// The host is the only place that decides whether a turn strips the external agent's native tools: callers (the
// workbench's StartTurn, the inbox's host-started turns) only hand over the conversation's frozen launch snapshot.

func TestResolveStripNativeToolsTruthTable(t *testing.T) {
	yes, no := true, false
	custom := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY
	official := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION
	direct := acphostv1.AgentTrackMode_AGENT_TRACK_MODE_DIRECT_ENDPOINT
	cases := []struct {
		name         string
		requested    bool
		defaultStrip *bool
		preserve     *bool
		track        acphostv1.AgentTrackMode
		want         bool
	}{
		{"gateway, keep native tools off", false, nil, &no, custom, true},
		{"gateway, keep native tools on", false, nil, &yes, custom, false},
		{"gateway, switch on beats an explicit request", true, nil, &yes, custom, false},
		{"gateway, nothing set", false, nil, nil, custom, false},
		{"gateway, agent default strips", false, &yes, nil, custom, true},
		{"gateway, explicit request (custom command path)", true, nil, nil, custom, true},
		{"official never strips", true, &yes, &no, official, false},
		{"direct never strips", true, &yes, &no, direct, false},
	}
	for _, tc := range cases {
		if got := resolveStripNativeTools(tc.requested, tc.defaultStrip, tc.preserve, tc.track); got != tc.want {
			t.Errorf("%s: strip = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A host-started turn rebuilt from the conversation record no longer carries strip_native_tools; the planner reads
// the frozen snapshot and lands where the workbench's turn lands.
func TestLaunchSettingsFromSnapshotWithoutCallerStrip(t *testing.T) {
	snapshot := func(track string, preserve bool) string {
		p := "false"
		if preserve {
			p = "true"
		}
		return `{"version":1,"runtimeId":"claude-code","baseRuntimeId":"claude-code","trackMode":"` + track +
			`","preserveNativeToolsInGateway":` + p + `}`
	}
	empty := persistedOverridesState{Overrides: map[string]persistedRuntimeOverride{}}
	cases := []struct {
		name      string
		track     acphostv1.AgentTrackMode
		launch    string
		wantStrip bool
	}{
		{"gateway, snapshot drops native tools", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, snapshot("custom", false), true},
		{"gateway, snapshot keeps native tools", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, snapshot("custom", true), false},
		{"official ignores the switch", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION, snapshot("official", false), false},
		{"no snapshot, nothing configured", acphostv1.AgentTrackMode_AGENT_TRACK_MODE_CUSTOM_GATEWAY, "", false},
	}
	for _, tc := range cases {
		req := &acphostv1.StartTurnRequest{
			ConversationId:   "conv-1",
			RuntimeId:        "claude-code",
			TrackMode:        tc.track,
			LaunchConfigJson: tc.launch,
		}
		if got := computeLaunchSettingsSnapshot(req, empty).stripNativeTools; got != tc.wantStrip {
			t.Errorf("%s: stripNativeTools = %v, want %v", tc.name, got, tc.wantStrip)
		}
	}
}
