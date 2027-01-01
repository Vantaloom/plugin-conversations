package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/node"
)

var (
	ErrConversationNotFound = errors.New("store: conversation not found")
	ErrRoundNotFound        = errors.New("store: round not found")
	ErrBlobNotFound         = errors.New("store: blob not found")
	ErrEventNotFound        = errors.New("store: target event not found")
	ErrQueueCASConflict     = errors.New("store: prompt queue revision conflict")
	ErrArtifactNotFound     = errors.New("store: artifact not found")
	ErrFolderCycle          = errors.New("store: folder parent cycle or unknown parent")
	// ErrReadOnlyConversation: the conversation only mirrors an external agent's sub-agent; nobody can message it.
	ErrReadOnlyConversation = errors.New("store: conversation is read-only")
)

var DefaultTags = []string{"重要", "待复查", "设计", "后端", "实验"}

func (e *Engine) lookupEntry(id string) *convEntry {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	e.dirMu.RLock()
	ce := e.entries[id]
	e.dirMu.RUnlock()
	if ce != nil {
		ce.mu.RLock()
		deleted := ce.deleted
		ce.mu.RUnlock()
		if deleted {
			return nil
		}
	}
	return ce
}

func (e *Engine) ListConversations(req *conversationsv1.ListConversationsRequest) ([]*conversationsv1.ConversationItem, *commonv1.PageMeta, []*conversationsv1.ConversationFolderItem, []string) {
	q := strings.ToLower(strings.TrimSpace(req.GetQuery()))
	folderFilter := strings.TrimSpace(req.GetFolderId())
	nodeFilter := strings.TrimSpace(req.GetFilterNodeId())
	projFilter := strings.TrimSpace(req.GetProjectId())
	includeArchived := req.GetIncludeArchived()
	onlyArchived := req.GetOnlyArchived()

	e.dirMu.RLock()
	matched := make([]*conversationsv1.ConversationItem, 0, len(e.entries))
	for _, ce := range e.entries {
		ce.mu.RLock()
		h := ce.header
		archived := h.GetArchived()
		keep := !ce.deleted &&
			(!onlyArchived || archived) &&
			(onlyArchived || includeArchived || !archived) &&
			(folderFilter == "" || h.GetFolderId() == folderFilter) &&
			(projFilter == "" || h.GetProjectId() == projFilter) &&
			(q == "" || strings.Contains(strings.ToLower(h.GetTitle()), q))
		if keep && nodeFilter != "" {
			hn := h.GetNodeId()
			keep = (node.IsLocal(nodeFilter, e.nodeID) && node.IsLocal(hn, e.nodeID)) || hn == nodeFilter
		}
		if keep {
			matched = append(matched, cloneConvItem(h))
		}
		ce.mu.RUnlock()
	}
	folders := cloneFolderSlice(e.folders)
	tags := slices.Clone(e.tags)
	e.dirMu.RUnlock()

	slices.SortFunc(matched, func(a, b *conversationsv1.ConversationItem) int {
		if a.GetUpdatedAtUnixMs() != b.GetUpdatedAtUnixMs() {
			if a.GetUpdatedAtUnixMs() > b.GetUpdatedAtUnixMs() {
				return -1
			}
			return 1
		}
		return strings.Compare(b.GetId(), a.GetId())
	})

	limit := int(req.GetPage().GetLimit())
	if limit <= 0 {
		limit = 200
	} else if limit > 2000 {
		limit = 2000
	}

	startIdx := 0
	if cur := strings.TrimSpace(req.GetPage().GetCursor()); cur != "" {
		if parsed, err := strconv.Atoi(cur); err == nil && parsed >= 0 && parsed <= len(matched) {
			startIdx = parsed
		}
	}
	endIdx := min(startIdx+limit, len(matched))
	var nextCur, prevCur string
	if endIdx < len(matched) {
		nextCur = strconv.Itoa(endIdx)
	}
	if startIdx > 0 {
		prevCur = strconv.Itoa(max(0, startIdx-limit))
	}

	page := matched[startIdx:endIdx]
	e.ResolveConversationWorkspaces(page...)
	return page, &commonv1.PageMeta{
		NextCursor: nextCur,
		PrevCursor: prevCur,
		HasMore:    endIdx < len(matched),
		HasEarlier: startIdx > 0,
		TotalCount: uint64(len(matched)),
	}, folders, tags
}

