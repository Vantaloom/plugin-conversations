package service

import (
	"context"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
)

// Narrow capability interfaces satisfied by generated Connect clients.

type conversationStore interface {
	GetConversation(context.Context, *connect.Request[conversationsv1.GetConversationRequest]) (*connect.Response[conversationsv1.GetConversationResponse], error)
	ListConversations(context.Context, *connect.Request[conversationsv1.ListConversationsRequest]) (*connect.Response[conversationsv1.ListConversationsResponse], error)
	GetTimelineIndex(context.Context, *connect.Request[conversationsv1.GetTimelineIndexRequest]) (*connect.Response[conversationsv1.GetTimelineIndexResponse], error)
	ListRounds(context.Context, *connect.Request[conversationsv1.ListRoundsRequest]) (*connect.Response[conversationsv1.ListRoundsResponse], error)
	GetRoundEvents(context.Context, *connect.Request[conversationsv1.GetRoundEventsRequest]) (*connect.Response[conversationsv1.GetRoundEventsResponse], error)
	ReadConversationBlob(context.Context, *connect.Request[conversationsv1.ReadConversationBlobRequest]) (*connect.Response[conversationsv1.ReadConversationBlobResponse], error)
	AppendQueuedPrompt(context.Context, *connect.Request[conversationsv1.AppendQueuedPromptRequest]) (*connect.Response[conversationsv1.AppendQueuedPromptResponse], error)
	ForkConversation(context.Context, *connect.Request[conversationsv1.ForkConversationRequest]) (*connect.Response[conversationsv1.ForkConversationResponse], error)
	CreateConversation(context.Context, *connect.Request[conversationsv1.CreateConversationRequest]) (*connect.Response[conversationsv1.CreateConversationResponse], error)
	UpdateConversation(context.Context, *connect.Request[conversationsv1.UpdateConversationRequest]) (*connect.Response[conversationsv1.UpdateConversationResponse], error)
}

type inboxWaker interface {
	WakeConversation(context.Context, *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error)
}

type loomNetClient interface {
	GetFleetSnapshot(context.Context, *connect.Request[loomnetv1.GetFleetSnapshotRequest]) (*connect.Response[loomnetv1.GetFleetSnapshotResponse], error)
}

type folderGate interface {
	CheckActionGrant(context.Context, *connect.Request[harnessv1.CheckActionGrantRequest]) (*connect.Response[harnessv1.CheckActionGrantResponse], error)
}

type directoryWatchClient interface {
	WatchConversations(context.Context, *connect.Request[conversationsv1.WatchConversationsRequest]) (*connect.ServerStreamForClient[conversationsv1.WatchConversationsResponse], error)
}
