package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// vantaloom_wait (Devin `wait`): a bounded pause that ends the moment something new lands in this session's inbox —
// a user interjection, mail from another session, a notice — or when the turn is stopped. Never `sleep` in a shell.

const (
	maxWaitSeconds    = 600
	waitFallbackCheck = 5 * time.Second
)

const waitDescription = "Pause for a bounded time (seconds, max 600) when you need a real time-based delay and have no better signal " +
	"(a page or service still starting, a rate limit to let pass). The wait ends early the moment something new arrives for " +
	"you — a message from your user, mail from another session, a notice — and tells you what arrived; it is cancelled if " +
	"your turn is stopped. Prefer this to `sleep` in a shell. Do NOT use it to space out your own tool calls. Do NOT use it to " +
	"wait for a background command (it reports back by itself; or read it with vantaloom_process_output), for a sub-agent " +
	"(its end is reported to you), or for another session (send with notify_on_response: true and end your turn), and never " +
	"to wait for your user: if you have nothing else to do, end your turn instead. `reason`: at most 10 words, why you wait."

type inboxWaiter struct {
	known   map[string]bool // inbox items there when the wait began
	arrived chan *conversationsv1.QueuedPromptItem
}

type inboxWaiters struct {
	mu     sync.Mutex
	byConv map[string]map[*inboxWaiter]bool
}

func newInboxWaiters() *inboxWaiters {
	return &inboxWaiters{byConv: map[string]map[*inboxWaiter]bool{}}
}

func (r *inboxWaiters) add(conv string, queued []*conversationsv1.QueuedPromptItem) (*inboxWaiter, func()) {
	w := &inboxWaiter{known: map[string]bool{}, arrived: make(chan *conversationsv1.QueuedPromptItem, 1)}
	for _, it := range queued {
		w.known[it.GetId()] = true
	}
	r.mu.Lock()
	if r.byConv[conv] == nil {
		r.byConv[conv] = map[*inboxWaiter]bool{}
	}
	r.byConv[conv][w] = true
	r.mu.Unlock()
	return w, func() {
		r.mu.Lock()
		delete(r.byConv[conv], w)
		if len(r.byConv[conv]) == 0 {
			delete(r.byConv, conv)
		}
		r.mu.Unlock()
	}
}

// onQueue takes a conversation's current inbox (directory stream or the fallback check).
func (r *inboxWaiters) onQueue(conv string, queued []*conversationsv1.QueuedPromptItem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for w := range r.byConv[conv] {
		if it := w.firstNew(queued); it != nil {
			select {
			case w.arrived <- it:
			default:
			}
		}
	}
}

// firstNew is the first inbox item that reaches the agent by itself (interjection or notice) and was not there before.
// Scheduled sends wait for their own condition, so they do not end a wait.
func (w *inboxWaiter) firstNew(queued []*conversationsv1.QueuedPromptItem) *conversationsv1.QueuedPromptItem {
	for _, it := range queued {
		if k := it.GetKind(); (k == "interjection" || k == "notice") && !w.known[it.GetId()] {
			return it
		}
	}
	return nil
}

func describeArrival(it *conversationsv1.QueuedPromptItem) string {
	label := strings.TrimSpace(it.GetSourceLabel())
	switch {
	case it.GetKind() == "interjection":
		return "a message from your user"
	case it.GetSource() == sourceAgentMail && label != "":
		return fmt.Sprintf("a message from the session %q", label)
	case label != "":
		return fmt.Sprintf("a notice (%s)", label)
	default:
		return "a notice"
	}
}

func (h *Handler) runWait(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		Seconds float64 `json:"seconds"`
		Reason  string  `json:"reason"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if p.Seconds <= 0 {
		return "", fmt.Errorf("seconds must be positive (at most %d)", maxWaitSeconds)
	}
	d := time.Duration(min(p.Seconds, maxWaitSeconds) * float64(time.Second))
	_, queued, err := lookupSession(ctx, h.store, caller)
	if err != nil {
		return "", fmt.Errorf("read this session's inbox: %w", err)
	}
	w, done := h.waiters.add(caller, queued)
	defer done()

	start := h.now()
	timer := time.NewTimer(d)
	defer timer.Stop()
	check := time.NewTicker(waitFallbackCheck)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("wait cancelled after %s (the turn was stopped)", h.now().Sub(start).Round(time.Second))
		case <-timer.C:
			return fmt.Sprintf("Waited %s; nothing new arrived for you.", d.Round(time.Second)), nil
		case it := <-w.arrived:
			return fmt.Sprintf("Wait ended after %s: %s arrived for you. It is handed to you at your next step.",
				h.now().Sub(start).Round(time.Second), describeArrival(it)), nil
		case <-check.C:
			// The directory stream may be reconnecting: look at the inbox directly.
			if _, q, err := lookupSession(ctx, h.store, caller); err == nil {
				if it := w.firstNew(q); it != nil {
					return fmt.Sprintf("Wait ended after %s: %s arrived for you. It is handed to you at your next step.",
						h.now().Sub(start).Round(time.Second), describeArrival(it)), nil
				}
			}
		}
	}
}
