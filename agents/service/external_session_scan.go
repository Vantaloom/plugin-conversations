package service

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	projectsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1/projectsv1connect"
)

// ScanExternalSessions streams real-time scan progress (`scanned`, `total`, `current_label`)
// on explicit user trigger (`S101-07`, never auto-triggered on boot).
func (h *Handler) ScanExternalSessions(
	ctx context.Context,
	req *connect.Request[acphostv1.ScanExternalSessionsRequest],
	stream *connect.ServerStream[acphostv1.ScanExternalSessionsResponse],
) error {
	h.ensureAdaptersSynced(ctx)
	clients := h.activeAdapterClients()
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())

	if rtID != "" {
		baseRtID := h.resolveBaseRuntimeID(rtID)
		cli, ok := clients[baseRtID]
		if !ok {
			return connect.NewError(connect.CodeNotFound, fmt.Errorf("adapter %q (base %q) is not active", rtID, baseRtID))
		}
		sub, err := cli.ScanExternalSessions(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceScanExternalSessionsRequest{
			WorkspaceCwd:   req.Msg.GetWorkspaceCwd(),
			CustomStoreDir: req.Msg.GetCustomStoreDir(),
			Query:          req.Msg.GetQuery(),
			ExtraBinDirs:   h.extraBinDirsForRuntime(baseRtID),
			UserOverride:   h.adapterOverrideFor(rtID, baseRtID),
		}))
		if err != nil {
			return err
		}
		defer sub.Close()
		for sub.Receive() {
			msg := sub.Msg()
			if len(msg.GetSessions()) > 0 {
				if mErr := h.markExternalSessions(ctx, msg.GetSessions()); mErr != nil {
					return mErr
				}
			}
			if err := stream.Send(&acphostv1.ScanExternalSessionsResponse{
				Scanned:        msg.GetScanned(),
				Total:          msg.GetTotal(),
				CurrentLabel:   msg.GetCurrentLabel(),
				Done:           msg.GetDone(),
				Sessions:       msg.GetSessions(),
				LegacyProjects: msg.GetLegacyProjects(),
				StoreDirs:      msg.GetStoreDirs(),
				SkippedCorrupt: msg.GetSkippedCorrupt(),
			}); err != nil {
				return err
			}
		}
		return sub.Err()
	}

	ids := make([]string, 0, len(clients))
	for id := range clients {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var allSessions []*acphostv1.ExternalSessionSummary
	var allProjects []*acphostv1.LegacyProjectSummary
	var allStores []string
	var totalScanned, totalSkipped uint32

	for idx, id := range ids {
		sub, err := clients[id].ScanExternalSessions(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceScanExternalSessionsRequest{
			WorkspaceCwd:   req.Msg.GetWorkspaceCwd(),
			CustomStoreDir: req.Msg.GetCustomStoreDir(),
			Query:          req.Msg.GetQuery(),
			ExtraBinDirs:   h.extraBinDirsForRuntime(id),
			UserOverride:   h.adapterOverrideFor(id, id),
		}))
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		for sub.Receive() {
			msg := sub.Msg()
			if !msg.GetDone() {
				_ = stream.Send(&acphostv1.ScanExternalSessionsResponse{
					Scanned:      totalScanned + msg.GetScanned(),
					Total:        totalScanned + msg.GetTotal(),
					CurrentLabel: fmt.Sprintf("[%s] %s", id, msg.GetCurrentLabel()),
					Done:         false,
				})
				continue
			}
			totalScanned += msg.GetTotal()
			totalSkipped += msg.GetSkippedCorrupt()
			allSessions = append(allSessions, msg.GetSessions()...)
			allProjects = append(allProjects, msg.GetLegacyProjects()...)
			allStores = append(allStores, msg.GetStoreDirs()...)
		}
		_ = sub.Close()
		if sErr := sub.Err(); sErr != nil {
			return fmt.Errorf("%s: %w", id, sErr)
		}
		_ = idx
	}

	slices.SortStableFunc(allSessions, func(a, b *acphostv1.ExternalSessionSummary) int {
		return cmp.Compare(b.GetUpdatedAtUnixMs(), a.GetUpdatedAtUnixMs())
	})
	if err := h.markExternalSessions(ctx, allSessions); err != nil {
		return err
	}
	return stream.Send(&acphostv1.ScanExternalSessionsResponse{
		Scanned:        totalScanned,
		Total:          totalScanned,
		Done:           true,
		Sessions:       allSessions,
		LegacyProjects: allProjects,
		StoreDirs:      allStores,
		SkippedCorrupt: totalSkipped,
	})
}

// resolveOrCreateLegacyProject finds an existing project with the same title in `builtin.projects`
// or creates one with the legacy project's workspace folders (`S101-07`).
func (h *Handler) resolveOrCreateLegacyProject(ctx context.Context, lp *acphostv1.LegacyProjectSummary) (projectID, projectTitle string) {
	if lp == nil || strings.TrimSpace(lp.GetName()) == "" || h.env.KernelURL == "" {
		return "", ""
	}
	projCli := projectsv1connect.NewProjectsServiceClient(h.env.CapabilityClient("projects"), h.env.KernelURL)
	title := strings.TrimSpace(lp.GetName())

	if listRes, err := projCli.ListProjects(ctx, connect.NewRequest(&projectsv1.ListProjectsRequest{
		Target: &commonv1.NodeTarget{NodeId: "local"},
	})); err == nil {
		for _, p := range listRes.Msg.GetProjects() {
			if strings.EqualFold(strings.TrimSpace(p.GetTitle()), title) {
				return p.GetId(), p.GetTitle()
			}
		}
	}

	var validRoots []string
	for _, f := range lp.GetFolderPaths() {
		if f != "" && isDir(f) {
			validRoots = append(validRoots, filepath.Clean(f))
		}
	}
	createRes, err := projCli.CreateProject(ctx, connect.NewRequest(&projectsv1.CreateProjectRequest{
		Meta:  &commonv1.CommandMeta{TargetNodeId: "local"},
		Title: title,
		Template: &projectsv1.ProjectTemplate{
			WorkspaceRoots: validRoots,
		},
	}))
	if err != nil || createRes.Msg.GetProject() == nil {
		return "", ""
	}
	return createRes.Msg.GetProject().GetId(), createRes.Msg.GetProject().GetTitle()
}
