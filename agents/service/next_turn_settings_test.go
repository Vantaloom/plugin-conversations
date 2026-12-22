package service

import (
	"path/filepath"
	"testing"
)

// R10: the composer's picks for the next turn outlive acp-host restarting (the page does not push them again).
func TestNextTurnSettingsSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "next-turn-settings.json")
	n, err := openNextTurnSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.set("c-1", turnSettings{modelID: "m-b", modeID: "acceptEdits", effort: "high"}); err != nil {
		t.Fatal(err)
	}

	again, err := openNextTurnSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := again.peek("c-1")
	if !ok || got != (turnSettings{modelID: "m-b", modeID: "acceptEdits", effort: "high"}) {
		t.Fatalf("after a restart: %+v %v", got, ok)
	}
	if err := again.clear("c-1"); err != nil {
		t.Fatal(err)
	}
	third, err := openNextTurnSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := third.peek("c-1"); ok {
		t.Fatal("spent picks came back after a restart")
	}
}
