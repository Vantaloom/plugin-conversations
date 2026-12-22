package service

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// ListAgentContextSources gathers, per installed agent, the user-level skills, instruction / memory files and MCP
// servers it reads — each adapter scans its own agent's locations (adapterkit.Spec.ListContextSources) and marks the
// connection modes that see them.
// Fault isolation (P0-01): a single failing or timed-out adapter records its diagnostic message in `AgentContextSources.Error`
// without discarding healthy adapters or blocking `StartTurn`.
func (h *Handler) ListAgentContextSources(
	ctx context.Context,
	req *connect.Request[acphostv1.ListAgentContextSourcesRequest],
) (*connect.Response[acphostv1.ListAgentContextSourcesResponse], error) {
	h.ensureAdaptersSynced(ctx)
	rts, err := h.ListAgentRuntimes(ctx, connect.NewRequest(&acphostv1.ListAgentRuntimesRequest{}))
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*acphostv1.AgentRuntimeDescriptor, len(rts.Msg.GetRuntimes()))
	for _, rt := range rts.Msg.GetRuntimes() {
		byID[rt.GetId()] = rt
	}
	ovState, _ := h.overridesStore.Get()

	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		agents []*acphostv1.AgentContextSources
	)
	for rtID, cli := range h.activeAdapterClients() {
		desc := byID[rtID]
		if desc == nil || ovState.Overrides[rtID].Disabled {
			continue
		}
		syncEnabled := !ovState.Overrides[rtID].DisableContextSync && !desc.GetContextSyncDisabled()
		wg.Go(func() {
			lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			res, err := cli.ListContextSources(lCtx, connect.NewRequest(&acphostv1.AcpAdapterServiceListContextSourcesRequest{
				ExtraBinDirs:   h.extraBinDirsForRuntime(rtID),
				WorkspaceRoots: req.Msg.GetWorkspaceRoots(),
			}))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				agents = append(agents, &acphostv1.AgentContextSources{
					RuntimeId:   rtID,
					DisplayName: desc.GetName(),
					Supported:   false,
					SyncEnabled: syncEnabled,
					Error:       err.Error(),
				})
				return
			}
			agents = append(agents, &acphostv1.AgentContextSources{
				RuntimeId:   rtID,
				DisplayName: desc.GetName(),
				Supported:   res.Msg.GetSupported(),
				Sources:     res.Msg.GetSources(),
				SyncEnabled: syncEnabled,
			})
		})
	}
	wg.Wait()
	slices.SortFunc(agents, func(a, b *acphostv1.AgentContextSources) int {
		return cmp.Or(
			cmp.Compare(byID[a.GetRuntimeId()].GetSortOrder(), byID[b.GetRuntimeId()].GetSortOrder()),
			cmp.Compare(a.GetRuntimeId(), b.GetRuntimeId()),
		)
	})
	return connect.NewResponse(&acphostv1.ListAgentContextSourcesResponse{Agents: agents}), nil
}
