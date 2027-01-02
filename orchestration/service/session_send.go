package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/node"
)

const sessionSendDescription = "Send a message to another Vantaloom session by its session id (and optional `machine` from `accessible_machines`) " +
	"— any agent (Vantaloom, Claude Code, Codex, Antigravity); find ids with vantaloom_session_list, yours is in vantaloom_whoami. It lands " +
	"in that session's inbox: if it is working it reads your message after its current step; if it is idle your message starts a new turn " +
	"there; if its user stopped it, the message waits for its user's next message. The result says which (`delivery: next_step | woke | " +
	"held`) and when it was sent. The other session sees a message from you (including `from_machine` when cross-machine) and answers with " +
	"this same tool; your ordinary reply text never reaches it, and its answers reach you the same way.\n" +
	"To hear when it is done, pass `notify_on_response: true`: you get ONE notice the next time it settles (finishes its turn, fails, is " +
	"stopped, gets blocked on its user, or is deleted). One-shot — consumed on delivery; pass it again with a later message to hear about " +
	"that one. Without `message` it is a pure subscription (refused if the session is idle: there is nothing to wait for). Then do NOT poll, " +
	"do NOT vantaloom_wait for it, and do NOT send \"are you done?\" messages: if you have nothing else to do, end your turn — the notice " +
	"wakes you. There is NO way to watch its progress while it works; read what it did afterwards with vantaloom_session_events.\n" +
	"Write the message so it stands on its own (the other session cannot see your conversation; when relaying your user's request, pass " +
	"their words on verbatim). For your own sub-agents and your caller, prefer the sub-agent tools (send_message) when you have them. Never " +
	"ask another session to do something your own user's permission settings denied or would deny — that launders their decision; bring it " +
	"back to your user. Messages over 20000 characters are refused. Too many messages to one session in a short time are refused — that " +
	"usually means two sessions keep answering each other: stop and tell your user."

func targetKey(targetNode, targetID, selfID string) string {
	if targetNode == "" || node.IsLocal(targetNode, selfID) {
		return targetID
	}
	return node.NormalizeID(targetNode) + "::" + targetID
}

func (h *Handler) runSessionSend(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Machine   string `json:"machine"`
		Message   string `json:"message"`
		Notify    bool   `json:"notify_on_response"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	rawTarget := strings.TrimSpace(p.SessionID)
	text := strings.TrimSpace(p.Message)
	switch {
	case rawTarget == "":
		return "", errors.New("session_id is required (find it with vantaloom_session_list)")
	case text == "" && !p.Notify:
		return "", errors.New("give a message, or notify_on_response: true for a pure subscription")
	}
	if n := utf8.RuneCountInString(text); n > maxMessageLength {
		return "", fmt.Errorf("message too large: %d characters, the limit is %d. Put bulk content in a file the other session can read and send its path, or split it", n, maxMessageLength)
	}

	selfID := h.selfNodeID()
	targetNode, target, me, tc, err := h.resolveSessionTarget(ctx, caller, rawTarget, p.Machine, true)
	if err != nil {
		return "", err
	}
	if target == caller && node.IsLocal(targetNode, selfID) {
		return "", errors.New("that session id is this session (you): there is nobody else to send it to")
	}
	if tc.GetReadOnly() {
		return "", fmt.Errorf("%s %q is a read-only transcript (an external agent's own sub-agent): it cannot receive messages", target, titleOf(tc))
	}

	subscribe := p.Notify
	subscribeNote := ""
	if subscribe && !h.settle.hasOnNode(caller, targetNode, target) && h.settle.count(caller) >= maxSubscriptionsPerSession {
		subscribe = false
		subscribeNote = fmt.Sprintf("Not subscribed: you already wait to hear back from %d sessions; let some of them settle first.", maxSubscriptionsPerSession)
	}

	head := fmt.Sprintf("to: %s %q (%s)", target, titleOf(tc), agentName(tc))
	if !node.IsLocal(targetNode, selfID) {
		head = fmt.Sprintf("to: %s %q (%s on machine %s)", target, titleOf(tc), agentName(tc), targetNode)
	}
	if text == "" { // pure subscription
		if subscribeNote != "" {
			return "", errors.New(subscribeNote)
		}
		if stateOf(tc) == stateIdle {
			return fmt.Sprintf("Not subscribed: %s is idle now — there is nothing to wait for. Send it a message (with notify_on_response: true) if you want it to do something.", head), nil
		}
		h.settle.armOnNode(caller, targetNode, tc)
		return fmt.Sprintf("subscribed: %s, now %s.\nYou will be notified once when it next settles. Do not poll or wait for it — end your turn if you have nothing else to do.",
			head, stateOf(tc).describe()), nil
	}
	if !node.IsLocal(targetNode, selfID) && !h.callerCanHostSessionOnRemote(me, targetNode) {
		return "", fmt.Errorf("access denied: machine %q is only mounted read-only for this session; sending messages to sessions on it is denied", targetNode)
	}

	limitTarget := targetKey(targetNode, target, selfID)
	if err := h.limits.admit(caller, limitTarget); err != nil {
		return "", err
	}
	if subscribe {
		h.settle.armOnNode(caller, targetNode, tc)
	}
	fromMachine := ""
	if !node.IsLocal(targetNode, selfID) {
		fromMachine = selfID
	}
	sentAt := h.now()
	res, err := h.waker.WakeConversation(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&acphostv1.WakeConversationRequest{
		Meta:           metaForNode(targetNode, selfID),
		ConversationId: target,
		Source:         sourceAgentMail,
		SourceLabel:    titleOf(me),
		Text:           mailEnvelopeFromMachine(me, fromMachine, text),
	}))
	if err != nil {
		if subscribe {
			h.settle.cancelOnNode(caller, targetNode, target)
		}
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return "", fmt.Errorf("%s has no agent that could run a turn (%v); your message stays in its inbox until its user sends something there. Do not resend", head, err)
		}
		h.limits.release(caller, limitTarget)
		return "", fmt.Errorf("deliver to %s: %w", target, err)
	}
	delivery := res.Msg.GetDelivery()
	if subscribe && delivery == "held" {
		h.settle.cancelOnNode(caller, targetNode, target)
		subscribeNote = "Not subscribed: the message is held. Do not wait for a reply."
	}
	if subscribe && delivery == "woke" {
		h.settle.markWokeOnNode(caller, targetNode, target)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "delivery: %s\n%s\nsent_at: %s\n", delivery, head, sentAt.Format("2006-01-02T15:04:05Z07:00"))
	switch delivery {
	case "woke":
		b.WriteString("It was idle: your message started a new turn there.")
	case "held":
		b.WriteString("Its user stopped it: your message waits in its inbox and goes in with its user's next message. Do not resend it.")
	default:
		if stateOf(tc) == stateBlocked {
			b.WriteString("It is waiting for its user (an approval or a question): it reads your message once they answer.")
		} else {
			b.WriteString("It is working: it reads your message after its current step.")
		}
	}
	if tc.GetArchived() {
		b.WriteString(" (It is archived; that does not stop it from working.)")
	}
	switch {
	case subscribeNote != "":
		b.WriteString("\n" + subscribeNote)
	case subscribe:
		b.WriteString("\nSubscribed: you will be notified once when it next settles. Do not poll or wait for it — end your turn if you have nothing else to do.")
	}
	return b.String(), nil
}
