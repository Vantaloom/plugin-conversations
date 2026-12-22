package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const sessionArchiveDescription = "Archive a Vantaloom session together with all its sub-agent sessions (`archived: true`), or " +
	"bring them all back (`archived: false`). Pass optional `machine` to archive a session on an authorized remote machine. " +
	"Archived sessions leave the main list of the sidebar but keep their history and keep working if they are; nothing is deleted. " +
	"You cannot archive your own session. Use it when your user asks for it; your user approves the change first. There is no tool " +
	"to delete a session: deleting is your user's to do."

func (h *Handler) runSessionArchive(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Machine   string `json:"machine"`
		Archived  *bool  `json:"archived"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	rawID := strings.TrimSpace(p.SessionID)
	switch {
	case rawID == "":
		return "", errors.New("session_id is required (find it with vantaloom_session_list)")
	case p.Archived == nil:
		return "", errors.New("archived is required: true to archive, false to bring back")
	}
	selfID := h.selfNodeID()
	targetNode, id, me, root, err := h.resolveSessionTarget(ctx, caller, rawID, p.Machine, false)
	if err != nil {
		return "", err
	}
	if !node.IsLocal(targetNode, selfID) && !h.callerCanHostSessionOnRemote(me, targetNode) {
		return "", fmt.Errorf("access denied: machine %q is only mounted read-only for this session; archiving sessions on it is denied", targetNode)
	}
	if *p.Archived && id == caller && node.IsLocal(targetNode, selfID) {
		return "", errors.New("you cannot archive your own session; your user can")
	}

	want := *p.Archived
	family, err := h.withSubAgentsOnNode(ctx, targetNode, root)
	if err != nil {
		return "", err
	}
	verb := map[bool]string{true: "archived", false: "unarchived"}[want]
	var changed []string
	for _, c := range family {
		if c.GetArchived() == want {
			continue
		}
		patch := &conversationsv1.UpdateConversationRequest{
			Meta:           metaForNode(targetNode, selfID),
			ConversationId: c.GetId(),
			Archived:       &want,
		}
		if want {
			unpinned := false
			patch.Pinned = &unpinned
		}
		if _, err := h.store.UpdateConversation(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(patch)); err != nil {
			done := "none"
			if len(changed) > 0 {
				done = strings.Join(changed, ", ")
			}
			return "", fmt.Errorf("%s %s: %w (already %s: %s)", strings.TrimSuffix(verb, "d"), c.GetId(), err, verb, done)
		}
		changed = append(changed, c.GetId())
	}

	var b strings.Builder
	subs := len(family) - 1
	switch {
	case len(changed) == 0:
		fmt.Fprintf(&b, "Nothing to do: %s %q", id, titleOf(root))
		if subs > 0 {
			fmt.Fprintf(&b, " and its %d sub-agent sessions", subs)
		}
		fmt.Fprintf(&b, " are already %s.\n", verb)
	default:
		fmt.Fprintf(&b, "%s: %s %q", verb, id, titleOf(root))
		if subs > 0 {
			fmt.Fprintf(&b, " with its %d sub-agent sessions", subs)
		}
		fmt.Fprintf(&b, " (%d changed: %s)\n", len(changed), strings.Join(changed, ", "))
	}
	fmt.Fprintf(&b, "link: %s", sessionLinkOnNode(targetNode, id, selfID))
	return b.String(), nil
}

func (h *Handler) withSubAgentsOnNode(ctx context.Context, targetNode string, root *conversationsv1.ConversationItem) ([]*conversationsv1.ConversationItem, error) {
	selfID := h.selfNodeID()
	filterNode := "local"
	if !node.IsLocal(targetNode, selfID) {
		filterNode = ""
	}
	res, err := h.store.ListConversations(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.ListConversationsRequest{
		Target:          targetForNode(targetNode, selfID),
		FilterNodeId:    filterNode,
		IncludeArchived: true,
		Page:            &commonv1.PageRequest{Limit: 2000},
	}))
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	children := map[string][]*conversationsv1.ConversationItem{}
	for _, c := range res.Msg.GetItems() {
		if p := strings.TrimSpace(c.GetParentConversationId()); p != "" {
			children[p] = append(children[p], c)
		}
	}
	out := []*conversationsv1.ConversationItem{root}
	seen := map[string]bool{root.GetId(): true}
	for i := 0; i < len(out); i++ {
		for _, child := range children[out[i].GetId()] {
			if !seen[child.GetId()] {
				seen[child.GetId()] = true
				out = append(out, child)
			}
		}
	}
	return out, nil
}