func (e *Engine) GetConversation(id string) (*conversationsv1.ConversationItem, []*conversationsv1.QueuedPromptItem, []*conversationsv1.ConversationArtifactItem, error) {
	ce := e.lookupEntry(id)
	if ce == nil {
		return nil, nil, nil, ErrConversationNotFound
	}
	ce.mu.RLock()
	if ce.deleted {
		ce.mu.RUnlock()
		return nil, nil, nil, ErrConversationNotFound
	}
	conv, queued, artifacts := cloneConvItem(ce.header), cloneQueuedSlice(ce.queued), cloneArtifactSlice(ce.arts)
	ce.mu.RUnlock()
	e.ResolveConversationWorkspaces(conv)
	return conv, queued, artifacts, nil
}

func (e *Engine) CreateConversation(req *conversationsv1.CreateConversationRequest) (*conversationsv1.ConversationItem, error) {
	cmdID := req.GetMeta().GetCommandId()
	if cached, ok := e.checkIdempotent(cmdID); ok {
		cp := cloneConvItem(cached.(*conversationsv1.ConversationItem))
		e.ResolveConversationWorkspaces(cp)
		return cp, nil
	}

	id := strings.TrimSpace(req.GetConversationId())
	if id == "" {
		id = GenerateID("conv")
	}

	now := time.Now().UnixMilli()
	title, _ := arena.NormalizeLF(strings.TrimSpace(req.GetTitle()))
	if title == "" {
		title = "新对话"
	}
	nodeID := strings.TrimSpace(req.GetNodeId())
	if nodeID == "local" {
		nodeID = ""
	}
	parentNodeID := strings.TrimSpace(req.GetParentNodeId())
	if parentNodeID == "local" {
		parentNodeID = ""
	}
	var routes map[string]string
	if e.hubRoutes != nil && mightReferenceHub(req.GetWorkspaceRoots(), req.GetRemoteWorkspaces(), req.GetAccessibleMachineIds()) {
		routes = e.hubRoutes()
	}
	localRoots, remoteMounts, accessibleMachines := canonicalizeConversationWorkspaces(
		req.GetWorkspaceRoots(),
		req.GetRemoteWorkspaces(),
		req.GetAccessibleMachineIds(),
		e.nodeID,
		routes,
	)

	hdr := &conversationsv1.ConversationItem{
		Id:                       id,
		Title:                    title,
		ProjectId:                strings.TrimSpace(req.GetProjectId()),
		ProjectTitle:             strings.TrimSpace(req.GetProjectTitle()),
		Preset:                   strings.TrimSpace(req.GetPreset()),
		Runtime:                  strings.TrimSpace(req.GetRuntime()),
		RuntimeName:              strings.TrimSpace(req.GetRuntimeName()),
		NodeId:                   nodeID,
		FolderId:                 strings.TrimSpace(req.GetFolderId()),
		Tags:                     slices.Clone(req.GetTags()),
		ParentConversationId:     strings.TrimSpace(req.GetParentConversationId()),
		ParentEventId:            strings.TrimSpace(req.GetParentEventId()),
		ParentNodeId:             parentNodeID,
		ReadOnly:                 req.GetReadOnly(),
		WorkspaceRoots:           localRoots,
		AccessibleMachineIds:     accessibleMachines,
		RemoteWorkspaces:         remoteMounts,
		CreatedBy:                "你",
		Subscribers:              []string{"你"},
		CreatedAtUnixMs:          now,
		UpdatedAtUnixMs:          now,
		Revision:                 1,
		QueueRevision:            1,
		TrackMode:                strings.TrimSpace(req.GetTrackMode()),
		ConnectionPoolKey:        strings.TrimSpace(req.GetConnectionPoolKey()),
		AllowedModelIds:          slices.Clone(req.GetAllowedModelIds()),
		AllowedModelsInitialized: req.GetAllowedModelsInitialized(),
		SubagentModelIds:         subagentModelsWithin(req.GetSubagentModelIds(), req.GetAllowedModelIds()),
		SubagentInheritDisabled:  req.GetSubagentInheritDisabled(),
		SubagentModelSlots: subagentSlotsWithin(req.GetSubagentModelSlots(),
			subagentModelsWithin(req.GetSubagentModelIds(), req.GetAllowedModelIds())),
		ActiveModelId:    strings.TrimSpace(req.GetActiveModelId()),
		ActiveEffort:     strings.TrimSpace(req.GetActiveEffort()),
		LaunchConfigJson: strings.TrimSpace(req.GetLaunchConfigJson()),
		Temporary:        req.GetTemporary(),
	}
	if hdr.Temporary {
		hdr.TemporarySinceUnixMs = now
	}

	e.dirMu.Lock()
	if existing, exists := e.entries[id]; exists && !existing.deleted {
		e.dirMu.Unlock()
		existing.mu.RLock()
		cp := cloneConvItem(existing.header)
		existing.mu.RUnlock()
		e.ResolveConversationWorkspaces(cp)
		e.recordIdempotent(cmdID, cp)
		return cloneConvItem(cp), nil
	}
	ce := &convEntry{dir: e.ConvDir(id), header: hdr}
	e.dirMu.Unlock()

	ce.writeMu.Lock()
	e.ioSem <- struct{}{}
	err := writeInitialManifestLocked(ce)
	<-e.ioSem
	ce.writeMu.Unlock()
	if err != nil {
		_ = os.RemoveAll(ce.dir)
		return nil, err
	}

	e.dirMu.Lock()
	e.entries[id] = ce
	e.dirMu.Unlock()

	cp := cloneConvItem(hdr)
	e.recordIdempotent(cmdID, cp)
	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_UPSERT, cp)
	return cp, nil
}

