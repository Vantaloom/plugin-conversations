package service

import (
	"context"
	"encoding/json"
	"fmt"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const sessionRenameDescription = "Rename a Vantaloom session: `title` is its new title (one line). Omit `session_id` to rename " +
	"your own session; pass optional `machine` to rename a session on an authorized remote machine. Use it when your user asks for it; " +
	"your user approves the change first."

func (h *Handler) runSessionRename(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Machine   string `json:"machine"`
		Title     string `json:"title"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	title, err := oneLineTitle(p.Title, true)
	if err != nil {
		return "", err
	}
	selfID := h.selfNodeID()
	targetNode, id, me, c, err := h.resolveSessionTarget(ctx, caller, p.SessionID, p.Machine, false)
	if err != nil {
		return "", err
	}
	if !node.IsLocal(targetNode, selfID) && !h.callerCanHostSessionOnRemote(me, targetNode) {
		return "", fmt.Errorf("access denied: machine %q is only mounted read-only for this session; renaming sessions on it is denied", targetNode)
	}
	old := titleOf(c)
	if _, err := h.store.UpdateConversation(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           metaForNode(targetNode, selfID),
		ConversationId: id,
		Title:          &title,
	})); err != nil {
		return "", fmt.Errorf("rename %s: %w", id, err)
	}
	return fmt.Sprintf("renamed: %s from %q to %q\nlink: %s", id, old, title, sessionLinkOnNode(targetNode, id, selfID)), nil
}
