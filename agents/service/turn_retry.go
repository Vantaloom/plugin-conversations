package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// Retrying a failed round. The user's retry starts the conversation's last round once more under its own id. The round
// is not taken back and sent anew: what the agent did in it before it broke off stays, in the conversation and in the
// agent, and the agent goes on from there. Its process lives on too, so nothing is replayed; only when there is none, or
// the turn needs a new one anyway, does the agent get the conversation back from its latest compaction, the broken
// round included.

type turnRetry struct {
	title, detail string
	httpStatus    int
	// resumes: the agent had got somewhere. Without that the round is as good as never sent.
	resumes bool
	// inputs: what the round had been given besides its message (notices, interjections).
	inputs []string
	// notice: the round was opened by a notice, not by a message of the user; this is its text.
	notice string
	errors []string // the ids of the failure's events
}

// failedAttempt is how the round about to be prompted failed before; nil when this is its first attempt.
func (h *Handler) failedAttempt(ctx context.Context, convID, roundID string) (*turnRetry, error) {
	if h.convClient == nil || strings.TrimSpace(roundID) == "" {
		return nil, nil
	}
	target := &commonv1.NodeTarget{NodeId: "local"}
	res, err := h.convClient.ListRounds(ctx, connect.NewRequest(&conversationsv1.ListRoundsRequest{
		Target:         target,
		ConversationId: convID,
		Page:           &commonv1.PageRequest{Limit: 1},
	}))
	if err != nil {
		if code := connect.CodeOf(err); code == connect.CodeNotFound || code == connect.CodeUnimplemented {
			return nil, nil
		}
		return nil, fmt.Errorf("read the conversation's last round: %w", err)
	}
	rounds := res.Msg.GetRounds()
	if len(rounds) == 0 || rounds[len(rounds)-1].GetRoundId() != roundID || rounds[len(rounds)-1].GetMidEventCount() == 0 {
		return nil, nil
	}
	events, err := h.roundEvents(ctx, convID, target, rounds[len(rounds)-1])
	if err != nil {
		return nil, fmt.Errorf("read the failed round: %w", err)
	}

	retry := &turnRetry{}
	var failure *conversationsv1.ConversationEventItem
	for i, ev := range events {
		switch {
		case ev.GetKind() == "error":
			if ev.GetStatus() != "retried" {
				failure = ev
				retry.errors = append(retry.errors, ev.GetId())
			}
		case isAgentWork(ev):
			retry.resumes = true
			failure, retry.errors = nil, nil
		default:
			input, err := h.replayInputEvent(ctx, convID, ev)
			if err != nil {
				return nil, err
			}
			switch {
			case input == nil:
			case i > 0:
				retry.inputs = append(retry.inputs, input.GetText())
			case ev.GetKind() == "system-note":
				retry.notice = input.GetText()
			}
		}
	}
	if failure == nil {
		return nil, nil
	}
	retry.title = failure.GetTitle()
	if retry.detail, err = h.resolveEventDetailText(ctx, convID, failure); err != nil {
		return nil, err
	}
	var payload struct {
		HTTPStatus int `json:"httpStatus"`
	}
	if json.Unmarshal([]byte(failure.GetPayloadJson()), &payload) == nil {
		retry.httpStatus = payload.HTTPStatus
	}
	return retry, nil
}

// isAgentWork: the event is something the agent did.
func isAgentWork(ev *conversationsv1.ConversationEventItem) bool {
	switch ev.GetKind() {
	case "thought", "assistant", "done":
		return true
	}
	_, compacted := compactionCut(ev)
	return compacted || isAssimilatedToolFlowEvent(ev)
}

// needsFreshAgent: the model service turned the request itself down, and would again as the live agent would send it.
// A context rebuilt from the conversation leaves out what only that process holds (signatures of another channel, …).
func (r *turnRetry) needsFreshAgent() bool {
	return r != nil && slices.Contains([]int{http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity}, r.httpStatus)
}

// promptText is the round's message for this attempt. The broken attempt of an agent that had got nowhere counts for
// nothing, so what had been handed over with it goes along again.
func (r *turnRetry) promptText(text string) string {
	if r.notice != "" {
		text = r.notice
	}
	if r.resumes {
		return text
	}
	return strings.Join(append([]string{strings.TrimSpace(text)}, r.inputs...), "\n\n")
}

// note follows the message when the agent goes on from where it broke off.
func (r *turnRetry) note() string {
	if r == nil || !r.resumes {
		return ""
	}
	cause := strings.TrimSpace(r.title)
	if first, _, _ := strings.Cut(strings.TrimSpace(r.detail), "\n"); first != "" && first != cause {
		cause += ": " + clipOneLineRunes(first, 300)
	}
	return "\n\n<system-reminder>\nYour work on this message broke off (" + cause + "), and the user asked you to try again. " +
		"The message is repeated above. What you had already done for it still stands: do not do it over, " +
		"check whatever the break may have cut short, and go on from there.\n</system-reminder>"
}

type turnRetryKey struct{}

// withTurnRetry hands the retry to what starts and runs the turn (the launch history, the prompt).
func withTurnRetry(ctx context.Context, retry *turnRetry) context.Context {
	if retry == nil {
		return ctx
	}
	return context.WithValue(ctx, turnRetryKey{}, retry)
}

func turnRetryOf(ctx context.Context) *turnRetry {
	retry, _ := ctx.Value(turnRetryKey{}).(*turnRetry)
	return retry
}
