package service

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"vantaloom.dev/plugins/conversations/conversations/store"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

type Handler struct {
	conversationsv1connect.UnimplementedConversationsServiceHandler
	eng *store.Engine
}

func NewHandler(opts store.Options) (*Handler, error) {
	eng, err := store.OpenEngine(opts)
	if err != nil {
		return nil, err
	}
	return &Handler{eng: eng}, nil
}

func (h *Handler) Engine() *store.Engine {
	return h.eng
}

func (h *Handler) Close() error {
	if h.eng != nil {
		return h.eng.Close()
	}
	return nil
}

func (h *Handler) readyEnvelope(rev uint64) *commonv1.AsyncEnvelope {
	nodeID := "local"
	if h != nil && h.eng != nil && h.eng.NodeID() != "" {
		nodeID = h.eng.NodeID()
	}
	return &commonv1.AsyncEnvelope{
		Phase: commonv1.AsyncPhase_ASYNC_PHASE_READY,
		Resource: &commonv1.ResourceMeta{
			Revision:        rev,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			NodeId:          nodeID,
		},
	}
}

func mapStoreErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, store.ErrConversationNotFound),
		errors.Is(err, store.ErrRoundNotFound),
		errors.Is(err, store.ErrBlobNotFound),
		errors.Is(err, store.ErrArtifactNotFound),
		errors.Is(err, store.ErrEventNotFound),
		errors.Is(err, store.ErrQueuedItemNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, store.ErrQueueCASConflict):
		return connect.NewError(connect.CodeAborted, err)
	case errors.Is(err, store.ErrReadOnlyConversation), errors.Is(err, store.ErrTemporaryNotExpired):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, store.ErrInvalidBlobID), errors.Is(err, store.ErrFolderCycle), errors.Is(err, store.ErrInvalidQueuedKind),
		errors.Is(err, store.ErrForkPoolKeyRequired), errors.Is(err, store.ErrInvalidForkOption):
		return connect.NewError(connect.CodeInvalidArgument, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}

func (h *Handler) ListConversations(
	_ context.Context,
	req *connect.Request[conversationsv1.ListConversationsRequest],
) (*connect.Response[conversationsv1.ListConversationsResponse], error) {
	items, meta, folders, tags := h.eng.ListConversations(req.Msg)
	return connect.NewResponse(&conversationsv1.ListConversationsResponse{
		Envelope: h.readyEnvelope(1),
		Items:    items,
		PageMeta: meta,
		Folders:  folders,
		Tags:     tags,
	}), nil
}

func (h *Handler) GetConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.GetConversationRequest],
) (*connect.Response[conversationsv1.GetConversationResponse], error) {
	conv, queued, arts, err := h.eng.GetConversation(req.Msg.GetConversationId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.GetConversationResponse{
		Envelope:     h.readyEnvelope(conv.GetRevision()),
		Conversation: conv,
		Queued:       queued,
		Artifacts:    arts,
	}), nil
}

func (h *Handler) CreateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.CreateConversationRequest],
) (*connect.Response[conversationsv1.CreateConversationResponse], error) {
	conv, err := h.eng.CreateConversation(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.CreateConversationResponse{
		Conversation: conv,
	}), nil
}

func (h *Handler) UpdateConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.UpdateConversationRequest],
) (*connect.Response[conversationsv1.UpdateConversationResponse], error) {
	conv, err := h.eng.UpdateConversation(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.UpdateConversationResponse{
		Conversation: conv,
	}), nil
}

func (h *Handler) DeleteConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.DeleteConversationRequest],
) (*connect.Response[conversationsv1.DeleteConversationResponse], error) {
	if cutoff := req.Msg.GetTemporaryExpiredCutoffUnixMs(); cutoff != 0 {
		// L65 expired-temporary cleanup: checked again under the conversation's lock; nothing kept.
		if req.Msg.GetKeepFilesInUse() {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("temporary_expired_cutoff_unix_ms does not keep files in use"))
		}
		deleted, err := h.eng.DeleteExpiredTemporary(req.Msg.GetConversationId(), cutoff)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		return connect.NewResponse(&conversationsv1.DeleteConversationResponse{Deleted: deleted}), nil
	}
	deleted, kept, err := h.eng.DeleteConversation(req.Msg.GetConversationId(), req.Msg.GetKeepFilesInUse())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.DeleteConversationResponse{
		Deleted:   deleted,
		KeptPaths: kept,
	}), nil
}

func (h *Handler) MarkAllConversationsRead(
	_ context.Context,
	_ *connect.Request[conversationsv1.MarkAllConversationsReadRequest],
) (*connect.Response[conversationsv1.MarkAllConversationsReadResponse], error) {
	cnt, err := h.eng.MarkAllRead()
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.MarkAllConversationsReadResponse{
		UpdatedCount: cnt,
	}), nil
}

func (h *Handler) UpsertFolder(
	_ context.Context,
	req *connect.Request[conversationsv1.UpsertFolderRequest],
) (*connect.Response[conversationsv1.UpsertFolderResponse], error) {
	folder, folders, err := h.eng.UpsertFolder(req.Msg.GetFolderId(), req.Msg.GetName(), req.Msg.GetSortOrder(), req.Msg.ParentFolderId)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.UpsertFolderResponse{
		Folder:  folder,
		Folders: folders,
	}), nil
}

