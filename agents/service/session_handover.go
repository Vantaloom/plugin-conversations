package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// A conversation has one agent process at a time: the next one uses the files of the last (Codex's home, the session
// Claude Code and Pi go on with), which that one keeps open and may still be writing until it has exited.

// lastAgentExitTimeout is longer than closing one takes at worst (closeForRestart, closeNow, KillTree).
const lastAgentExitTimeout = 15 * time.Second

// retireLocked takes a conversation's agent out of service; whoever calls it closes it too. Under sessMu.
func (h *Handler) retireLocked(sess *managedACPSession) {
	if h.sessions[sess.conversationID] == sess {
		delete(h.sessions, sess.conversationID)
	}
	if sess.mp == nil {
		return
	}
	if h.retired == nil {
		h.retired = map[string][]<-chan struct{}{}
	}
	h.retired[sess.conversationID] = append(h.retired[sess.conversationID], sess.mp.Done())
}

// awaitRetired returns once the conversation's earlier agent processes have exited.
func (h *Handler) awaitRetired(ctx context.Context, convID string) error {
	h.sessMu.Lock()
	leaving := slices.Clone(h.retired[convID])
	if cur := h.sessions[convID]; cur != nil && cur.mp != nil && cur.isClosed() {
		leaving = append(leaving, cur.mp.Done())
	}
	h.sessMu.Unlock()
	late := time.NewTimer(lastAgentExitTimeout)
	defer late.Stop()
	for _, done := range leaving {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		case <-late.C:
			return errors.New("上一个智能体进程还没有退出，稍后再试")
		}
	}
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	rest := slices.DeleteFunc(h.retired[convID], func(done <-chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	if len(rest) == 0 {
		delete(h.retired, convID)
	} else {
		h.retired[convID] = rest
	}
	return nil
}

// closeAllForRestart closes retired sessions side by side: the next turn of each waits for its own.
func (h *Handler) closeAllForRestart(sessions []*managedACPSession, why string) {
	var wg sync.WaitGroup
	for _, sess := range sessions {
		wg.Go(func() { h.closeForRestart(sess, why) })
	}
	wg.Wait()
}
