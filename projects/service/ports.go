package service

import (
	"context"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	sessionfilesv1 "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
)

// The two capabilities this plugin calls by name (plugin.json inject). Narrow interfaces, satisfied by the generated
// clients; the directory stream (WatchConversations) is driven from main.go and fed in through OnDirectoryDelta.

// Conversations is the conversation store: who is in which project (the truth is the conversation record's
// project_id), and moving conversations out of a deleted project.
type Conversations interface {
	GetConversation(context.Context, *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error)
	ListConversations(context.Context, *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error)
	UpdateConversation(context.Context, *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error)
	UpsertFolder(context.Context, *connect.Request[conversationsv1.UpsertFolderRequest]) (*connect.Response[conversationsv1.UpsertFolderResponse], error)
}

// SessionFiles resolves a conversation's scratchpad (builtin.session-files): its copy of the shared folder lives there.
type SessionFiles interface {
	ResolveSession(context.Context, *connect.Request[sessionfilesv1.ResolveSessionRequest]) (*connect.Response[sessionfilesv1.ResolveSessionResponse], error)
}
