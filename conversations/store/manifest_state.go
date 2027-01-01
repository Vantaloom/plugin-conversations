package store

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func (e *Engine) scanAllManifests() error {
	buckets, err := os.ReadDir(e.convsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	var convDirs []string
	for _, b := range buckets {
		if !b.IsDir() {
			continue
		}
		bPath := filepath.Join(e.convsDir, b.Name())
		children, rErr := os.ReadDir(bPath)
		if rErr != nil {
			continue
		}
		for _, ch := range children {
			if ch.IsDir() {
				convDirs = append(convDirs, filepath.Join(bPath, ch.Name()))
			}
		}
	}
	if len(convDirs) == 0 {
		return nil
	}

	dirCh := make(chan string, len(convDirs))
	for _, d := range convDirs {
		dirCh <- d
	}
	close(dirCh)

	outCh := make(chan *convEntry, len(convDirs))
	workers := min(8, len(convDirs))
	selfNodeID := e.nodeID
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for d := range dirCh {
				if ce, lErr := readManifestDirWithNode(d, selfNodeID); lErr == nil && ce != nil {
					outCh <- ce
				}
			}
		})
	}
	wg.Wait()
	close(outCh)

	for ce := range outCh {
		e.entries[ce.header.GetId()] = ce
	}
	return nil
}

func readManifestDir(convDir string) (*convEntry, error) {
	return readManifestDirWithNode(convDir, "")
}

