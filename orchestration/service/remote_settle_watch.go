package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

func (w *settleWatch) bindRootContext(ctx context.Context, onDelta func(remoteNode string, msg *conversationsv1.WatchConversationsResponse)) {
	w.remoteMu.Lock()
	w.rootCtx = ctx
	w.onRemoteDelta = onDelta
	w.remoteMu.Unlock()
	w.syncRemoteWatches()
}

func (w *settleWatch) stopRemoteWatches() {
	w.remoteMu.Lock()
	defer w.remoteMu.Unlock()
	for k, cancel := range w.remoteStreams {
		cancel()
		delete(w.remoteStreams, k)
	}
}

// syncRemoteWatches starts on-demand WatchConversations(DirectoryOnly: true) streams for remote machines that have
// active settle subscriptions, and stops streams when no subscriptions remain on a remote machine.
func (w *settleWatch) syncRemoteWatches() {
	w.mu.Lock()
	needed := map[string]bool{}
	for k := range w.subs {
		if w.isRemoteNode(k.targetNode) {
			needed[k.targetNode] = true
		}
	}
	w.mu.Unlock()

	w.remoteMu.Lock()
	defer w.remoteMu.Unlock()
	for nodeID, cancel := range w.remoteStreams {
		if !needed[nodeID] {
			cancel()
			delete(w.remoteStreams, nodeID)
		}
	}
	if w.rootCtx == nil || w.watchClient == nil || w.onRemoteDelta == nil {
		return
	}
	for nodeID := range needed {
		if _, running := w.remoteStreams[nodeID]; running {
			continue
		}
		streamCtx, cancel := context.WithCancel(w.rootCtx)
		w.remoteStreams[nodeID] = cancel
		go w.runRemoteDirectoryStream(streamCtx, nodeID, w.onRemoteDelta)
	}
}

func (w *settleWatch) runRemoteDirectoryStream(
	ctx context.Context,
	remoteNode string,
	onDelta func(remoteNode string, msg *conversationsv1.WatchConversationsResponse),
) {
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		rCtx := node.WithTargetNode(ctx, remoteNode)
		stream, err := w.watchClient.WatchConversations(rCtx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{
			Target:        &commonv1.NodeTarget{NodeId: remoteNode},
			DirectoryOnly: true,
		}))
		if err == nil {
			backoff = 500 * time.Millisecond
			for stream.Receive() {
				onDelta(remoteNode, stream.Msg())
			}
			err = stream.Err()
			_ = stream.Close()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			code := connect.CodeOf(err)
			if isTerminalAuthOrNotFoundCode(code) {
				log.Printf("[orchestration] remote directory stream (%s) rejected (%v); terminating subscriptions", remoteNode, err)
				w.accessDeniedAllOnNode(remoteNode)
				return
			}
			log.Printf("[orchestration] remote directory stream (%s): %v (reconnecting)", remoteNode, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 15*time.Second)
	}
}

func (w *settleWatch) accessDeniedOnNode(targetNode, id string) {
	cn := w.canonNode(targetNode)
	var due []subscription
	w.mu.Lock()
	for k, s := range w.subs {
		if k.targetNode == cn && k.target == id {
			due = append(due, *s)
			delete(w.subs, k)
		}
	}
	w.mu.Unlock()
	if len(due) == 0 {
		return
	}
	w.persist()
	for _, s := range due {
		w.deliver(s, s.Target, settleFailed, "", "access to watched session was denied or revoked", true)
	}
}

func (w *settleWatch) accessDeniedAllOnNode(targetNode string) {
	cn := w.canonNode(targetNode)
	var due []subscription
	w.mu.Lock()
	for k, s := range w.subs {
		if k.targetNode == cn {
			due = append(due, *s)
			delete(w.subs, k)
		}
	}
	w.mu.Unlock()
	if len(due) == 0 {
		return
	}
	w.persist()
	for _, s := range due {
		w.deliver(s, s.Target, settleFailed, "", "access to remote machine was denied or revoked", true)
	}
}

