package service

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp"
)

// TestHelperChattyAgent is an ACP agent that never stops writing to stdout once its first turn is over
// (think of an agent streaming logs or heartbeats), so whenever the host stops reading there is output in flight.
func TestHelperChattyAgent(t *testing.T) {
	if os.Getenv("VTL_TEST_CHATTY_AGENT") != "1" {
		return
	}
	peer := acp.NewPeer(os.Stdin, os.Stdout)
	peer.Handle(acp.MethodInitialize, func(_ context.Context, _ json.RawMessage) (any, error) {
		return acp.InitializeResult{
			ProtocolVersion: acp.V1ProtocolVersion(),
			AgentInfo:       acp.PeerInfo{Name: "chatty", Version: "1.0.0"},
			AgentCapabilities: &acp.AgentCapabilities{
				SessionCapabilities: map[string]any{"close": map[string]any{}},
			},
		}, nil
	})
	peer.Handle(acp.MethodSessionNew, func(_ context.Context, _ json.RawMessage) (any, error) {
		return acp.SessionNewResult{SessionID: "sess-chatty"}, nil
	})
	peer.Handle(acp.MethodSessionClose, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	peer.Handle(acp.MethodSessionPrompt, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p acp.SessionPromptParams
		_ = json.Unmarshal(raw, &p)
		_ = peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": p.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock("ok")}})
		go func() {
			for {
				if err := peer.Notify("_test/heartbeat", map[string]any{"pad": "0123456789abcdef0123456789abcdef"}); err != nil {
					return
				}
			}
		}()
		return acp.SessionPromptResult{StopReason: "end_turn"}, nil
	})
	_ = peer.Serve(context.Background())
	os.Exit(0)
}

// Closing a session must return even when the agent still has output in flight: once the host stops reading
// the protocol stream, whatever the agent wrote is discarded rather than left blocking the process' output
// copier, which `proc` waits for before it reports the process gone (KillTree / Wait).
func TestCloseSessionReturnsWhileAgentOutputIsInFlight(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()

	ctx := agentTestContext(t)
	if _, err := h.StartTurn(ctx, connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "conv-chatty",
		RoundId:        "round-chatty",
		RuntimeId:      "claude-code",
		PromptText:     "hello",
		WorkspaceRoots: []string{t.TempDir()},
		CustomCommand: &acphostv1.CustomRuntimeCommand{
			Path: os.Args[0],
			Args: []string{"-test.run=^TestHelperChattyAgent$"},
			Env:  map[string]string{"VTL_TEST_CHATTY_AGENT": "1"},
		},
		WaitUntilComplete: true,
	})); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	closed := make(chan error, 1)
	go func() {
		_, err := h.CloseSession(ctx, connect.NewRequest(&acphostv1.CloseSessionRequest{ConversationId: "conv-chatty"}))
		closed <- err
	}()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("CloseSession: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("CloseSession did not return within 20s: the agent's unread stdout blocked the process teardown")
	}
}
