package service

import (
	"context"
	"errors"
	"log"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

func (s *managedACPSession) takePendingHandoffPreamble() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pendingHandoffPreamble
	s.pendingHandoffPreamble = ""
	return p
}

func (s *managedACPSession) isClosed() bool {
	s.mu.Lock()
	c := s.closed
	s.mu.Unlock()
	return c
}

func (s *managedACPSession) onProcessExited() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	var activeSeq uint64
	hasActive := s.activeTurn != nil
	if hasActive {
		activeSeq = s.activeTurn.seq
	}
	s.mu.Unlock()

	if hasActive {
		s.finalizeTurn(activeSeq, errors.New("acp child process exited unexpectedly"))
	}
	s.host.removeDeadSession(s.conversationID, s)
}

func (s *managedACPSession) closeNow() {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	acpSID := s.acpSessionID
	if s.activeTurn != nil && s.activeTurn.cancelPrompt != nil {
		s.activeTurn.cancelPrompt()
	}
	cancelledApprovals := make([]*pendingApproval, 0, len(s.approvals))
	for _, ap := range s.approvals {
		select {
		case ap.decisionCh <- acp.ApprovalDecisionOutcome{Cancelled: true}:
		default:
		}
		cancelledApprovals = append(cancelledApprovals, ap)
	}
	s.approvals = make(map[string]*pendingApproval)
	s.mu.Unlock()

	failed := "failed"
	for _, ap := range cancelledApprovals {
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: s.conversationID,
			EventId:        ap.eventID,
			Status:         &failed,
			FinalFlush:     true,
		})
	}

	if acpSID != "" && s.agentCaps != nil && s.peer != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		closeDone := make(chan struct{})
		go func() {
			defer close(closeDone)
			_ = s.peer.Call(closeCtx, acp.MethodSessionClose, acp.SessionCloseParams{SessionID: acpSID}, nil)
		}()
		select {
		case <-closeDone:
		case <-closeCtx.Done():
		}
		cancel()
	}
	if s.stdinW != nil {
		_ = s.stdinW.Close()
	}
	if s.peerCancel != nil {
		s.peerCancel()
	}
	if s.mp != nil {
		_ = s.mp.GracefulStop(500 * time.Millisecond)
	}
	if s.unbindMCP != nil {
		s.unbindMCP()
	}
	if s.host.ephemeral != nil {
		if err := s.host.ephemeral.remove(s.ephemeralCleanupPaths); err != nil {
			log.Printf("[acp-host] %s: session temp dirs: %v", s.conversationID, err)
		}
	}
	if s.host.procSup != nil {
		s.host.procSup.CloseConversation(s.conversationID)
	}
	if s.host.grants != nil {
		s.host.grants.ClearConversation(s.conversationID)
	}
	s.host.approvedCalls.clearConversation(s.conversationID)
	s.host.approvalTrails.clearConversation(s.conversationID)
	s.endAllSubagentMirrors()
}

func (h *Handler) removeDeadSession(conversationID string, dead *managedACPSession) {
	h.sessMu.Lock()
	if cur := h.sessions[conversationID]; cur == dead {
		delete(h.sessions, conversationID)
	}
	h.sessMu.Unlock()
}
