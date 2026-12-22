package conversations

import (
	"context"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
)

// sessionFolders forwards fork / delete of a conversation to its file folder (builtin.session-files).
type sessionFolders struct {
	client session_filesv1connect.SessionFilesServiceClient
}

func (f sessionFolders) Fork(ctx context.Context, sourceID, targetID string) (store.ForkedDownloads, error) {
	src, err := f.client.ResolveSession(ctx, connect.NewRequest(&sessionfilesv1.ResolveSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: sourceID,
	}))
	if err != nil {
		return store.ForkedDownloads{}, err
	}
	res, err := f.client.ForkSession(ctx, connect.NewRequest(&sessionfilesv1.ForkSessionRequest{
		Meta:                 &commonv1.CommandMeta{TargetNodeId: "local"},
		SourceConversationId: sourceID,
		TargetConversationId: targetID,
	}))
	if err != nil {
		return store.ForkedDownloads{}, err
	}
	return store.ForkedDownloads{Source: src.Msg.GetPaths().GetDownloads(), Target: res.Msg.GetPaths().GetDownloads()}, nil
}

func (f sessionFolders) Delete(ctx context.Context, conversationID string, keepInUse bool) ([]string, error) {
	res, err := f.client.DeleteSession(ctx, connect.NewRequest(&sessionfilesv1.DeleteSessionRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: conversationID,
		KeepInUse:      keepInUse,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetKeptPaths(), nil
}
