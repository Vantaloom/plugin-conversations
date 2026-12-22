package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// adapterOverrideFor is the override an adapter call runs under: the agent's own, else its base adapter's.
func (h *Handler) adapterOverrideFor(rtID, baseRtID string) *acphostv1.RuntimeOverrideConfig {
	ovState, _ := h.overridesStore.Get()
	if persisted, ok := ovState.Overrides[rtID]; ok {
		return persistedToProtoOverride(persisted)
	}
	if persisted, ok := ovState.Overrides[baseRtID]; ok {
		return persistedToProtoOverride(persisted)
	}
	return nil
}

// ListExternalSessions lists the agent's own sessions on this machine (「导入已有会话」, L45). With runtime_id the
// agent's adapter answers for that agent's store, one page; an adapter error is returned as is, never an empty list.
// Without runtime_id every active adapter is asked and the pages are merged newest first. Each session is marked with
// the conversation it was already imported as, its imported round range, and whether its folder is gone.
func (h *Handler) ListExternalSessions(
	ctx context.Context,
	req *connect.Request[acphostv1.ListExternalSessionsRequest],
) (*connect.Response[acphostv1.ListExternalSessionsResponse], error) {
	h.ensureAdaptersSynced(ctx)
	clients := h.activeAdapterClients()
	limit := req.Msg.GetLimit()
	if limit == 0 {
		limit = 50
	}
	adapterReq := func(rtID, baseRtID string, offset, lim uint32) *acphostv1.AcpAdapterServiceListExternalSessionsRequest {
		return &acphostv1.AcpAdapterServiceListExternalSessionsRequest{
			WorkspaceCwd: req.Msg.GetWorkspaceCwd(),
			Limit:        lim,
			Offset:       offset,
			Query:        req.Msg.GetQuery(),
			ExtraBinDirs: h.extraBinDirsForRuntime(baseRtID),
			UserOverride: h.adapterOverrideFor(rtID, baseRtID),
		}
	}

	var (
		sessions       []*acphostv1.ExternalSessionSummary
		total          uint32
		storeDirs      []string
		legacyProjects []*acphostv1.LegacyProjectSummary
	)
	if rtID := strings.TrimSpace(req.Msg.GetRuntimeId()); rtID != "" {
		baseRtID := h.resolveBaseRuntimeID(rtID)
		cli, ok := clients[baseRtID]
		if !ok {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("adapter %q (base %q) is not active", rtID, baseRtID))
		}
		res, err := cli.ListExternalSessions(ctx, connect.NewRequest(adapterReq(rtID, baseRtID, req.Msg.GetOffset(), limit)))
		if err != nil {
			return nil, err
		}
		sessions, total, storeDirs, legacyProjects = res.Msg.GetSessions(), res.Msg.GetTotal(), res.Msg.GetStoreDirs(), res.Msg.GetLegacyProjects()
	} else {
		ids := make([]string, 0, len(clients))
		for id := range clients {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			res, err := clients[id].ListExternalSessions(ctx, connect.NewRequest(adapterReq(id, id, 0, req.Msg.GetOffset()+limit)))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", id, err)
			}
			sessions = append(sessions, res.Msg.GetSessions()...)
			total += res.Msg.GetTotal()
			storeDirs = append(storeDirs, res.Msg.GetStoreDirs()...)
			legacyProjects = append(legacyProjects, res.Msg.GetLegacyProjects()...)
		}
		slices.SortStableFunc(sessions, func(a, b *acphostv1.ExternalSessionSummary) int {
			return cmp.Compare(b.GetUpdatedAtUnixMs(), a.GetUpdatedAtUnixMs())
		})
		offset := min(int(req.Msg.GetOffset()), len(sessions))
		sessions = sessions[offset:min(offset+int(limit), len(sessions))]
	}

	if err := h.markExternalSessions(ctx, sessions); err != nil {
		return nil, err
	}
	return connect.NewResponse(&acphostv1.ListExternalSessionsResponse{
		Envelope: &commonv1.AsyncEnvelope{
			Phase: commonv1.AsyncPhase_ASYNC_PHASE_READY,
			Resource: &commonv1.ResourceMeta{
				Revision:        h.revSeq.Add(1),
				UpdatedAtUnixMs: time.Now().UnixMilli(),
				NodeId:          "local",
			},
		},
		Sessions:       sessions,
		Total:          total,
		StoreDirs:      storeDirs,
		LegacyProjects: legacyProjects,
	}), nil
}

