package service

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// A conversation no turn ever ran in (made by vantaloom_session_create or a fork) has no mode on record, and the
// message that wakes it starts a turn without one: that turn, and an unknown mode, run in approval mode. The harness
// used to let every command of such a turn through.
func TestATurnWithoutAKnownModeIsInApprovalMode(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := agentTestContext(t)
	ws := t.TempDir()
	for name, c := range map[string]struct {
		ctx        context.Context
		mode, want string
	}{
		"woken, none on record": {hostStartedTurn(ctx), "", "acceptEdits"},
		"unknown":               {ctx, "manual", "acceptEdits"},
		"auto":                  {ctx, "auto", "auto"},
		"unrestricted":          {ctx, "unrestricted", "unrestricted"},
	} {
		conv := "conv-mode-" + c.mode
		if _, err := h.StartTurn(c.ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: conv, RoundId: "r-1", RuntimeId: "claude-code", PromptText: "first", ModeId: c.mode,
			WorkspaceRoots: []string{ws}, CustomCommand: helperCommand("stderr_per_turn"), WaitUntilComplete: true,
		})); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rec.mu.Lock()
		recorded := rec.activeSettings[conv][1]
		rec.mu.Unlock()
		if recorded != c.want {
			t.Errorf("%s: the conversation records mode %q, want %q", name, recorded, c.want)
		}
		// A background task that calls a tool after the turn is still under that mode.
		if mode, _, _ := h.activeTurnInfo(conv); mode != c.want {
			t.Errorf("%s: a tool call after the turn runs in %q, want %q", name, mode, c.want)
		}
	}
}

func TestOnlyNamedModesSkipApprovalMode(t *testing.T) {
	for in, want := range map[string]string{
		"": "acceptEdits", " ": "acceptEdits", "manual": "acceptEdits", "default": "acceptEdits",
		"acceptEdits": "acceptEdits", "approval": "approval", "auto": "auto", "bypassPermissions": "bypassPermissions",
	} {
		if got := turnPermissionMode(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
