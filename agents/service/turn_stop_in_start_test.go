package service

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	mgv1 "vantaloom.dev/proto/gen/vantaloom/plugins/model_gateway/v1"
)

// slowGateway answers when it is let go, or when who asked is gone.
type slowGateway struct {
	fakeGateway
	asked, answer chan struct{}
}

func (g *slowGateway) ListModelChannels(ctx context.Context, req *connect.Request[mgv1.ListModelChannelsRequest]) (*connect.Response[mgv1.ListModelChannelsResponse], error) {
	g.asked <- struct{}{}
	select {
	case <-g.answer:
		return g.fakeGateway.ListModelChannels(ctx, req)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *brittleHost) stop() bool {
	b.t.Helper()
	res, err := b.h.CancelTurn(context.Background(), connect.NewRequest(&acphostv1.CancelTurnRequest{ConversationId: "c"}))
	if err != nil {
		b.t.Fatal(err)
	}
	return res.Msg.GetCancelled()
}

// The stop comes while the turn is still being prepared, before there is an agent or a launch to cancel.
func TestStopWhileTheTurnIsPrepared(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{})
	gw := &slowGateway{
		fakeGateway: fakeGateway{channels: []*mgv1.ModelChannel{{ChannelId: "ch1", Name: "渠道 1", Enabled: true, UsableModels: []*mgv1.ChannelUsableModel{{ModelId: "small"}}}}},
		asked:       make(chan struct{}, 8), answer: make(chan struct{}),
	}
	b.h.gatewayClient = gw
	c := b.store.convs["c"]
	c.AllowedModelIds, c.AllowedModelsInitialized, c.SubagentModelIds = []string{"m", "ch1::small"}, true, []string{"ch1::small"}
	child := &subagentRec{childID: "c", parentID: "p", name: "前台", status: subagentRunning, waiter: make(chan subagentOutcome, 1)}
	waiter := child.waiter
	b.h.subagents.put(child)

	b.message("r1", "first")
	done := make(chan error, 1)
	go func() {
		_, err := b.h.StartTurn(context.Background(), connect.NewRequest(&acphostv1.StartTurnRequest{
			ConversationId: "c", RuntimeId: "brittle", ModelId: "m", RoundId: "r1", PromptText: "first",
		}))
		done <- err
	}()
	<-gw.asked
	if !b.stop() {
		t.Fatal("the stop found nothing to stop")
	}
	if out := received(t, waiter); out.status != subagentStopped {
		t.Fatalf("a sub-agent stopped while it starts ends as %+v", out)
	}
	if err := <-done; connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("start = %v", err)
	}
	if b.store.isRunning("c") || b.h.conversationBusy("c") || b.kinds() != "user" || len(b.seen()) != 0 {
		t.Fatalf("running %v, flow %q, agent %+v", b.store.isRunning("c"), b.kinds(), b.seen())
	}

	close(gw.answer)
	b.turn("r1", "first")
	if got := b.kinds(); got != "user assistant" {
		t.Fatalf("the next turn: %s", got)
	}
}

// StartTurn has answered, but the turn still waits for the one before it to settle.
func TestStopBeforeTheTurnIsTheActiveOne(t *testing.T) {
	b := newBrittleHost(t, nativeRelay)
	b.script(brittleStep{}, brittleStep{})
	b.message("r1", "first")
	b.turn("r1", "first")
	sess := b.h.liveSession("c")
	settling := make(chan struct{})
	sess.mu.Lock()
	sess.lastTurnDone = settling
	sess.mu.Unlock()

	b.message("r2", "second")
	if _, err := b.h.StartTurn(context.Background(), connect.NewRequest(&acphostv1.StartTurnRequest{
		ConversationId: "c", RuntimeId: "brittle", ModelId: "m", RoundId: "r2", PromptText: "second",
	})); err != nil {
		t.Fatal(err)
	}
	if !b.stop() {
		t.Fatal("the stop found nothing to stop")
	}
	close(settling)
	for deadline := time.Now().Add(5 * time.Second); b.h.conversationBusy("c") || b.store.isRunning("c"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still running after the stop")
		}
	}
	if last := b.last(); last.Round != "r1" {
		t.Fatalf("the stopped message still reached the agent: %+v", last)
	}
	b.turn("r2", "second")
	if got := b.kinds(); got != "user assistant user assistant" {
		t.Fatalf("the next turn: %s", got)
	}
}