// markExternalSessions fills in what only the host knows: the conversation a session was imported as, its imported
// range metadata, and whether its folder still exists on this machine.
func (h *Handler) markExternalSessions(ctx context.Context, sessions []*acphostv1.ExternalSessionSummary) error {
	keys := make([]string, len(sessions))
	for i, s := range sessions {
		keys[i] = importKey(h.resolveBaseRuntimeID(s.GetRuntimeId()), s.GetSessionId(), s.GetSourcePath())
		if cwd := strings.TrimSpace(s.GetCwd()); cwd != "" {
			s.CwdMissing = !isDir(cwd)
		}
	}
	if h.convClient == nil {
		return nil
	}
	records, err := h.importedRecords(ctx, keys)
	if err != nil {
		return err
	}
	for i, s := range sessions {
		if rec, ok := records[keys[i]]; ok {
			s.ImportedConversationId = rec.ConversationID
			s.ImportedRounds = rec.ImportedRounds
			s.TotalSourceRounds = rec.TotalRounds
			s.PartialImport = rec.Partial
		}
	}
	return nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// ImportExternalSession turns one of the agent's own sessions into a Vantaloom conversation of that agent (L45 / L90).
// Supports optional tail slicing via last_n_rounds (>= 1) and safe range-expanding re-import of partially imported
// sessions without losing post-import user turns.
func (h *Handler) ImportExternalSession(
	ctx context.Context,
	req *connect.Request[acphostv1.ImportExternalSessionRequest],
) (*connect.Response[acphostv1.ImportExternalSessionResponse], error) {
	if h.convClient == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("conversations store is unavailable"))
	}
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	extID, srcPath := strings.TrimSpace(req.Msg.GetExternalSessionId()), strings.TrimSpace(req.Msg.GetSourcePath())
	if extID == "" && srcPath == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("external_session_id or source_path is required"))
	}
	if req.Msg.LastNRounds != nil && req.Msg.GetLastNRounds() <= 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("last_n_rounds must be a positive integer"))
	}
	baseRtID := h.resolveBaseRuntimeID(rtID)

	key := importKey(baseRtID, extID, srcPath)
	unlock := h.lockImport(key)
	defer unlock()

	existing, existingRec, err := h.existingImport(ctx, key)
	if err != nil {
		return nil, err
	}
	if existing != nil && !req.Msg.GetReimport() {
		var cwd string
		if roots := existing.GetWorkspaceRoots(); len(roots) > 0 {
			cwd = roots[0]
		}
		return connect.NewResponse(&acphostv1.ImportExternalSessionResponse{
			ConversationId:    existing.GetId(),
			Title:             existing.GetTitle(),
			Cwd:               cwd,
			ImportedRounds:    existingRec.ImportedRounds,
			TotalSourceRounds: existingRec.TotalRounds,
			AlreadyImported:   true,
			CwdBound:          cwd != "",
			PartialImport:     existingRec.Partial,
		}), nil
	}

	var preservePrevious bool
	var previousConvID string
	var restoreRec *importedSessionRecord
	if existing != nil {
		preservePrevious, err = h.conversationHasPostImportActivity(ctx, existing)
		if err != nil {
			return nil, err
		}
		previousConvID = existing.GetId()
		cp := existingRec
		restoreRec = &cp
	}

	h.ensureAdaptersSynced(ctx)
	adapterCli, ok := h.activeAdapterClients()[baseRtID]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("adapter %q (base %q) is not active", rtID, baseRtID))
	}
	impRes, err := adapterCli.ImportExternalSession(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceImportExternalSessionRequest{
		SessionId:    extID,
		SourcePath:   srcPath,
		ExtraBinDirs: h.extraBinDirsForRuntime(baseRtID),
		UserOverride: h.adapterOverrideFor(rtID, baseRtID),
		LastNRounds:  req.Msg.LastNRounds,
	}))
	if err != nil {
		return nil, err
	}
	rounds := slices.DeleteFunc(slices.Clone(impRes.Msg.GetRounds()), func(r *acphostv1.CanonicalRound) bool {
		return r == nil || len(r.GetItems()) == 0
	})
	totalSourceRounds := impRes.Msg.GetTotalRounds()
	if uint32(len(rounds)) > totalSourceRounds {
		totalSourceRounds = uint32(len(rounds))
	}
	if req.Msg.LastNRounds != nil {
		n := int(req.Msg.GetLastNRounds())
		if len(rounds) > n {
			rounds = rounds[len(rounds)-n:]
		}
	}
	if len(rounds) == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the session has no messages to import"))
	}
	partial := totalSourceRounds > uint32(len(rounds))

	convID := strings.TrimSpace(req.Msg.GetTargetConversationId())
	if convID != "" {
		if _, exists, err := h.conversationOf(ctx, convID); err != nil {
			return nil, err
		} else if exists {
			return nil, connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("conversation %q already exists", convID))
		}
	}
	title := strings.TrimSpace(impRes.Msg.GetTitle())
	if title == "" {
		title = strings.TrimSpace(req.Msg.GetRuntimeName())
	}
	cwd := strings.TrimSpace(impRes.Msg.GetCwd())
	var roots []string
	if cwd != "" && isDir(cwd) {
		roots = []string{filepath.Clean(cwd)}
	}
	runtimeName := strings.TrimSpace(req.Msg.GetRuntimeName())
	if runtimeName == "" {
		runtimeName = rtID
	}
	var importedProjID, importedProjTitle string
	if req.Msg.GetImportAssociatedProject() && impRes.Msg.GetLegacyProject() != nil {
		importedProjID, importedProjTitle = h.resolveOrCreateLegacyProject(ctx, impRes.Msg.GetLegacyProject())
	}
	folderID := req.Msg.GetFolderId()
	if importedProjID != "" {
		folderID = ""
	}
	createRes, err := h.convClient.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		Meta:                     &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:           convID,
		Title:                    title,
		NodeId:                   "local",
		Runtime:                  rtID,
		RuntimeName:              runtimeName,
		ProjectId:                importedProjID,
		ProjectTitle:             importedProjTitle,
		FolderId:                 folderID,
		WorkspaceRoots:           roots,
		TrackMode:                strings.TrimSpace(req.Msg.GetTrackMode()),
		ConnectionPoolKey:        strings.TrimSpace(req.Msg.GetConnectionPoolKey()),
		LaunchConfigJson:         strings.TrimSpace(req.Msg.GetLaunchConfigJson()),
		AllowedModelsInitialized: req.Msg.GetAllowedModelsInitialized(),
	}))
	if err != nil {
		return nil, err
	}
	convID = createRes.Msg.GetConversation().GetId()
	record := importedSessionRecord{
		ConversationID:   convID,
		SourcePath:       srcPath,
		ImportedAtUnixMs: time.Now().UnixMilli(),
		ImportedRounds:   uint32(len(rounds)),
		TotalRounds:      totalSourceRounds,
		Partial:          partial,
	}
	if restoreRec == nil {
		if err := h.putImportRecord(key, &record); err != nil {
			return nil, h.discardImport(ctx, key, convID, nil, err)
		}
	}
	h.sessMu.Lock()
	if len(roots) > 0 {
		h.convRoots[convID] = roots
	} else {
		delete(h.convRoots, convID)
	}
	h.sessMu.Unlock()

	importedRounds, importedEvents, err := h.writeImportedRounds(ctx, convID, rtID, cwd, roots, rounds, totalSourceRounds)
	if err != nil {
		return nil, h.discardImport(ctx, key, convID, restoreRec, err)
	}
	if err := h.finishImportedConversation(ctx, convID); err != nil {
		return nil, h.discardImport(ctx, key, convID, restoreRec, err)
	}
	record.Done = true
	record.ImportedRounds = importedRounds
	if err := h.putImportRecord(key, &record); err != nil {
		return nil, h.discardImport(ctx, key, convID, restoreRec, err)
	}

	if previousConvID != "" && previousConvID != convID && !preservePrevious {
		_ = h.deleteConversation(context.WithoutCancel(ctx), previousConvID)
		h.sessMu.Lock()
		delete(h.convRoots, previousConvID)
		h.sessMu.Unlock()
	}

	return connect.NewResponse(&acphostv1.ImportExternalSessionResponse{
		ConversationId:                convID,
		Title:                         title,
		Cwd:                           cwd,
		ImportedRounds:                importedRounds,
		ImportedEvents:                importedEvents,
		CwdBound:                      len(roots) > 0,
		TotalSourceRounds:             totalSourceRounds,
		PartialImport:                 partial,
		PreviousConversationPreserved: previousConvID != "" && preservePrevious,
		PreviousConversationId:        previousConvID,
		ImportedProjectId:             importedProjID,
	}), nil
}

