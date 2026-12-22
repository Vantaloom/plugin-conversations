package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/sdk/go/acp"
)

// patchRecorder records PatchConversationEvent calls; any other method panics (nil embedded interface).
type patchRecorder struct {
	conversationsv1connect.ConversationsServiceClient
	mu      sync.Mutex
	patches []*conversationsv1.PatchConversationEventRequest
}

func (p *patchRecorder) PatchConversationEvent(_ context.Context, req *connect.Request[conversationsv1.PatchConversationEventRequest]) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.patches = append(p.patches, req.Msg)
	return connect.NewResponse(&conversationsv1.PatchConversationEventResponse{}), nil
}

func TestLateToolUpdateAfterInterruptPatchesItsRow(t *testing.T) {
	rec := &patchRecorder{}
	s := &managedACPSession{host: &Handler{convClient: rec}, conversationID: "conv-1"}
	s.mu.Lock()
	s.rememberClosedTool("call-1", &trackedToolEvent{
		eventID: "ev-1", kind: "tool", toolName: "vantaloom_exec", status: "running",
		title: "npm test", startedAt: time.Now().Add(-2 * time.Second), startedAtUnixMs: time.Now().Add(-2 * time.Second).UnixMilli(),
	})
	s.mu.Unlock()

	// No active turn (the user interrupted): an update for an unknown call is still fenced off …
	s.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "tool_call_update", ToolCallID: "call-other", Status: "completed"})
	if len(rec.patches) != 0 {
		t.Fatalf("an unknown late update must be dropped, got %d patches", len(rec.patches))
	}

	// … but the interrupted call's own result patches its row.
	s.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "tool_call_update", ToolCallID: "call-1", Status: "failed"})
	if len(rec.patches) != 1 {
		t.Fatalf("want one patch for the late result, got %d", len(rec.patches))
	}
	got := rec.patches[0]
	if got.GetEventId() != "ev-1" || got.GetStatus() != "failed" || !got.GetFinalFlush() {
		t.Fatalf("unexpected patch: event=%q status=%q final=%v", got.GetEventId(), got.GetStatus(), got.GetFinalFlush())
	}

	// A final result closes the call: later stray updates for it are fenced again.
	s.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "tool_call_update", ToolCallID: "call-1", Status: "completed"})
	if len(rec.patches) != 1 {
		t.Fatalf("updates after the final one must be dropped, got %d patches", len(rec.patches))
	}
}

// A tool call cut by the user's stop ends as stopped (status done, phase stopped) — not failed; one cut by a crash
// or an error ends as failed. The agent later reporting the stopped call as failed keeps it stopped.
func TestToolCallsCutByAUserStopEndStopped(t *testing.T) {
	rec := &patchRecorder{}
	s := &managedACPSession{host: &Handler{convClient: rec}, conversationID: "conv-1"}
	stopped := &trackedToolEvent{eventID: "ev-stop", kind: "tool", toolName: "spawn_subagent", status: "running", startedAt: time.Now(), stoppedByUser: true}
	crashed := &trackedToolEvent{eventID: "ev-crash", kind: "tool", toolName: "Bash", status: "running", startedAt: time.Now()}

	if p := closeDanglingTool("conv-1", stopped); p.GetStatus() != "done" || p.GetToolPhase() != toolPhaseStopped || !p.GetFinalFlush() {
		t.Fatalf("stopped call closed as status=%q phase=%q", p.GetStatus(), p.GetToolPhase())
	}
	if p := closeDanglingTool("conv-1", crashed); p.GetStatus() != "failed" || p.ToolPhase != nil {
		t.Fatalf("crashed call closed as status=%q phase=%v", p.GetStatus(), p.ToolPhase)
	}

	s.mu.Lock()
	s.rememberClosedTool("call-stop", stopped)
	s.mu.Unlock()
	s.handleSessionUpdate(acp.NormalizedUpdate{UpdateKind: "tool_call_update", ToolCallID: "call-stop", Status: "failed"})
	if len(rec.patches) != 1 || rec.patches[0].GetStatus() != "done" {
		t.Fatalf("the agent's late 'failed' for a stopped call must keep it stopped: %+v", rec.patches)
	}
}

func TestClosedToolsAreBounded(t *testing.T) {
	s := &managedACPSession{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range maxClosedTools * 3 {
		s.rememberClosedTool(string(rune('a'+i%26))+time.Duration(i).String(), &trackedToolEvent{eventID: "ev"})
	}
	if n := len(s.closedTools); n > maxClosedTools {
		t.Fatalf("closedTools grew to %d (cap %d)", n, maxClosedTools)
	}
}