// DeleteConversation deletes a conversation and its file folder. keepInUse (some of its terminals live on, L62): what
// a process still holds in the folder stays and is returned (an orphan the storage page cleans later); otherwise a
// folder that cannot be removed keeps the conversation.
func (e *Engine) DeleteConversation(id string, keepInUse bool) (bool, []string, error) {
	return e.deleteConversation(id, keepInUse, nil)
}

func (e *Engine) deleteConversation(id string, keepInUse bool, guard func(*conversationsv1.ConversationItem) error) (bool, []string, error) {
	id = strings.TrimSpace(id)
	e.dirMu.RLock()
	held, ok := e.entries[id]
	e.dirMu.RUnlock()
	if !ok {
		return false, nil, nil
	}
	if guard != nil {
		held.writeMu.Lock()
		held.mu.RLock()
		gone := held.deleted
		var err error
		if !gone {
			err = guard(held.header)
		}
		held.mu.RUnlock()
		if gone || err != nil {
			held.writeMu.Unlock()
			return false, nil, err
		}
	} else {
		held = nil
	}
	var kept []string
	if e.sessionFolders != nil {
		dCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		var err error
		kept, err = e.sessionFolders.Delete(dCtx, id, keepInUse)
		cancel()
		if err != nil {
			if held != nil {
				held.writeMu.Unlock()
			}
			return false, nil, fmt.Errorf("delete conversation files: %w", err)
		}
	}
	e.dirMu.Lock()
	ce, ok := e.entries[id]
	if !ok || (held != nil && ce != held) {
		e.dirMu.Unlock()
		if held != nil {
			held.writeMu.Unlock()
		}
		return false, kept, nil
	}
	delete(e.entries, id)
	e.dirMu.Unlock()

	if held == nil {
		ce.writeMu.Lock()
	}
	ce.mu.Lock()
	ce.deleted = true
	rev := ce.header.GetRevision() + 1
	ce.mu.Unlock()
	e.evictEntryResourcesLocked(ce, true)
	e.fdPool.InvalidatePrefix(ce.dir)
	err := os.RemoveAll(ce.dir)
	ce.writeMu.Unlock()
	if err != nil {
		return false, kept, err
	}

	e.broadcastConvRemove(id, rev)
	return true, kept, nil
}

func subagentSlotsWithin(slots map[string]string, subagent []string) map[string]string {
	in := make(map[string]string, len(subagent))
	for _, id := range subagent {
		in[strings.ToLower(strings.TrimSpace(id))] = strings.TrimSpace(id)
	}
	var out map[string]string
	for slot, id := range slots {
		slot = strings.TrimSpace(slot)
		model, ok := in[strings.ToLower(strings.TrimSpace(id))]
		if slot == "" || !ok {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(slots))
		}
		out[slot] = model
	}
	return out
}

func subagentModelsWithin(subagent, allowed []string) []string {
	in := make(map[string]bool, len(allowed))
	for _, id := range allowed {
		in[strings.ToLower(strings.TrimSpace(id))] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range subagent {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" || !in[key] || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, strings.TrimSpace(id))
	}
	return out
}
