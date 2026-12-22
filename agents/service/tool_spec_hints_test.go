package service

import (
	"encoding/json"
	"testing"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/acp"
)

// H6: harness tools carry read-only / destructive hints (both explicit — MCP defaults destructiveHint to true), and
// the ones the model should always see carry `_meta["anthropic/alwaysLoad"]` so Claude Code does not hide them.
func TestHarnessToolSpecHintsAndAlwaysLoad(t *testing.T) {
	read := harnessToolSpec(&harnessv1.CapabilityToolDescriptor{Name: "vantaloom_whoami", ReadOnly: true, AlwaysLoad: true}, json.RawMessage(`{}`))
	if !read.Annotations.ReadOnlyHint || read.Annotations.DestructiveHint || read.Meta[acp.MetaAlwaysLoad] != true {
		t.Fatalf("read-only always-load tool: %+v %+v", read.Annotations, read.Meta)
	}
	write := harnessToolSpec(&harnessv1.CapabilityToolDescriptor{Name: "vantaloom_write_file", RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_WORKSPACE_WRITE}, json.RawMessage(`{}`))
	if write.Annotations.ReadOnlyHint || write.Annotations.DestructiveHint || write.Meta != nil {
		t.Fatalf("write tool: %+v %+v", write.Annotations, write.Meta)
	}
	raw, _ := json.Marshal(write)
	var back map[string]any
	_ = json.Unmarshal(raw, &back)
	ann, _ := back["annotations"].(map[string]any)
	if v, ok := ann["destructiveHint"]; !ok || v != false {
		t.Fatalf("destructiveHint must be sent explicitly: %s", raw)
	}
	kill := harnessToolSpec(&harnessv1.CapabilityToolDescriptor{Name: "vantaloom_process_kill", RiskLevel: harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_DESTRUCTIVE}, json.RawMessage(`{}`))
	if !kill.Annotations.DestructiveHint {
		t.Fatal("destructive tool")
	}
}
