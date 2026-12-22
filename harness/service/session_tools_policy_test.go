package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

// L55: core.orchestration declares the tools that change the user's sessions (fork / create / rename / archive)
// SYSTEM_EXEC, and this gate is what asks the user: approval mode asks, unrestricted mode lets them through, and an
// approval the user already gave to the agent's own permission request for that call is not asked again.
func TestSessionChangingToolsAskInApprovalMode(t *testing.T) {
	h, err := NewHandler(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	def := harness.ToolDefinition{Name: "vantaloom_session_rename", RiskLevel: security.RiskSystemExec, OwnerPluginID: "core.orchestration"}
	call := func(mode string) security.Decision {
		dec, _ := h.evaluateToolPolicy(ctx, def, harness.InvokeRequest{
			ConversationID: "conv-a", ToolName: def.Name, Arguments: json.RawMessage(`{"title":"新名字"}`), ModeID: mode,
		})
		return dec
	}
	if got := call("acceptEdits"); got != security.DecisionAskOnce {
		t.Fatalf("approval mode: %v, want ask", got)
	}
	if got := call("unrestricted"); got != security.DecisionAllow {
		t.Fatalf("unrestricted mode: %v, want allow", got)
	}
	h.grants.RecordGrant("conv-a", "any", "*", false, time.Minute)
	if got := call("acceptEdits"); got != security.DecisionAllow {
		t.Fatalf("after the agent's own permission request was approved: %v, want allow", got)
	}
	if got := call("acceptEdits"); got != security.DecisionAskOnce {
		t.Fatalf("a one-time approval is used up: %v, want ask", got)
	}
}
