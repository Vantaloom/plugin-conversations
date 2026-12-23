package service

import (
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// After the user interrupts a turn, finalizeTurn closes it at once and closes the tool calls still running with no
// output: as stopped (tool phase "stopped", status done — nothing failed; Claude Code shows them as interrupted), or
// as failed when a crash or an error cut them. The agent's real results for those calls (the interrupted command's
// output, a "cancelled" status, a result that was already in flight) can still arrive a moment later. They used to
// be dropped by the turn fence; now they patch their own event so the row shows what actually happened — a call the
// user stopped stays stopped (the agent reporting it as failed is the interruption itself).
// This only updates the transcript display — it never starts or resumes a turn.

const (
	maxClosedTools = 256
	// toolPhaseStopped marks a tool call cut by the user's stop (the workbench shows it as stopped, not failed).
	toolPhaseStopped = "stopped"
)

// closeDanglingTool is the patch that closes a tool call its turn left open.
func closeDanglingTool(convID string, tc *trackedToolEvent) *conversationsv1.PatchConversationEventRequest {
	durMs := uint64(time.Since(tc.startedAt).Milliseconds())
	status := "failed"
	patch := &conversationsv1.PatchConversationEventRequest{
		ConversationId: convID,
		EventId:        tc.eventID,
		DurationMs:     &durMs,
		FinalFlush:     true,
	}
	if tc.stoppedByUser {
		status = "done"
		phase := toolPhaseStopped
		patch.ToolPhase = &phase
	}
	patch.Status = &status
	return patch
}

// rememberClosedTool keeps a tool call the turn left open so a late update can still find its event.
// Caller holds s.mu.
func (s *managedACPSession) rememberClosedTool(toolCallID string, tc *trackedToolEvent) {
	if toolCallID == "" || tc == nil {
		return
	}
	if s.closedTools == nil {
		s.closedTools = make(map[string]*trackedToolEvent)
	}
	if len(s.closedTools) >= maxClosedTools {
		for id := range s.closedTools {
			delete(s.closedTools, id)
			if len(s.closedTools) < maxClosedTools/2 {
				break
			}
		}
	}
	s.closedTools[toolCallID] = tc
}

// takeClosedTool returns the closed tool call `toolCallID` belongs to, if any. Caller holds s.mu.
func (s *managedACPSession) closedTool(toolCallID string) (*trackedToolEvent, bool) {
	tc, ok := s.closedTools[toolCallID]
	return tc, ok
}

// patchLateToolUpdate applies a tool update that arrived after its turn was closed to that call's event.
func (s *managedACPSession) patchLateToolUpdate(tc *trackedToolEvent, u acp.NormalizedUpdate) {
	s.mu.Lock()
	rawIn := extractNonNullRawJSON(u.RawInput)
	prevInput := tc.rawInput
	if rawIn != "" {
		tc.rawInput = rawIn
	}
	durMs := uint64(time.Since(tc.startedAt).Milliseconds())
	assim := harness.AssimilateToolUpdateWithProfile(s.effectiveToolProfile(), u, tc.toolName, tc.acpKind, prevInput, tc.startedAtUnixMs, durMs, s.workspaceRoot, s.workspaceRoots)
	if assim.Title != "" {
		tc.title = assim.Title
	}
	status := tc.status
	if u.Status != "" {
		status = mapACPStatusToFlow(u.Status)
		tc.status = status
	}
	if tc.stoppedByUser && status == "failed" {
		status = "done" // the user's stop, reported back by the agent: still stopped, not failed
	}
	evID, title, storedInput := tc.eventID, tc.title, tc.rawInput
	final := status == "done" || status == "failed"
	// The turn is over and its mode with it: only what was noted for the call itself.
	tc.trail = s.rowTrail(tc.trail, u.ToolCallID, tc.toolName, storedInput, "", assim, false)
	trail := tc.trail
	if final {
		delete(s.closedTools, u.ToolCallID)
	}
	s.mu.Unlock()

	payloadJSON := withApprovalTrail(assim.BuildPayloadJSON(u.ToolCallID, s.runtimeID, trackModeLabel(s.trackMode), storedInput), trail)
	patch := &conversationsv1.PatchConversationEventRequest{
		ConversationId: s.conversationID,
		EventId:        evID,
		Title:          &title,
		Status:         &status,
		DurationMs:     &durMs,
		FinalFlush:     final,
	}
	if assim.Detail != "" {
		inline := truncateInline(assim.Detail, 2048)
		patch.Detail = &inline
		patch.RawOutput = &assim.Detail
	}
	if payloadJSON != "" {
		patch.PayloadJson = &payloadJSON
	}
	s.host.patchConvEvent(patch)
}
