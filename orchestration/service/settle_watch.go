package service

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/node"
)

const (
	subscriptionLifetime       = 24 * time.Hour
	maxSubscriptionsPerSession = 50
	defaultSettleConfirmDelay  = 1500 * time.Millisecond
	reconcileEvery             = 30 * time.Second
	settlePollRPCTimeout       = 10 * time.Second
)

var errSessionAccessDenied = errors.New("session access denied or unauthenticated")

type subscription struct {
	Subscriber             string `json:"subscriber"`
	TargetNode             string `json:"targetNode,omitempty"`
	Target                 string `json:"target"`
	CreatedAtMs            int64  `json:"createdAtMs"`
	BaselineRounds         uint32 `json:"baselineRounds"`
	BaselineFinishedRounds uint32 `json:"baselineFinishedRounds,omitempty"`
	BaselineLastRoundID    string `json:"baselineLastRoundId,omitempty"`
	ArmedWhileIdle         bool   `json:"armedWhileIdle,omitempty"`
	WokeTarget             bool   `json:"wokeTarget,omitempty"`
	BusyObserved           bool   `json:"busyObserved"`
	Blocked                bool   `json:"blocked"`
}

type persistedSubscriptions struct {
	Subscriptions []subscription `json:"subscriptions"`
}

type targetRef struct {
	nodeID string
	id     string
}

type subKey struct {
	subscriber string
	targetNode string
	target     string
}

type settleWatch struct {
	selfID       string
	store        conversationStore
	waker        inboxWaker
	watchClient  directoryWatchClient
	file         *config.Store[persistedSubscriptions]
	now          func() time.Time
	confirmDelay time.Duration
	keepAlive    func(on bool)

	persistMu  sync.Mutex
	mu         sync.Mutex
	subs       map[subKey]*subscription
	confirming map[targetRef]bool
	aliveOn    bool

	remoteMu      sync.Mutex
	rootCtx       context.Context
	onRemoteDelta func(remoteNode string, msg *conversationsv1.WatchConversationsResponse)
	remoteStreams map[string]context.CancelFunc
}

func newSettleWatch(dataDir string, store conversationStore, waker inboxWaker, keepAlive func(bool)) (*settleWatch, error) {
	w := &settleWatch{
		selfID:        node.LocalID,
		store:         store,
		waker:         waker,
		now:           time.Now,
		confirmDelay:  defaultSettleConfirmDelay,
		keepAlive:     keepAlive,
		subs:          map[subKey]*subscription{},
		confirming:    map[targetRef]bool{},
		remoteStreams: map[string]context.CancelFunc{},
	}
	if dataDir != "" {
		file, err := config.OpenStore(filepath.Join(dataDir, "settle-subscriptions.json"), persistedSubscriptions{})
		if err != nil {
			return nil, err
		}
		w.file = file
		cur, _ := file.Get()
		for i := range cur.Subscriptions {
			s := cur.Subscriptions[i]
			s.TargetNode = w.canonNode(s.TargetNode)
			w.subs[subKey{s.Subscriber, s.TargetNode, s.Target}] = &s
		}
	}
	return w, nil
}

func (w *settleWatch) canonNode(targetNode string) string {
	self := w.selfID
	if self == "" {
		self = node.LocalID
	}
	if strings.TrimSpace(targetNode) == "" || node.IsLocal(targetNode, self) {
		return node.LocalID
	}
	return node.NormalizeID(targetNode)
}

func (w *settleWatch) isRemoteNode(canonNode string) bool {
	return canonNode != "" && canonNode != node.LocalID && !node.IsLocal(canonNode, w.selfID)
}

func (w *settleWatch) count(subscriber string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for k := range w.subs {
		if k.subscriber == subscriber {
			n++
		}
	}
	return n
}

func (w *settleWatch) has(subscriber, target string) bool {
	return w.hasOnNode(subscriber, node.LocalID, target)
}

