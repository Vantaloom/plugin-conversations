package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

const askRaw = `{"mode":"form","_meta":{"vantaloom/questions":[{"id":"q1","question":"要采用哪个方案？","allowCustom":true}]}}`

func TestStopDuringQuestionFlushAllowsRollback(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	const cid = "mail-receiver"
	s := fakeLiveSession(h, cid, true)
	s.activeTurn.roundID = "mail-round"
	started, release := make(chan struct{}), make(chan struct{})
	rec.beforePatch = func(ctx context.Context, req *conversationsv1.PatchConversationEventRequest) {
		if req.GetFinalFlush() && strings.HasPrefix(req.GetEventId(), "q-") {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	done := make(chan any, 1)
	go func() {
		res, _ := s.handleElicitation(t.Context(), json.RawMessage(askRaw))
		done <- res
	}()
	waitPending(t, h, 1)
	if _, err := h.CancelTurn(t.Context(), connect.NewRequest(&acphostv1.CancelTurnRequest{ConversationId: cid})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not finish question")
	}
	if len(listPending(t, h)) != 0 {
		t.Error("cancelled question still locks composer during flush")
	}
	close(release)
	select {
	case res := <-done:
		if res == nil || res.(acp.ElicitationCreateResult).Action != "cancel" {
			t.Fatal(res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("question did not return")
	}
	if rec.isRunning(cid) || rec.pendingFlag(cid) || h.conversationBusy(cid) {
		t.Error("late question flush reopened stopped conversation")
	}
	if _, err := h.RollbackContext(t.Context(), connect.NewRequest(&acphostv1.RollbackContextRequest{ConversationId: cid, RoundId: "mail-round", Inclusive: true})); err != nil {
		t.Fatal(err)
	}
}

func TestQuestionTimeoutClearsPending(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := fakeLiveSession(h, "expire", true)
	raw := strings.Replace(askRaw, `"_meta":{`, `"_meta":{"vantaloom/timeoutSeconds":1,`, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := s.handleElicitation(ctx, json.RawMessage(raw))
	if err != nil || res.(acp.ElicitationCreateResult).Action != "cancel" || ctx.Err() != nil {
		t.Fatalf("question did not expire: %v %v", res, err)
	}
	events := rec.snapshotEvents("expire")
	if len(listPending(t, h)) != 0 || rec.pendingFlag("expire") || len(events) != 1 || !strings.Contains(events[0].GetPayloadJson(), `"status":"expired"`) {
		t.Fatalf("expired question left pending: %v", events)
	}
}

func TestLateElicitationAfterStop(t *testing.T) {
	h, rec, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := fakeLiveSession(h, "stopped", false)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	res, err := s.handleElicitation(ctx, json.RawMessage(askRaw))
	if err != nil || res.(acp.ElicitationCreateResult).Action != "cancel" || ctx.Err() != nil || rec.isRunning("stopped") {
		t.Fatalf("orphan request reopened the session or waited: %v %v", res, err)
	}
}

func TestInvalidFormAnswerCanBeCorrected(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	s := fakeLiveSession(h, "form", true)
	done := make(chan any, 1)
	go func() {
		res, _ := s.handleElicitation(t.Context(), json.RawMessage(`{"mode":"form","requestedSchema":{"type":"object","properties":{"count":{"type":"integer","title":"数量"}}}}`))
		done <- res
	}()
	q := waitPending(t, h, 1)[0]
	answer := func(content string) error {
		_, err := h.AnswerElicitation(t.Context(), connect.NewRequest(&acphostv1.AnswerElicitationRequest{ConversationId: "form", ElicitationId: strings.TrimPrefix(q.GetEventId(), "q-"), Action: "accept", ContentJson: content}))
		return err
	}
	for _, value := range []string{"三", "1.5", "9223372036854775808"} {
		if err := answer(`{"answers":[{"id":"count","custom":"` + value + `"}]}`); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid answer consumed: %v", err)
		}
	}
	if err := answer(`{"answers":[{"id":"count","custom":"3"}]}`); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if string(res.(acp.ElicitationCreateResult).Content) != `{"count":3}` {
			t.Fatal(res)
		}
	case <-time.After(time.Second):
		t.Fatal("corrected answer did not arrive")
	}
}

func TestReplayQuestionCardsAndActualCalls(t *testing.T) {
	h := &Handler{}
	for _, kind := range []string{"question", "plan-question"} {
		ev := &conversationsv1.ConversationEventItem{Id: "q-old", Kind: kind, Title: "要采用哪个方案？", PayloadJson: `{"question":{"status":"pending"}}`}
		for _, payload := range []string{ev.PayloadJson, `{"toolMeta":{"callId":"old"},"question":{"status":"answered"}}`} {
			ev.PayloadJson = payload
			item, err := h.replayAgentEvent(t.Context(), "old", ev, &replayedRound{})
			if err != nil || item != nil {
				t.Errorf("%s replayed as %v (%v)", kind, item, err)
			}
		}
		for _, name := range []string{"ask_user", "AskUserQuestion", "request_user_input", "ask_question"} {
			ev.PayloadJson = `{"toolMeta":{"toolName":"` + name + `","callId":"actual"}}`
			item, err := h.replayAgentEvent(t.Context(), "old", ev, &replayedRound{})
			if err != nil || item.GetToolName() != name || item.GetCallId() != "actual" {
				t.Errorf("lost %s: %v %v", name, item, err)
			}
		}
	}
}
