package store

import (
	"maps"
	"slices"
	"strings"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

func (e *Engine) UpdateConversation(req *conversationsv1.UpdateConversationRequest) (*conversationsv1.ConversationItem, error) {
	id := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(id)
	if ce == nil {
		return nil, ErrConversationNotFound
	}

	// Resolve outside the write lock. An unavailable optional fleet provider
	// leaves the previous machine identity intact.
	var routes map[string]string
	if e.hubRoutes != nil {
		ce.mu.RLock()
		hasCandidate := mightReferenceHub(nil, ce.header.GetRemoteWorkspaces(), ce.header.GetAccessibleMachineIds())
		ce.mu.RUnlock()
		if hasCandidate || mightReferenceHub(req.GetWorkspaceRoots(), req.GetRemoteWorkspaces(), req.GetAccessibleMachineIds()) {
			routes = e.hubRoutes()
		}
	}

	ce.writeMu.Lock()
	ce.mu.Lock()
	if ce.deleted {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return nil, ErrConversationNotFound
	}
	if expRev := req.GetMeta().GetExpectedRevision(); expRev > 0 && ce.header.GetRevision() != expRev {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return nil, ErrQueueCASConflict
	}

	now := time.Now().UnixMilli()
	h := ce.header
	// Apply partial edits to the same canonical view returned by Get/List.
	e.applyHubRoutes(h, routes)
	if req.Title != nil {
		clean, _ := arena.NormalizeLF(strings.TrimSpace(req.GetTitle()))
		if clean != "" {
			h.Title = clean
		}
	}
	if req.Done != nil {
		h.Done = req.GetDone()
	}
	if req.Pinned != nil {
		h.Pinned = req.GetPinned()
	}
	if req.Archived != nil {
		h.Archived = req.GetArchived()
		if h.Archived {
			h.Pinned = false
		}
	}
	if req.Unread != nil {
		h.Unread = req.GetUnread()
	}
	if req.FolderId != nil {
		h.FolderId = strings.TrimSpace(req.GetFolderId())
	}
	if req.ProjectId != nil {
		h.ProjectId = strings.TrimSpace(req.GetProjectId())
		if h.ProjectId == "" {
			h.ProjectTitle = ""
		}
	}
	if req.ProjectTitle != nil && h.GetProjectId() != "" {
		if clean, _ := arena.NormalizeLF(strings.TrimSpace(req.GetProjectTitle())); clean != "" {
			h.ProjectTitle = clean
		}
	}
	if req.Branch != nil {
		h.Branch = strings.TrimSpace(req.GetBranch())
	}
	if req.Preset != nil {
		h.Preset = strings.TrimSpace(req.GetPreset())
	}
	if req.Runtime != nil {
		h.Runtime = strings.TrimSpace(req.GetRuntime())
	}
	if req.RuntimeName != nil {
		h.RuntimeName = strings.TrimSpace(req.GetRuntimeName())
	}
	if req.Running != nil {
		h.Running = req.GetRunning()
		if h.Running && h.RunStartedAtUnixMs == 0 {
			h.RunStartedAtUnixMs = now
		} else if !h.Running {
			h.RunStartedAtUnixMs = 0
		}
	}
	if req.PendingApproval != nil {
		src := strings.TrimSpace(req.GetPendingApprovalSource())
		if req.GetPendingApproval() {
			if ce.pendingBy == nil {
				ce.pendingBy = map[string]bool{}
			}
			ce.pendingBy[src] = true
		} else {
			delete(ce.pendingBy, src)
		}
		h.PendingApproval = len(ce.pendingBy) > 0
	}
	if req.GetReplaceTags() {
		h.Tags = slices.Clone(req.GetTags())
	}
	if req.GetReplaceWorkspaceRoots() || req.GetReplaceRemoteWorkspaces() || req.GetReplaceAccessibleMachineIds() {
		rawRoots := h.GetWorkspaceRoots()
		if req.GetReplaceWorkspaceRoots() {
			rawRoots = req.GetWorkspaceRoots()
		}
		rawRemote := h.GetRemoteWorkspaces()
		if req.GetReplaceRemoteWorkspaces() {
			rawRemote = req.GetRemoteWorkspaces()
		}
		rawAcc := h.GetAccessibleMachineIds()
		if req.GetReplaceAccessibleMachineIds() {
			rawAcc = req.GetAccessibleMachineIds()
		}
		localRoots, remoteMounts, accessibleMachines := canonicalizeConversationWorkspaces(
			rawRoots,
			rawRemote,
			rawAcc,
			e.nodeID,
			routes,
		)
		h.WorkspaceRoots = localRoots
		h.RemoteWorkspaces = remoteMounts
		h.AccessibleMachineIds = accessibleMachines
	}
	if req.GetReplacePullRequests() {
		h.PullRequests = slices.Clone(req.GetPullRequests())
	}
	if req.SortOrder != nil {
		h.SortOrder = req.GetSortOrder()
	}
	if req.TrackMode != nil {
		h.TrackMode = strings.TrimSpace(req.GetTrackMode())
	}
	if req.ConnectionPoolKey != nil {
		h.ConnectionPoolKey = strings.TrimSpace(req.GetConnectionPoolKey())
	}
	if req.GetReplaceAllowedModelIds() {
		h.AllowedModelIds = slices.Clone(req.GetAllowedModelIds())
		h.AllowedModelsInitialized = true
		h.SubagentModelIds = subagentModelsWithin(h.GetSubagentModelIds(), h.GetAllowedModelIds())
	}
	if req.GetReplaceSubagentModelIds() {
		h.SubagentModelIds = subagentModelsWithin(req.GetSubagentModelIds(), h.GetAllowedModelIds())
	}
	if req.GetReplaceSubagentModelSlots() {
		h.SubagentModelSlots = maps.Clone(req.GetSubagentModelSlots())
	}
	h.SubagentModelSlots = subagentSlotsWithin(h.GetSubagentModelSlots(), h.GetSubagentModelIds())
	if req.SubagentInheritDisabled != nil {
		h.SubagentInheritDisabled = req.GetSubagentInheritDisabled()
	}
	if req.ActiveModelId != nil {
		h.ActiveModelId = strings.TrimSpace(req.GetActiveModelId())
	}
	if req.ActiveEffort != nil {
		h.ActiveEffort = strings.TrimSpace(req.GetActiveEffort())
	}
	if req.ActiveModeId != nil {
		h.ActiveModeId = strings.TrimSpace(req.GetActiveModeId())
	}
	if req.LaunchConfigJson != nil {
		h.LaunchConfigJson = strings.TrimSpace(req.GetLaunchConfigJson())
	}
	if req.ContextUsedTokens != nil {
		h.ContextUsedTokens = req.GetContextUsedTokens()
	}
	if req.ContextWindowTokens != nil {
		h.ContextWindowTokens = req.GetContextWindowTokens()
	}
	if req.SubagentStatus != nil {
		h.SubagentStatus = strings.TrimSpace(req.GetSubagentStatus())
	}
	if req.ContextSegmentsJson != nil {
		h.ContextSegmentsJson = strings.TrimSpace(req.GetContextSegmentsJson())
	}
	applyTemporaryUpdateLocked(h, req, now)
	h.Revision++
	isContentActivity := req.Title != nil ||
		req.Done != nil ||
		req.Branch != nil ||
		req.Preset != nil ||
		req.Runtime != nil ||
		req.RuntimeName != nil ||
		req.Running != nil ||
		req.PendingApproval != nil ||
		req.GetReplaceWorkspaceRoots() ||
		req.GetReplaceRemoteWorkspaces() ||
		req.GetReplaceAccessibleMachineIds() ||
		req.GetReplacePullRequests()
	if isContentActivity || h.UpdatedAtUnixMs == 0 {
		h.UpdatedAtUnixMs = now
	}
	cp := cloneConvItem(h)
	ce.mu.Unlock()

	err := writeManifestLocked(ce, false)
	ce.dirtyManifest = false
	ce.writeMu.Unlock()
	if err != nil {
		return nil, err
	}

	if req.GetReplaceTags() && len(req.GetTags()) > 0 {
		e.mergeCustomTags(req.GetTags())
	}

	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
	return cp, nil
}

// StopConversationRun flushes any live streaming events, clears both Running and PendingApproval flags,
// persists manifest & index state, and broadcasts the settled ConversationItem delta.
func (e *Engine) StopConversationRun(convID string) (*conversationsv1.ConversationItem, error) {
	convID = strings.TrimSpace(convID)
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, ErrConversationNotFound
	}

	ce.writeMu.Lock()
	ce.mu.RLock()
	deleted := ce.deleted
	ce.mu.RUnlock()
	if deleted {
		ce.writeMu.Unlock()
		return nil, ErrConversationNotFound
	}

	if idx, err := e.ensureIndexLocked(ce); err == nil {
		e.flushLiveEventsLocked(ce, idx)
		// A sender can ask for the outcome immediately, before another
		// message starts a round and marks this one interrupted.
		if n := idx.Rounds.Len(); n > 0 {
			last := idx.Rounds.Ptr(uint32(n - 1))
			if last.Flags&(roundFlagHasFinal|roundFlagHasError) == 0 {
				last.Flags |= roundFlagInterrupted
			}
		}
		_ = WriteRoundsIdxFile(ce.dir, idx, false)
		ce.dirtyIndex = false
	}

	ce.mu.Lock()
	ce.header.Running = false
	ce.header.PendingApproval = false
	ce.pendingBy = nil
	ce.header.RunStartedAtUnixMs = 0
	if ce.idx != nil {
		ce.header.RoundCount = uint32(ce.idx.Rounds.Len())
		ce.header.EventCount = ce.idx.EventCount
		ce.header.TotalVolume = ce.idx.TotalVol
	}
	ce.header.Revision++
	ce.header.UpdatedAtUnixMs = time.Now().UnixMilli()
	cp := cloneConvItem(ce.header)
	ce.mu.Unlock()

	err := writeManifestLocked(ce, false)
	ce.dirtyManifest = false
	ce.writeMu.Unlock()
	if err != nil {
		return nil, err
	}

	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
	return cp, nil
}

func (e *Engine) MarkAllRead() (uint32, error) {
	e.dirMu.RLock()
	all := make([]*convEntry, 0, len(e.entries))
	for _, ce := range e.entries {
		all = append(all, ce)
	}
	e.dirMu.RUnlock()

	var count uint32
	for _, ce := range all {
		ce.writeMu.Lock()
		ce.mu.Lock()
		if !ce.deleted && ce.header.GetUnread() {
			ce.header.Unread = false
			ce.header.Revision++
			cp := cloneConvItem(ce.header)
			ce.mu.Unlock()
			if err := writeManifestLocked(ce, false); err != nil {
				ce.dirtyManifest = true
				ce.writeMu.Unlock()
				return count, err
			}
			ce.dirtyManifest = false
			ce.writeMu.Unlock()
			count++
			e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
			continue
		}
		ce.mu.Unlock()
		ce.writeMu.Unlock()
	}
	return count, nil
}