func (w *settleWatch) hasOnNode(subscriber, targetNode, target string) bool {
	cn := w.canonNode(targetNode)
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.subs[subKey{subscriber, cn, target}]
	return ok
}

func (w *settleWatch) arm(subscriber string, target *conversationsv1.ConversationItem) {
	w.armOnNode(subscriber, node.LocalID, target)
}

func (w *settleWatch) armOnNode(subscriber, targetNode string, target *conversationsv1.ConversationItem) {
	cn := w.canonNode(targetNode)
	st := stateOf(target)
	baseRounds := target.GetRoundCount()
	baseFinished := baseRounds
	if st != stateIdle && baseFinished > 0 {
		baseFinished = baseRounds - 1
	}
	var baseLastRoundID string
	if w.store != nil {
		rounds, err := w.recentRounds(context.Background(), targetRef{nodeID: cn, id: target.GetId()}, 2)
		if err == nil && len(rounds) > 0 {
			for i := len(rounds) - 1; i >= 0; i-- {
				r := rounds[i]
				if st == stateIdle || (!r.GetLive() && (r.GetFinalReply() != nil || r.GetEndedAtUnixMs() > 0 || r.GetInterrupted() || r.GetHasError())) {
					baseLastRoundID = r.GetRoundId()
					baseFinished = max(baseFinished, r.GetRoundIndex()+1)
					break
				}
			}
		}
	}
	s := &subscription{
		Subscriber:             subscriber,
		TargetNode:             cn,
		Target:                 target.GetId(),
		CreatedAtMs:            w.now().UnixMilli(),
		BaselineRounds:         baseRounds,
		BaselineFinishedRounds: baseFinished,
		BaselineLastRoundID:    baseLastRoundID,
		ArmedWhileIdle:         st == stateIdle,
		BusyObserved:           st != stateIdle,
		Blocked:                st == stateBlocked,
	}
	w.mu.Lock()
	w.subs[subKey{subscriber, cn, target.GetId()}] = s
	w.mu.Unlock()
	w.persist()
}

func (w *settleWatch) markBusy(subscriber, target string) {
	w.markBusyOnNode(subscriber, node.LocalID, target)
}

func (w *settleWatch) markBusyOnNode(subscriber, targetNode, target string) {
	cn := w.canonNode(targetNode)
	w.mu.Lock()
	if s := w.subs[subKey{subscriber, cn, target}]; s != nil {
		s.BusyObserved = true
	}
	w.mu.Unlock()
	w.persist()
}

func (w *settleWatch) markWokeOnNode(subscriber, targetNode, target string) {
	cn := w.canonNode(targetNode)
	w.mu.Lock()
	if s := w.subs[subKey{subscriber, cn, target}]; s != nil {
		s.BusyObserved = true
		s.WokeTarget = true
	}
	w.mu.Unlock()
	w.persist()
}

func (w *settleWatch) cancel(subscriber, target string) {
	w.cancelOnNode(subscriber, node.LocalID, target)
}

func (w *settleWatch) cancelOnNode(subscriber, targetNode, target string) {
	cn := w.canonNode(targetNode)
	w.mu.Lock()
	delete(w.subs, subKey{subscriber, cn, target})
	w.mu.Unlock()
	w.persist()
}

func (w *settleWatch) persist() {
	w.persistMu.Lock()
	defer w.persistMu.Unlock()
	w.mu.Lock()
	snap := make([]subscription, 0, len(w.subs))
	for _, s := range w.subs {
		snap = append(snap, *s)
	}
	alive := len(snap) > 0
	toggle := alive != w.aliveOn
	w.aliveOn = alive
	w.mu.Unlock()
	slices.SortFunc(snap, func(a, b subscription) int {
		return strings.Compare(a.Subscriber+"\x00"+a.TargetNode+"\x00"+a.Target, b.Subscriber+"\x00"+b.TargetNode+"\x00"+b.Target)
	})
	if w.file != nil {
		_, rev := w.file.Get()
		if _, _, err := w.file.Update(rev, func(persistedSubscriptions) (persistedSubscriptions, error) {
			return persistedSubscriptions{Subscriptions: snap}, nil
		}); err != nil {
			log.Printf("[orchestration] save subscriptions: %v", err)
		}
	}
	if toggle && w.keepAlive != nil {
		w.keepAlive(alive)
	}
	w.syncRemoteWatches()
}