// finishImportedConversation puts a freshly imported conversation at the top of the list, unread (L54).
func (h *Handler) finishImportedConversation(ctx context.Context, convID string) error {
	running, pending, unread := false, false, true
	pendingSource := "acp-host"
	if _, err := h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:                  &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId:        convID,
		Running:               &running,
		PendingApproval:       &pending,
		PendingApprovalSource: &pendingSource,
		Unread:                &unread,
	})); err != nil {
		return fmt.Errorf("mark the imported conversation unread: %w", err)
	}
	return nil
}

// discardImport removes a conversation an import could not finish (even when the request was canceled) and restores
// or clears its ledger record, returning the cause with any cleanup failure so leftovers are never silent.
func (h *Handler) discardImport(ctx context.Context, key, convID string, restoreRec *importedSessionRecord, cause error) error {
	cleanCtx := context.WithoutCancel(ctx)
	if err := h.deleteConversation(cleanCtx, convID); err != nil {
		return fmt.Errorf("%w (the half-imported conversation %s could not be removed: %v)", cause, convID, err)
	}
	h.sessMu.Lock()
	delete(h.convRoots, convID)
	h.sessMu.Unlock()
	if err := h.putImportRecord(key, restoreRec); err != nil {
		return fmt.Errorf("%w (the import record could not be restored: %v)", cause, err)
	}
	return cause
}

