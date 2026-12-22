package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"vantaloom.dev/plugins/conversations/conversations/store"
	"vantaloom.dev/plugins/conversations/conversations/stressgen"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func main() {
	dataDir := flag.String("data-dir", "", "Target Vantaloom data directory")
	convID := flag.String("id", "pc-sidebar", "Primary stress conversation ID")
	rounds := flag.Int("rounds", 5000, "Rounds in primary conversation")
	tools := flag.Int("tools", 100, "Average tools per round")
	outputLines := flag.Int("output-lines", 80, "Max shell output lines")
	extraSessions := flag.Int("extra-sessions", 0, "Extra lightweight sessions to populate")
	fuzz := flag.Bool("fuzz", false, "Use fuzz markdown")
	flag.Parse()

	if *dataDir == "" {
		fmt.Fprintln(os.Stderr, "usage: seedstress -data-dir <dir>")
		os.Exit(2)
	}

	rootDir := filepath.Join(*dataDir, "conversations-plugin")
	eng, err := store.OpenEngine(store.Options{RootDir: rootDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "OpenEngine: %v\n", err)
		os.Exit(1)
	}
	defer eng.Close()

	t0 := time.Now()
	for i := range *extraSessions {
		sid := fmt.Sprintf("stress-sess-%05d", i)
		_, _ = eng.CreateConversation(&conversationsv1.CreateConversationRequest{
			ConversationId: sid,
			Title:          fmt.Sprintf("并发会话 #%d", i+1),
		})
	}
	time.Sleep(5 * time.Millisecond)
	totalEv, err := stressgen.SeedConversationToDisk(eng, stressgen.ScaleConfig{
		ConversationID: *convID,
		Title:          fmt.Sprintf("%d轮压测会话", *rounds),
		Rounds:         *rounds,
		ToolsPerRound:  *tools,
		OutputLines:    *outputLines,
		Fuzz:           *fuzz,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "SeedConversationToDisk: %v\n", err)
		os.Exit(1)
	}

	out, _ := json.Marshal(map[string]any{
		"ok":            true,
		"conversation":  *convID,
		"rounds":        *rounds,
		"totalEvents":   totalEv,
		"extraSessions": *extraSessions,
		"elapsedMs":     time.Since(t0).Milliseconds(),
	})
	fmt.Println(string(out))
}