// reconcile checks every watched target (local and remote) against its record every 30s and expires old subscriptions.
func (w *settleWatch) reconcile(ctx context.Context) {
	now := w.now()
	var expired []subscription
	w.mu.Lock()
	for k, s := range w.subs {
		if now.Sub(time.UnixMilli(s.CreatedAtMs)) >= subscriptionLifetime {
			expired = append(expired, *s)
			delete(w.subs, k)
		}
	}
	w.mu.Unlock()
	if len(expired) > 0 {
		w.persist()
		for _, s := range expired {
			ref := targetRef{nodeID: s.TargetNode, id: s.Target}
			w.deliver(s, w.titleOrID(ctx, ref), settleExpired, "", "", true)
		}
	}
	for _, ref := range w.targets() {
		c, err := w.lookupTarget(ctx, ref)
		switch {
		case errors.Is(err, errSessionNotFound):
			w.removedOnNode(ref.nodeID, ref.id)
		case errors.Is(err, errSessionAccessDenied):
			w.accessDeniedOnNode(ref.nodeID, ref.id)
		case err == nil:
			w.observeOnNode(ref.nodeID, c)
		}
	}
}

func (w *settleWatch) resumeAfterStart(ctx context.Context) {
	for _, ref := range w.targets() {
		c, err := w.lookupTarget(ctx, ref)
		if errors.Is(err, errSessionAccessDenied) {
			w.accessDeniedOnNode(ref.nodeID, ref.id)
			continue
		}
		if err != nil && !errors.Is(err, errSessionNotFound) {
			continue
		}
		var due []subscription
		w.mu.Lock()
		for k, s := range w.subs {
			if k.targetNode != ref.nodeID || k.target != ref.id {
				continue
			}
			if err == nil && stateOf(c) != stateIdle {
				s.BusyObserved = true
				continue
			}
			due = append(due, *s)
			delete(w.subs, k)
		}
		w.mu.Unlock()
		if len(due) == 0 {
			continue
		}
		w.persist()
		kind, title := settleRestart, ref.id
		if errors.Is(err, errSessionNotFound) {
			kind = settleDeleted
		} else {
			title = titleOf(c)
		}
		for _, s := range due {
			w.deliver(s, title, kind, "", "", false)
		}
	}
	w.persist()
}

func (w *settleWatch) titleOrID(ctx context.Context, ref targetRef) string {
	if c, err := w.lookupTarget(ctx, ref); err == nil {
		return titleOf(c)
	}
	return ref.id
}

func (w *settleWatch) deliver(s subscription, targetTitle string, kind settleKind, at, reply string, wake bool) {
	remoteMachine := ""
	if w.isRemoteNode(s.TargetNode) {
		remoteMachine = s.TargetNode
	}
	text := settleNoticeFromMachine(remoteMachine, s.Target, targetTitle, kind, at, reply)
	label := settleLabel(targetTitle, kind)
	ctx, cancel := context.WithTimeout(context.Background(), settlePollRPCTimeout)
	defer cancel()
	var err error
	if wake {
		_, err = w.waker.WakeConversation(ctx, connect.NewRequest(&acphostv1.WakeConversationRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, ConversationId: s.Subscriber,
			Source: sourceSessionNotice, SourceLabel: label, Text: text,
		}))
	} else {
		_, err = w.store.AppendQueuedPrompt(ctx, connect.NewRequest(&conversationsv1.AppendQueuedPromptRequest{
			Meta: &commonv1.CommandMeta{TargetNodeId: "local"}, ConversationId: s.Subscriber,
			Item: &conversationsv1.QueuedPromptItem{Kind: "notice", Content: text, Source: sourceSessionNotice, SourceLabel: label},
		}))
	}
	if err != nil {
		log.Printf("[orchestration] %s notice for %s@%s → %s: %v", kind, s.Target, s.TargetNode, s.Subscriber, err)
	}
}

func (s subscription) String() string {
	return fmt.Sprintf("%s→%s@%s", s.Subscriber, s.Target, s.TargetNode)
}

func (w *settleWatch) removed(id string) {
	w.removedOnNode(node.LocalID, id)
}

func (w *settleWatch) removedOnNode(targetNode, id string) {
	cn := w.canonNode(targetNode)
	isLocalRemoval := !w.isRemoteNode(cn)
	var due []subscription
	w.mu.Lock()
	for k, s := range w.subs {
		switch {
		case isLocalRemoval && k.subscriber == id:
			delete(w.subs, k)
		case k.targetNode == cn && k.target == id:
			due = append(due, *s)
			delete(w.subs, k)
		}
	}
	w.mu.Unlock()
	w.persist()
	for _, s := range due {
		w.deliver(s, s.Target, settleDeleted, "", "", true)
	}
}
