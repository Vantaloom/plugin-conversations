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
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

// Hold the touch patch in flight while the user submits or skips the question.
type slowTouchClient struct {
	conversationsv1connect.ConversationsServiceClient
	started chan struct{}
	release chan struct{}
}

func (c *slowTouchClient) PatchConversationEvent(ctx context.Context, req *connect.Request[conversationsv1.PatchConversationEventRequest]) (*connect.Response[conversationsv1.PatchConversationEventResponse], error) {
	if !req.Msg.GetFinalFlush() {
		close(c.started)
		select {
		case <-c.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.ConversationsServiceClient.PatchConversationEvent(ctx, req)
}

func TestElicitationTouchCannotReopenResolvedQuestion(t *testing.T) {
	for action, status := range map[string]string{"accept": "answered", "decline": "skipped"} {
		t.Run(action, func(t *testing.T) {
			h, rec, _, cleanup := setupTestHost(t)
			defer cleanup()
			c := &slowTouchClient{h.convClient, make(chan struct{}), make(chan struct{})}
			h.convClient = c
			s := fakeLiveSession(h, "conversation", true)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := s.handleElicitation(ctx, json.RawMessage(`{"_meta":{"vantaloom/timeoutSeconds":60,"vantaloom/questions":[{"question":"Which?"}]}}`))
				done <- err
			}()
			id := strings.TrimPrefix(waitPending(t, h, 1)[0].GetEventId(), "q-")
			touch := connect.NewRequest(&acphostv1.TouchElicitationRequest{ConversationId: s.conversationID, ElicitationId: id})
			touched := make(chan error, 1)
			go func() {
				_, err := h.TouchElicitation(ctx, touch)
				touched <- err
			}()
			select {
			case <-c.started:
			case <-ctx.Done():
				t.Fatal("touch patch did not start")
			}
			answer := connect.NewRequest(&acphostv1.AnswerElicitationRequest{ConversationId: s.conversationID, ElicitationId: id, Action: action, ContentJson: `{"answers":[]}`})
			if _, err := h.AnswerElicitation(ctx, answer); err != nil {
				t.Fatal(err)
			}
			if len(listPending(t, h)) != 0 || s.awaitsUser("") {
				t.Error("resolved question is still listed during the patch")
			}
			if _, err := h.AnswerElicitation(ctx, answer); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Errorf("duplicate answer: %v", err)
			}
			close(c.release)
			if err := <-touched; err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("question did not finish")
			}
			if _, err := h.TouchElicitation(ctx, touch); connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("late touch: %v", err)
			}
			events := rec.snapshotEvents(s.conversationID)
			if len(events) != 1 || events[0].Status != "done" || !strings.Contains(events[0].PayloadJson, `"status":"`+status+`"`) {
				t.Fatalf("final state: %v", events)
			}
		})
	}
}