func (w *settleWatch) targets() []targetRef {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[targetRef]bool{}
	var out []targetRef
	for k := range w.subs {
		ref := targetRef{nodeID: k.targetNode, id: k.target}
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out
}

func (w *settleWatch) observe(c *conversationsv1.ConversationItem) {
	w.observeOnNode(node.LocalID, c)
}

func (w *settleWatch) observeOnNode(targetNode string, c *conversationsv1.ConversationItem) {
	cn := w.canonNode(targetNode)
	id := c.GetId()
	ref := targetRef{nodeID: cn, id: id}
	st := stateOf(c)
	var fireWaiting []subscription
	turnEnded := false
	w.mu.Lock()
	for k, s := range w.subs {
		if k.targetNode != cn || k.target != id {
			continue
		}
		if st != stateIdle {
			s.BusyObserved = true
		}
		if st == stateBlocked && !s.Blocked {
			fireWaiting = append(fireWaiting, *s)
			delete(w.subs, k)
			continue
		}
		s.Blocked = st == stateBlocked
		if st == stateIdle && (s.BusyObserved || c.GetRoundCount() != s.BaselineRounds) {
			turnEnded = true
		} else if st == stateWorking && c.GetRoundCount() > s.BaselineRounds {
			turnEnded = true
		}
	}
	schedule := turnEnded && !w.confirming[ref]
	if schedule {
		w.confirming[ref] = true
	}
	w.mu.Unlock()
	if len(fireWaiting) > 0 {
		w.persist()
		for _, s := range fireWaiting {
			w.deliver(s, titleOf(c), settleWaiting, "", "", true)
		}
	}
	if schedule {
		time.AfterFunc(w.confirmDelay, func() { w.confirmTurnEnd(ref) })
	}
}

func isTerminalAuthOrNotFoundCode(code connect.Code) bool {
	return code == connect.CodeNotFound || code == connect.CodePermissionDenied || code == connect.CodeUnauthenticated
}

func (w *settleWatch) lookupTarget(ctx context.Context, ref targetRef) (*conversationsv1.ConversationItem, error) {
	gCtx, cancel := context.WithTimeout(ctx, settlePollRPCTimeout)
	defer cancel()
	target := localTarget()
	if w.isRemoteNode(ref.nodeID) {
		gCtx = node.WithTargetNode(gCtx, ref.nodeID)
		target = &commonv1.NodeTarget{NodeId: ref.nodeID}
	}
	res, err := w.store.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         target,
		ConversationId: ref.id,
	}))
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeNotFound:
			return nil, errSessionNotFound
		case connect.CodePermissionDenied, connect.CodeUnauthenticated:
			return nil, errSessionAccessDenied
		default:
			return nil, err
		}
	}
	if res.Msg.GetConversation() == nil {
		return nil, errSessionNotFound
	}
	return res.Msg.GetConversation(), nil
}

