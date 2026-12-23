package service

import (
	"context"
	"strings"
	"testing"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// One adapter that does not declare host sub-agents for all its launches: the plan of a launch decides (Codex has
// them only without its own tools).
func TestTheLaunchPlanSaysWhoRunsTheSubagents(t *testing.T) {
	remoteSubagent := &harnessv1.CapabilityToolDescriptor{Name: "vantaloom_remote_subagent", CrossAgent: true, RemoteMachinesOnly: true}
	for _, host := range []bool{true, false} {
		b := strippedBrittleHost(t, "false")
		b.plan = func(d *adapterkit.LaunchDraft) { d.DispatchesHostSubagents = host }
		b.h.gatewayClient = &fakeGateway{channels: []*mgv1.ModelChannel{{
			ChannelId: "ch1", Name: "渠道 1", Enabled: true, UsableModels: []*mgv1.ChannelUsableModel{{ModelId: "small"}},
		}}}
		c := b.store.convs["c"]
		c.AllowedModelIds, c.AllowedModelsInitialized, c.SubagentModelIds = []string{"m", "ch1::small"}, true, []string{"ch1::small"}
		c.RemoteWorkspaces = []*commonv1.MachinePath{{NodeId: "node-lab", Path: "/srv/work"}}

		text := b.say("r1")
		if got := strings.Contains(text, "<vantaloom_subagent_models>"); got != host {
			t.Errorf("host sub-agents %v: told the models it may name = %v\n%s", host, got, text)
		}
		if got := strings.Contains(text, "`vantaloom_remote_subagent`"); got == host {
			t.Errorf("host sub-agents %v: pointed at vantaloom_remote_subagent = %v", host, got)
		}
		if got := b.h.liveSession("c").mountScope.offers(remoteSubagent); got == host {
			t.Errorf("host sub-agents %v: offered vantaloom_remote_subagent = %v", host, got)
		}
		// Its page says the same while the agent is not running.
		b.h.dropSession("c")
		if got := b.h.mountScopeOfRecord(context.Background(), c).offers(remoteSubagent); got == host {
			t.Errorf("host sub-agents %v, not running: listed vantaloom_remote_subagent = %v", host, got)
		}
	}
}
