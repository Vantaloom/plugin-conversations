package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

var (
	errSessionNotFound = errors.New("session not found")
	errNoSession       = errors.New("this call carries no session: orchestration tools work only inside a Vantaloom session")
)

func errUnknownTool(name string) error { return fmt.Errorf("orchestration: unknown tool %s", name) }

func localTarget() *commonv1.NodeTarget { return &commonv1.NodeTarget{NodeId: "local"} }

// lookupSession reads a conversation record on the local store; a missing one is errSessionNotFound.
func lookupSession(ctx context.Context, store conversationStore, id string) (*conversationsv1.ConversationItem, []*conversationsv1.QueuedPromptItem, error) {
	gCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := store.GetConversation(gCtx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target: localTarget(), ConversationId: id,
	}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, nil, errSessionNotFound
		}
		return nil, nil, err
	}
	if res.Msg.GetConversation() == nil {
		return nil, nil, errSessionNotFound
	}
	return res.Msg.GetConversation(), res.Msg.GetQueued(), nil
}

type sessionState int

const (
	stateIdle sessionState = iota
	stateWorking
	stateBlocked
)

func stateOf(c *conversationsv1.ConversationItem) sessionState {
	switch {
	case c.GetRunning() && c.GetPendingApproval():
		return stateBlocked
	case c.GetRunning():
		return stateWorking
	default:
		return stateIdle
	}
}

func (s sessionState) describe() string {
	switch s {
	case stateBlocked:
		return "waiting for its user (an approval or a question)"
	case stateWorking:
		return "working"
	default:
		return "idle"
	}
}

func agentName(c *conversationsv1.ConversationItem) string {
	if n := strings.TrimSpace(c.GetRuntimeName()); n != "" {
		return n
	}
	if r := strings.TrimSpace(c.GetRuntime()); r != "" {
		return r
	}
	return "no agent"
}

func titleOf(c *conversationsv1.ConversationItem) string {
	if t := strings.TrimSpace(c.GetTitle()); t != "" {
		return t
	}
	return "untitled"
}

func isLocal(c *conversationsv1.ConversationItem) bool {
	n := strings.TrimSpace(c.GetNodeId())
	return n == "" || n == "local"
}

func connectionName(track string) string {
	switch strings.TrimSpace(track) {
	case "official":
		return "official subscription"
	case "direct":
		return "dedicated direct endpoint"
	case "custom", "gateway":
		return "Vantaloom gateway"
	default:
		return "default"
	}
}

func sessionLine(c *conversationsv1.ConversationItem, self string, now time.Time) string {
	return sessionLineOnNode(c, "", node.LocalID, self, now, false)
}

func sessionLineOnNode(c *conversationsv1.ConversationItem, nodeID, selfNodeID, callerConvID string, now time.Time, showMachine bool) string {
	parts := []string{c.GetId(), fmt.Sprintf("%q", titleOf(c)), agentName(c), stateOf(c).describe()}
	effectiveNode := strings.TrimSpace(nodeID)
	if effectiveNode == "" {
		effectiveNode = strings.TrimSpace(c.GetNodeId())
	}
	isRemote := effectiveNode != "" && !node.IsLocal(effectiveNode, selfNodeID)
	if isRemote || showMachine {
		mLabel := effectiveNode
		if mLabel == "" {
			mLabel = selfNodeID
		}
		parts = append(parts, "machine="+mLabel)
	}
	if u := c.GetUpdatedAtUnixMs(); u > 0 {
		parts = append(parts, "updated "+agoText(now.Sub(time.UnixMilli(u))))
	}
	if p := strings.TrimSpace(c.GetParentConversationId()); p != "" {
		parts = append(parts, "sub-agent of "+p)
	}
	if pt := strings.TrimSpace(c.GetProjectTitle()); pt != "" && strings.TrimSpace(c.GetProjectId()) != "" {
		parts = append(parts, fmt.Sprintf("in project %q", pt))
	}
	if c.GetReadOnly() {
		parts = append(parts, "read-only transcript (cannot receive messages)")
	}
	if c.GetArchived() {
		parts = append(parts, "archived")
	}
	if !isRemote && c.GetId() == callerConvID {
		parts = append(parts, "(you)")
	}
	parts = append(parts, sessionLinkOnNode(effectiveNode, c.GetId(), selfNodeID))
	return strings.Join(parts, " · ")
}

func agoText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func clip(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	r := []rune(text)
	return string(r[:max]) + fmt.Sprintf(" … [truncated: %d more characters]", len(r)-max)
}

func oneLine(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > max {
		return string(r[:max]) + "…"
	}
	return text
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