func (h *Handler) ExportExternalSession(
	ctx context.Context,
	req *connect.Request[acphostv1.ExportExternalSessionRequest],
) (*connect.Response[acphostv1.ExportExternalSessionResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if convID == "" || rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and runtime_id are required"))
	}
	baseRtID := h.resolveBaseRuntimeID(rtID)

	h.ensureAdaptersSynced(ctx)
	clients := h.activeAdapterClients()
	adapterCli, ok := clients[baseRtID]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("adapter %q (base %q) is not active", rtID, baseRtID))
	}

	rounds, title, primaryCwd, err := h.loadCanonicalRounds(ctx, convID, "")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if len(rounds) == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("conversation %q has no completed rounds to export", convID))
	}

	ovProto := h.adapterOverrideFor(rtID, baseRtID)

	expRes, err := adapterCli.ExportExternalSession(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceExportExternalSessionRequest{
		ConversationId:  convID,
		Title:           title,
		Cwd:             primaryCwd,
		DestinationPath: req.Msg.GetDestinationPath(),
		Rounds:          rounds,
		ExtraBinDirs:    h.extraBinDirsForRuntime(baseRtID),
		UserOverride:    ovProto,
	}))
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&acphostv1.ExportExternalSessionResponse{
		ConversationId:    convID,
		RuntimeId:         rtID,
		ExportedSessionId: expRes.Msg.GetExportedSessionId(),
		ExportedPath:      expRes.Msg.GetExportedPath(),
		BytesWritten:      expRes.Msg.GetBytesWritten(),
		ExportedRounds:    uint32(len(rounds)),
	}), nil
}
