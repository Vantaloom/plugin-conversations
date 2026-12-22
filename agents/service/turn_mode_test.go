package service

import (
	"context"
	"io"
	"testing"
	"time"

	"vantaloom.dev/sdk/go/acp"
)

func TestSplitTurnModeStripsAnnouncedPlanCommand(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-plan", false)
	sess.runtimeID = "vantaloom"
	sess.recordAgentCommands([]acp.AvailableCommand{{Name: "compact"}, acp.PlanTurnCommand()})

	text, meta, err := sess.splitTurnMode("/plan 把登录页改成两栏\n细节见附件", false)
	if err != nil || text != "把登录页改成两栏\n细节见附件" || acp.PromptTurnMode(meta) != acp.TurnModePlan {
		t.Fatalf("plan = %q %v %v", text, meta, err)
	}
	for _, plain := range []string{"/compact", "/planning 不是命令", "先说明 /plan 不在开头", "/review x"} {
		got, meta, err := sess.splitTurnMode(plain, false)
		if err != nil || got != plain || meta != nil {
			t.Fatalf("%q -> %q %v %v", plain, got, meta, err)
		}
	}
	if _, _, err := sess.splitTurnMode("/plan   ", false); err == nil {
		t.Fatal("an empty /plan must be refused")
	}
	if text, meta, err := sess.splitTurnMode("/plan", true); err != nil || text != "" || meta == nil {
		t.Fatalf("/plan with attachments = %q %v %v", text, meta, err)
	}

	// Another conversation of the same agent, before its own agent announced anything: the agent's last list counts.
	cold := fakeLiveSession(h, "c-cold", false)
	cold.runtimeID = "vantaloom"
	if _, meta, _ := cold.splitTurnMode("/plan 做个计划", false); acp.PromptTurnMode(meta) != acp.TurnModePlan {
		t.Fatalf("cached commands not used: %v", meta)
	}
}

func TestSplitTurnModeLeavesAgentsOwnPlanAlone(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-agy", false)
	sess.runtimeID = "antigravity"
	sess.recordAgentCommands([]acp.AvailableCommand{{Name: "plan", Description: "agy plan"}})

	text, meta, err := sess.splitTurnMode("/plan 写个脚本", false)
	if err != nil || text != "/plan 写个脚本" || meta != nil {
		t.Fatalf("agent's own /plan changed: %q %v %v", text, meta, err)
	}
}

func TestSwitchModePermissionIsNeverAutoApproved(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	sess := fakeLiveSession(h, "c-exit-plan", true)
	inR, _ := io.Pipe()
	_, outW := io.Pipe()
	sess.peer = acp.NewPeer(inR, outW)
	sess.activeTurn.modeID = "unrestricted"
	opts := []acp.PermissionOption{{OptionID: "allow_once", Kind: "allow_once"}, {OptionID: "reject_once", Kind: "reject_once"}}

	quick, err := sess.handlePermissionRequest(context.Background(), acp.RequestPermissionParams{
		ToolCall: acp.PermissionToolCall{ToolCallID: "t1", Title: "Bash", Kind: "execute"},
		Options:  opts,
	})
	if err != nil || quick.Outcome.OptionID != "allow_once" {
		t.Fatalf("bypass mode should auto-approve a command: %+v %v", quick, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	res, err := sess.handlePermissionRequest(ctx, acp.RequestPermissionParams{
		ToolCall: acp.PermissionToolCall{ToolCallID: "t2", Title: "ExitPlanMode", Kind: "switch_mode"},
		Options:  opts,
	})
	if err != nil || res.Outcome.Outcome != "cancelled" {
		t.Fatalf("ExitPlanMode must wait for the user: %+v %v", res, err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	asked := false
	for _, ev := range rec.eventsByConv["c-exit-plan"] {
		if ev.GetKind() == "approval" && ev.GetTitle() == "ExitPlanMode" {
			asked = true
		}
	}
	if !asked {
		t.Fatal("no approval card for ExitPlanMode")
	}
}