func (h *Handler) DeleteFolder(
	_ context.Context,
	req *connect.Request[conversationsv1.DeleteFolderRequest],
) (*connect.Response[conversationsv1.DeleteFolderResponse], error) {
	folders, err := h.eng.DeleteFolder(req.Msg.GetFolderId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.DeleteFolderResponse{
		Folders: folders,
	}), nil
}

func (h *Handler) ListFoldersAndTags(
	_ context.Context,
	_ *connect.Request[conversationsv1.ListFoldersAndTagsRequest],
) (*connect.Response[conversationsv1.ListFoldersAndTagsResponse], error) {
	folders, tags := h.eng.ListFoldersAndTags()
	return connect.NewResponse(&conversationsv1.ListFoldersAndTagsResponse{
		Folders: folders,
		Tags:    tags,
	}), nil
}

func (h *Handler) UpsertTag(
	_ context.Context,
	req *connect.Request[conversationsv1.UpsertTagRequest],
) (*connect.Response[conversationsv1.UpsertTagResponse], error) {
	tags, err := h.eng.UpsertTag(req.Msg.GetTag(), req.Msg.GetPreviousTag())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.UpsertTagResponse{
		Tags: tags,
	}), nil
}

func (h *Handler) DeleteTag(
	_ context.Context,
	req *connect.Request[conversationsv1.DeleteTagRequest],
) (*connect.Response[conversationsv1.DeleteTagResponse], error) {
	tags, err := h.eng.DeleteTag(req.Msg.GetTag())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.DeleteTagResponse{
		Tags: tags,
	}), nil
}

func (h *Handler) ForkConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.ForkConversationRequest],
) (*connect.Response[conversationsv1.ForkConversationResponse], error) {
	conv, err := h.eng.ForkConversationWithRequest(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.ForkConversationResponse{
		Conversation: conv,
	}), nil
}

func (h *Handler) RecoverConversation(
	_ context.Context,
	req *connect.Request[conversationsv1.RecoverConversationRequest],
) (*connect.Response[conversationsv1.RecoverConversationResponse], error) {
	conv, deleted, err := h.eng.RecoverConversation(req.Msg.GetConversationId(), req.Msg.GetAction())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	h.eng.ResolveConversationWorkspaces(conv)
	return connect.NewResponse(&conversationsv1.RecoverConversationResponse{
		Conversation: conv,
		Deleted:      deleted,
	}), nil
}

func (h *Handler) UploadAttachment(
	_ context.Context,
	req *connect.Request[conversationsv1.UploadAttachmentRequest],
) (*connect.Response[conversationsv1.UploadAttachmentResponse], error) {
	att, err := h.eng.UploadAttachment(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.UploadAttachmentResponse{
		Attachment: att,
	}), nil
}

func (h *Handler) ListArtifacts(
	_ context.Context,
	req *connect.Request[conversationsv1.ListArtifactsRequest],
) (*connect.Response[conversationsv1.ListArtifactsResponse], error) {
	items, meta := h.eng.ListArtifacts(req.Msg.GetConversationId(), req.Msg.GetQuery(), req.Msg.GetPage())
	return connect.NewResponse(&conversationsv1.ListArtifactsResponse{
		Envelope: h.readyEnvelope(1),
		Items:    items,
		PageMeta: meta,
	}), nil
}

func (h *Handler) GetArtifact(
	_ context.Context,
	req *connect.Request[conversationsv1.GetArtifactRequest],
) (*connect.Response[conversationsv1.GetArtifactResponse], error) {
	res, err := h.eng.GetArtifact(req.Msg.GetConversationId(), req.Msg.GetArtifactId(), req.Msg.GetIncludeContent())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) PutArtifact(
	_ context.Context,
	req *connect.Request[conversationsv1.PutArtifactRequest],
) (*connect.Response[conversationsv1.PutArtifactResponse], error) {
	item, err := h.eng.PutArtifact(req.Msg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.PutArtifactResponse{
		Artifact: item,
	}), nil
}

func (h *Handler) DeleteArtifact(
	_ context.Context,
	req *connect.Request[conversationsv1.DeleteArtifactRequest],
) (*connect.Response[conversationsv1.DeleteArtifactResponse], error) {
	deleted, err := h.eng.DeleteArtifact(req.Msg.GetConversationId(), req.Msg.GetArtifactId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&conversationsv1.DeleteArtifactResponse{
		Deleted: deleted,
	}), nil
}

func (h *Handler) WatchConversations(
	ctx context.Context,
	req *connect.Request[conversationsv1.WatchConversationsRequest],
	stream *connect.ServerStream[conversationsv1.WatchConversationsResponse],
) error {
	sub := h.eng.Subscribe(req.Msg.GetActiveConversationId(), req.Msg.GetDirectoryOnly())
	defer h.eng.Unsubscribe(sub)

	folders, tags := h.eng.ListFoldersAndTags()
	nodeID := h.eng.NodeID()
	if err := stream.Send(&conversationsv1.WatchConversationsResponse{
		Header: &commonv1.EntityDeltaHeader{
			StreamSeq:        0,
			Op:               commonv1.DeltaOp_DELTA_OP_RESET,
			OccurredAtUnixMs: time.Now().UnixMilli(),
			NodeId:           nodeID,
		},
		Kind:    conversationsv1.ConversationDeltaKind_CONVERSATION_DELTA_KIND_FOLDERS_UPDATED,
		Folders: folders,
		Tags:    tags,
		NodeId:  nodeID,
	}); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-sub.Chan():
			if !ok {
				return nil
			}
			if conv := msg.GetConversation(); conv != nil {
				h.eng.ResolveConversationWorkspaces(conv)
			}
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
	}
}