func readManifestDirWithNode(convDir, selfNodeID string) (*convEntry, error) {
	raw, err := os.ReadFile(filepath.Join(convDir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var dm DiskManifest
	if err := json.Unmarshal(raw, &dm); err != nil || dm.Conversation == nil || dm.Conversation.ID == "" {
		fallbackID := filepath.Base(convDir)
		nowMs := time.Now().UnixMilli()
		return &convEntry{
			dir: convDir,
			header: &conversationsv1.ConversationItem{
				Id:               fallbackID,
				Title:            "异常会话 (" + fallbackID + ")",
				CreatedAtUnixMs:  nowMs,
				UpdatedAtUnixMs:  nowMs,
				Revision:         1,
				QueueRevision:    1,
				ForkStatus:       "corrupted",
				ForkErrorMessage: "会话清单文件损坏，已隔离保护（可尝试清理恢复或安全删除）",
			},
		}, nil
	}
	h := dm.Conversation
	forkStatus := strings.TrimSpace(h.ForkStatus)
	forkErr := strings.TrimSpace(h.ForkErrorMessage)
	if forkStatus == "running" {
		forkStatus = "failed"
		if forkErr == "" {
			forkErr = "上次 Fork 过程中程序意外中断，可重试或安全删除"
		}
	}
	localRoots, remoteMounts, accessibleMachines := canonicalizeConversationWorkspaces(
		h.WorkspaceRoots,
		machinePathsFromDisk(h.RemoteWorkspaces),
		h.AccessibleMachineIDs,
		selfNodeID,
		nil,
	)
	hdr := &conversationsv1.ConversationItem{
		Id:                       h.ID,
		Title:                    h.Title,
		ProjectId:                h.ProjectID,
		ProjectTitle:             h.ProjectTitle,
		Preset:                   h.Preset,
		Runtime:                  h.Runtime,
		RuntimeName:              h.RuntimeName,
		Branch:                   h.Branch,
		NodeId:                   h.NodeID,
		FolderId:                 h.FolderID,
		Tags:                     slices.Clone(h.Tags),
		PullRequests:             slices.Clone(h.PullRequests),
		Done:                     h.Done,
		Pinned:                   h.Pinned,
		Archived:                 h.Archived,
		Unread:                   h.Unread,
		Running:                  false,
		PendingApproval:          false,
		Automation:               h.Automation,
		Peer:                     h.Peer,
		ParentConversationId:     h.ParentConversationID,
		ParentEventId:            h.ParentEventID,
		ParentNodeId:             strings.TrimSpace(h.ParentNodeID),
		ReadOnly:                 h.ReadOnly,
		SubagentStatus:           h.SubagentStatus,
		WorkspaceRoots:           localRoots,
		AccessibleMachineIds:     accessibleMachines,
		RemoteWorkspaces:         remoteMounts,
		CreatedBy:                h.CreatedBy,
		Subscribers:              slices.Clone(h.Subscribers),
		CreatedAtUnixMs:          h.CreatedAtUnixMs,
		UpdatedAtUnixMs:          h.UpdatedAtUnixMs,
		RunStartedAtUnixMs:       0,
		RoundCount:               h.RoundCount,
		EventCount:               h.EventCount,
		TotalVolume:              h.TotalVolume,
		Revision:                 h.Revision,
		QueueRevision:            h.QueueRevision,
		SortOrder:                h.SortOrder,
		TrackMode:                h.TrackMode,
		ConnectionPoolKey:        h.ConnectionPoolKey,
		AllowedModelIds:          slices.Clone(h.AllowedModelIDs),
		AllowedModelsInitialized: h.AllowedModelsInit,
		SubagentModelIds:         slices.Clone(h.SubagentModelIDs),
		SubagentInheritDisabled:  h.SubagentNoInherit,
		SubagentModelSlots:       maps.Clone(h.SubagentModelSlots),
		ActiveModelId:            h.ActiveModelID,
		ActiveEffort:             h.ActiveEffort,
		ActiveModeId:             h.ActiveModeID,
		ForkStatus:               forkStatus,
		ForkProgressPct:          h.ForkProgressPct,
		ForkStageLabel:           h.ForkStageLabel,
		ForkErrorMessage:         forkErr,
		ForkSpecJson:             h.ForkSpecJSON,
		LaunchConfigJson:         h.LaunchConfigJSON,
		ContextUsedTokens:        h.ContextUsedTokens,
		ContextWindowTokens:      h.ContextWindowTokens,
		ContextSegmentsJson:      h.ContextSegmentsJSON,
		Temporary:                h.Temporary,
		LastUserPromptAtUnixMs:   h.LastPromptAtMs,
		TemporarySinceUnixMs:     h.TemporarySinceMs,
		TemporaryCleanupError:    h.CleanupError,
	}

	queued := make([]*conversationsv1.QueuedPromptItem, 0, len(dm.Queued))
	for _, q := range dm.Queued {
		queued = append(queued, &conversationsv1.QueuedPromptItem{
			Id:              q.ID,
			Content:         q.Content,
			Attachments:     diskAttsToProto(q.Attachments),
			CreatedAtUnixMs: q.CreatedAtUnixMs,
			Kind:            q.Kind,
			Trigger:         triggerFromDisk(q.Trigger),
			Source:          q.Source,
			SourceLabel:     q.SourceLabel,
		})
	}

	arts := make([]*conversationsv1.ConversationArtifactItem, 0, len(dm.Artifacts))
	for _, a := range dm.Artifacts {
		pa := &conversationsv1.ConversationArtifactItem{
			Id:              a.ID,
			ConversationId:  a.ConversationID,
			Name:            a.Name,
			Kind:            a.Kind,
			MimeType:        a.MimeType,
			Summary:         a.Summary,
			BlobRef:         FromDiskBlobRef(a.Blob),
			CreatedAtUnixMs: a.CreatedAtUnixMs,
			UpdatedAtUnixMs: a.UpdatedAtUnixMs,
			RoundId:         a.RoundID,
			Version:         a.Version,
			SourcePath:      a.SourcePath,
			SourceNodeId:    a.SourceNodeID,
		}
		if a.Width > 0 && a.Height > 0 {
			pa.ImageDimensions = &commonv1.ImageDimensions{
				Width:  a.Width,
				Height: a.Height,
				Format: a.ImgFormat,
			}
		}
		arts = append(arts, pa)
	}

	return &convEntry{
		dir:      convDir,
		header:   hdr,
		queued:   queued,
		receipts: dm.Receipts,
		arts:     arts,
	}, nil
}

func writeManifestLocked(ce *convEntry, syncDisk bool) error {
	return writeManifestWithModeLocked(ce, syncDisk, false)
}

func writeInitialManifestLocked(ce *convEntry) error {
	return writeManifestWithModeLocked(ce, false, true)
}

func writeManifestWithModeLocked(ce *convEntry, syncDisk bool, initialCreate bool) error {
	ce.mu.RLock()
	h := ce.header
	dm := DiskManifest{
		Conversation: &diskConvHeader{
			ID:                   h.GetId(),
			Title:                h.GetTitle(),
			ProjectID:            h.GetProjectId(),
			ProjectTitle:         h.GetProjectTitle(),
			Preset:               h.GetPreset(),
			Runtime:              h.GetRuntime(),
			RuntimeName:          h.GetRuntimeName(),
			Branch:               h.GetBranch(),
			NodeID:               h.GetNodeId(),
			FolderID:             h.GetFolderId(),
			Tags:                 slices.Clone(h.GetTags()),
			PullRequests:         slices.Clone(h.GetPullRequests()),
			Done:                 h.GetDone(),
			Pinned:               h.GetPinned(),
			Archived:             h.GetArchived(),
			Unread:               h.GetUnread(),
			Running:              h.GetRunning(),
			PendingApproval:      h.GetPendingApproval(),
			Automation:           h.GetAutomation(),
			Peer:                 h.GetPeer(),
			ParentConversationID: h.GetParentConversationId(),
			ParentEventID:        h.GetParentEventId(),
			ParentNodeID:         h.GetParentNodeId(),
			ReadOnly:             h.GetReadOnly(),
			SubagentStatus:       h.GetSubagentStatus(),
			WorkspaceRoots:       slices.Clone(h.GetWorkspaceRoots()),
			AccessibleMachineIDs: slices.Clone(h.GetAccessibleMachineIds()),
			RemoteWorkspaces:     machinePathsToDisk(h.GetRemoteWorkspaces()),
			CreatedBy:            h.CreatedBy,
			Subscribers:          slices.Clone(h.GetSubscribers()),
			CreatedAtUnixMs:      h.GetCreatedAtUnixMs(),
			UpdatedAtUnixMs:      h.GetUpdatedAtUnixMs(),
			RunStartedAtUnixMs:   h.GetRunStartedAtUnixMs(),
			RoundCount:           h.GetRoundCount(),
			EventCount:           h.GetEventCount(),
			TotalVolume:          h.GetTotalVolume(),
			Revision:             h.GetRevision(),
			QueueRevision:        h.GetQueueRevision(),
			SortOrder:            h.GetSortOrder(),
			TrackMode:            h.TrackMode,
			ConnectionPoolKey:    h.GetConnectionPoolKey(),
			AllowedModelIDs:      slices.Clone(h.GetAllowedModelIds()),
			AllowedModelsInit:    h.GetAllowedModelsInitialized(),
			SubagentModelIDs:     slices.Clone(h.GetSubagentModelIds()),
			SubagentNoInherit:    h.GetSubagentInheritDisabled(),
			SubagentModelSlots:   maps.Clone(h.GetSubagentModelSlots()),
			ActiveModelID:        h.GetActiveModelId(),
			ActiveEffort:         h.GetActiveEffort(),
			ActiveModeID:         h.GetActiveModeId(),
			ForkStatus:           h.GetForkStatus(),
			ForkProgressPct:      h.GetForkProgressPct(),
			ForkStageLabel:       h.GetForkStageLabel(),
			ForkErrorMessage:     h.GetForkErrorMessage(),
			ForkSpecJSON:         h.GetForkSpecJson(),
			LaunchConfigJSON:     h.GetLaunchConfigJson(),
			ContextUsedTokens:    h.GetContextUsedTokens(),
			ContextWindowTokens:  h.GetContextWindowTokens(),
			ContextSegmentsJSON:  h.GetContextSegmentsJson(),
			Temporary:            h.GetTemporary(),
			LastPromptAtMs:       h.GetLastUserPromptAtUnixMs(),
			TemporarySinceMs:     h.GetTemporarySinceUnixMs(),
			CleanupError:         h.GetTemporaryCleanupError(),
		},
		Receipts:  ce.receipts,
		Queued:    make([]diskQueuedItem, 0, len(ce.queued)),
		Artifacts: make([]diskArtifactItem, 0, len(ce.arts)),
	}
	for _, q := range ce.queued {
		dm.Queued = append(dm.Queued, diskQueuedItem{
			ID:              q.GetId(),
			Content:         q.GetContent(),
			Attachments:     protoAttsToDisk(q.GetAttachments()),
			CreatedAtUnixMs: q.GetCreatedAtUnixMs(),
			Kind:            q.GetKind(),
			Trigger:         triggerToDisk(q.GetTrigger()),
			Source:          q.GetSource(),
			SourceLabel:     q.GetSourceLabel(),
		})
	}
	for _, a := range ce.arts {
		da := diskArtifactItem{
			ID:              a.GetId(),
			ConversationID:  a.GetConversationId(),
			Name:            a.GetName(),
			Kind:            a.GetKind(),
			MimeType:        a.GetMimeType(),
			Summary:         a.GetSummary(),
			Blob:            ToDiskBlobRef(a.GetBlobRef()),
			CreatedAtUnixMs: a.GetCreatedAtUnixMs(),
			UpdatedAtUnixMs: a.GetUpdatedAtUnixMs(),
			RoundID:         a.GetRoundId(),
			Version:         a.GetVersion(),
			SourcePath:      a.GetSourcePath(),
			SourceNodeID:    a.GetSourceNodeId(),
		}
		if dim := a.GetImageDimensions(); dim != nil {
			da.Width = dim.GetWidth()
			da.Height = dim.GetHeight()
			da.ImgFormat = dim.GetFormat()
		}
		dm.Artifacts = append(dm.Artifacts, da)
	}
	ce.mu.RUnlock()

	raw, err := json.MarshalIndent(dm, "", "  ")
	if err != nil {
		return err
	}
	payload := append(raw, '\n')
	dst := filepath.Join(ce.dir, "manifest.json")
	if initialCreate && !syncDisk {
		return WriteInitialFile(dst, payload)
	}
	return AtomicWriteFile(dst, payload, syncDisk)
}

// RegisterImportedConversation injects a freshly seeded/imported conversation directory into Engine's live table.
func (e *Engine) RegisterImportedConversation(convDir string) (*conversationsv1.ConversationItem, error) {
	ce, err := readManifestDirWithNode(convDir, e.nodeID)
	if err != nil {
		return nil, err
	}
	e.dirMu.Lock()
	e.entries[ce.header.GetId()] = ce
	e.dirMu.Unlock()
	cp := cloneConvItem(ce.header)
	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_UPSERT, cp)
	return cloneConvItem(ce.header), nil
}