func (w *settleWatch) recentRounds(ctx context.Context, ref targetRef, limit uint32) ([]*conversationsv1.RoundSummary, error) {
	rCtx, cancel := context.WithTimeout(ctx, settlePollRPCTimeout)
	defer cancel()
	target := localTarget()
	if w.isRemoteNode(ref.nodeID) {
		rCtx = node.WithTargetNode(rCtx, ref.nodeID)
		target = &commonv1.NodeTarget{NodeId: ref.nodeID}
	}
	res, err := w.store.ListRounds(rCtx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target: target, ConversationId: ref.id, Page: &commonv1.PageRequest{Limit: limit},
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetRounds(), nil
}

func roundCompleted(r *conversationsv1.RoundSummary) bool {
	if r == nil || r.GetLive() {
		return false
	}
	return r.GetFinalReply() != nil || r.GetEndedAtUnixMs() > 0 || r.GetInterrupted() || r.GetHasError()
}

func roundOutcome(r *conversationsv1.RoundSummary) (settleKind, string, string) {
	if r == nil {
		return settleFinished, "", ""
	}
	kind := settleFinished
	switch {
	case r.GetInterrupted():
		kind = settleStopped
	case r.GetHasError():
		kind = settleFailed
	}
	at := ""
	if ms := r.GetEndedAtUnixMs(); ms > 0 {
		at = time.UnixMilli(ms).Format("15:04")
	}
	return kind, at, firstNonEmpty(r.GetFinalReply().GetTitle(), r.GetFinalReply().GetDetail())
}

func (w *settleWatch) confirmTurnEnd(ref targetRef) {
	w.mu.Lock()
	delete(w.confirming, ref)
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), settlePollRPCTimeout)
	defer cancel()
	c, err := w.lookupTarget(ctx, ref)
	switch {
	case errors.Is(err, errSessionNotFound):
		w.removedOnNode(ref.nodeID, ref.id)
		return
	case errors.Is(err, errSessionAccessDenied):
		w.accessDeniedOnNode(ref.nodeID, ref.id)
		return
	case err != nil:
		log.Printf("[orchestration] confirm settle of %s@%s: %v", ref.id, ref.nodeID, err)
		return
	}

	st := stateOf(c)
	rounds, _ := w.recentRounds(ctx, ref, 3)

	type settledSub struct {
		sub        subscription
		round      *conversationsv1.RoundSummary
		rolledBack bool
	}
	var due []settledSub
	w.mu.Lock()
	for k, s := range w.subs {
		if k.targetNode != ref.nodeID || k.target != ref.id {
			continue
		}
		if st == stateIdle {
			if c.GetRoundCount() < s.BaselineRounds {
				due = append(due, settledSub{sub: *s, rolledBack: true})
				delete(w.subs, k)
				continue
			}
			lastIDChanged := len(rounds) > 0 && rounds[len(rounds)-1].GetRoundId() != "" && rounds[len(rounds)-1].GetRoundId() != s.BaselineLastRoundID
			if s.BusyObserved || c.GetRoundCount() > s.BaselineRounds || lastIDChanged {
				var lastR *conversationsv1.RoundSummary
				if len(rounds) > 0 {
					lastR = rounds[len(rounds)-1]
				}
				due = append(due, settledSub{sub: *s, round: lastR})
				delete(w.subs, k)
			}
			continue
		}
		if st == stateWorking && c.GetRoundCount() > s.BaselineRounds {
			minIdx := s.BaselineFinishedRounds + 1
			if s.WokeTarget || s.ArmedWhileIdle {
				minIdx = s.BaselineFinishedRounds
			}
			var matched *conversationsv1.RoundSummary
			for i := len(rounds) - 1; i >= 0; i-- {
				r := rounds[i]
				if !roundCompleted(r) {
					continue
				}
				if r.GetRoundId() != "" && r.GetRoundId() == s.BaselineLastRoundID {
					continue
				}
				if r.GetRoundIndex() >= minIdx {
					matched = r
					break
				}
			}
			if matched != nil {
				due = append(due, settledSub{sub: *s, round: matched})
				delete(w.subs, k)
			}
		}
	}
	w.mu.Unlock()
	if len(due) == 0 {
		if st == stateBlocked {
			w.observeOnNode(ref.nodeID, c)
		}
		return
	}
	w.persist()
	for _, item := range due {
		kind, at, reply := roundOutcome(item.round)
		if item.rolledBack {
			kind = settleStopped
		}
		w.deliver(item.sub, titleOf(c), kind, at, reply, true)
	}
}
