package service

import (
	"fmt"
	"sync"
	"time"
)

// Two sessions answering each other forever is the failure mode of agent-to-agent mail (Devin has no guard; Claude
// Code refuses sends that outpace a target's inbox). Two sliding windows: one per sender → target pair, one per
// sender overall. A refused send is not delivered, and the agent is told to stop and tell its user.

const (
	sendWindow       = 10 * time.Minute
	maxPerPair       = 10
	maxPerSender     = 30
	maxMessageLength = 20000
)

type sendLimiter struct {
	mu       sync.Mutex
	now      func() time.Time
	byPair   map[[2]string][]time.Time
	bySender map[string][]time.Time
}

func newSendLimiter() *sendLimiter {
	return &sendLimiter{now: time.Now, byPair: map[[2]string][]time.Time{}, bySender: map[string][]time.Time{}}
}

func recent(ts []time.Time, since time.Time) []time.Time {
	out := ts[:0]
	for _, t := range ts {
		if t.After(since) {
			out = append(out, t)
		}
	}
	return out
}

// admit records a send from → to, or says why it may not go.
func (l *sendLimiter) admit(from, to string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	since := now.Add(-sendWindow)
	pair := [2]string{from, to}
	l.byPair[pair] = recent(l.byPair[pair], since)
	l.bySender[from] = recent(l.bySender[from], since)
	if n := len(l.byPair[pair]); n >= maxPerPair {
		return fmt.Errorf("too many messages to this session just now: you sent it %d in the last %d minutes, so this one was not sent. "+
			"If the two of you keep answering each other, that is a loop: stop and tell your user. Otherwise batch what remains into one message later",
			n, int(sendWindow.Minutes()))
	}
	if n := len(l.bySender[from]); n >= maxPerSender {
		return fmt.Errorf("too many messages from this session just now: %d in the last %d minutes, so this one was not sent. Stop and tell your user what you are trying to do",
			n, int(sendWindow.Minutes()))
	}
	l.byPair[pair] = append(l.byPair[pair], now)
	l.bySender[from] = append(l.bySender[from], now)
	return nil
}

// release gives a slot back when the send failed after admit (nothing was delivered).
func (l *sendLimiter) release(from, to string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	pair := [2]string{from, to}
	if ts := l.byPair[pair]; len(ts) > 0 {
		l.byPair[pair] = ts[:len(ts)-1]
	}
	if ts := l.bySender[from]; len(ts) > 0 {
		l.bySender[from] = ts[:len(ts)-1]
	}
}
