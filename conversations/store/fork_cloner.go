package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

type persistedForkSpec struct {
	SourceConversationID    string   `json:"sourceConversationId"`
	SourceRuntime           string   `json:"sourceRuntime,omitempty"`
	SourceRuntimeName       string   `json:"sourceRuntimeName,omitempty"`
	SourceTrackMode         string   `json:"sourceTrackMode,omitempty"`
	UpToRoundID             string   `json:"upToRoundId,omitempty"`
	KeepLastNRounds         int32    `json:"keepLastNRounds,omitempty"`
	HandoffDepth            string   `json:"handoffDepth,omitempty"`
	ForkedRoundCount        uint32   `json:"forkedRoundCount,omitempty"`
	ForkedLastRoundID       string   `json:"forkedLastRoundId,omitempty"`
	NewTitle                string   `json:"newTitle,omitempty"`
	TargetRuntime           string   `json:"targetRuntime,omitempty"`
	TargetRuntimeName       string   `json:"targetRuntimeName,omitempty"`
	TargetTrackMode         string   `json:"targetTrackMode,omitempty"`
	TargetConnectionPoolKey string   `json:"targetConnectionPoolKey,omitempty"`
	RetainContext           bool     `json:"retainContext"`
	RetainAllowedModels     bool     `json:"retainAllowedModels"`
	TargetModelID           string   `json:"targetModelId,omitempty"`
	TargetAllowedModelIDs   []string `json:"targetAllowedModelIds,omitempty"`
	TargetLaunchConfigJSON  string   `json:"targetLaunchConfigJson,omitempty"`
	SimulateFailureForTest  bool     `json:"simulateFailureForTest,omitempty"`
}

func (e *Engine) computeBelowSourcePlacement(srcHdr *conversationsv1.ConversationItem) (sortOrder int64, updatedAt int64) {
	now := time.Now().UnixMilli()
	srcUpdated := srcHdr.GetUpdatedAtUnixMs()
	if srcUpdated <= 0 {
		srcUpdated = now
	}
	updatedAt = max(int64(1), srcUpdated-1)
	if srcHdr.GetSortOrder() > 0 {
		wantSort := srcHdr.GetSortOrder() + 1
		e.dirMu.RLock()
		var toBump []*convEntry
		for _, ce := range e.entries {
			if ce.deleted {
				continue
			}
			ce.mu.RLock()
			sameGroup := ce.header.GetFolderId() == srcHdr.GetFolderId() && ce.header.GetPinned() == srcHdr.GetPinned()
			so := ce.header.GetSortOrder()
			ce.mu.RUnlock()
			if sameGroup && so >= wantSort {
				toBump = append(toBump, ce)
			}
		}
		e.dirMu.RUnlock()
		for _, ce := range toBump {
			ce.mu.Lock()
			ce.header.SortOrder++
			ce.dirtyManifest = true
			ce.mu.Unlock()
		}
		sortOrder = wantSort
	}
	return sortOrder, updatedAt
}

// ForkTitlePrefix goes in front of a fork's title (plain text, renamable like any title) so forks stand out.
const ForkTitlePrefix = "Fork · "

// ErrForkPoolKeyRequired: a fork that switches agent or track must say which connection pool it lands in.
var ErrForkPoolKeyRequired = errors.New("fork to another agent or track needs target_connection_pool_key")

// ErrInvalidForkOption: invalid keep_last_n_rounds (<= 0) or invalid handoff_depth.
var ErrInvalidForkOption = errors.New("invalid fork option")

func normalizeHandoffDepth(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "link_only", "standard", "deep":
		return v, nil
	default:
		return "", fmt.Errorf("%w: handoff_depth must be link_only, standard, or deep, got %q", ErrInvalidForkOption, raw)
	}
}

// ForkConversationWithRequest is the only way a conversation is forked — from a message ("fork here", same
// agent and settings) or from the fork dialog (may switch agent / connection mode, slice last N rounds, and choose
// deep-link handoff reading depth).
func (e *Engine) ForkConversationWithRequest(req *conversationsv1.ForkConversationRequest) (*conversationsv1.ConversationItem, error) {
	srcID := strings.TrimSpace(req.GetSourceConversationId())
	src := e.lookupEntry(srcID)
	if src == nil {
		return nil, ErrConversationNotFound
	}
	if req.KeepLastNRounds != nil && req.GetKeepLastNRounds() <= 0 {
		return nil, fmt.Errorf("%w: keep_last_n_rounds must be a positive integer", ErrInvalidForkOption)
	}
	handoffDepth, err := normalizeHandoffDepth(req.GetHandoffDepth())
	if err != nil {
		return nil, err
	}
	var keepLastN int32
	if req.KeepLastNRounds != nil {
		keepLastN = req.GetKeepLastNRounds()
	}

	retainCtx := true
	if req.RetainContext != nil {
		retainCtx = req.GetRetainContext()
	}
	retainAllowed := false
	if req.RetainAllowedModels != nil {
		retainAllowed = req.GetRetainAllowedModels()
	}

	trimmedUpTo := strings.TrimSpace(req.GetUpToRoundId())
	if retainCtx && trimmedUpTo != "" {
		src.writeMu.Lock()
		srcIdx, idxErr := e.ensureIndexLocked(src)
		if idxErr != nil {
			src.writeMu.Unlock()
			return nil, idxErr
		}
		e.flushLiveEventsLocked(src, srcIdx)
		_, exists := srcIdx.RoundByID[trimmedUpTo]
		src.writeMu.Unlock()
		if !exists {
			return nil, fmt.Errorf("%w: up_to_round_id %q", ErrRoundNotFound, trimmedUpTo)
		}
	}

	src.mu.RLock()
	srcHdr := cloneConvItem(src.header)
	src.mu.RUnlock()
	e.ResolveConversationWorkspaces(srcHdr)

	targetRuntime := strings.TrimSpace(req.GetTargetRuntime())
	if targetRuntime == "" {
		targetRuntime = srcHdr.GetRuntime()
	}
	targetRuntimeName := strings.TrimSpace(req.GetTargetRuntimeName())
	if targetRuntimeName == "" {
		if targetRuntime == srcHdr.GetRuntime() {
			targetRuntimeName = srcHdr.GetRuntimeName()
		} else {
			targetRuntimeName = targetRuntime
		}
	}
	targetTrack := strings.TrimSpace(req.GetTargetTrackMode())
	if targetTrack == "" {
		targetTrack = srcHdr.GetTrackMode()
	}
	targetPool := strings.TrimSpace(req.GetTargetConnectionPoolKey())
	if targetPool == "" {
		if targetRuntime != srcHdr.GetRuntime() || targetTrack != srcHdr.GetTrackMode() {
			return nil, fmt.Errorf("%w: runtime %q / track %q", ErrForkPoolKeyRequired, targetRuntime, targetTrack)
		}
		targetPool = srcHdr.GetConnectionPoolKey()
	}

	var allowedModels []string
	if len(req.GetTargetAllowedModelIds()) > 0 {
		allowedModels = slices.Clone(req.GetTargetAllowedModelIds())
	} else if retainAllowed {
		allowedModels = slices.Clone(srcHdr.GetAllowedModelIds())
	}
	activeModel := strings.TrimSpace(req.GetTargetModelId())
	if activeModel == "" && retainAllowed && targetPool == srcHdr.GetConnectionPoolKey() {
		activeModel = srcHdr.GetActiveModelId()
	}
	targetLaunchCfg := strings.TrimSpace(req.GetTargetLaunchConfigJson())
	if targetLaunchCfg == "" && targetRuntime == srcHdr.GetRuntime() && targetTrack == srcHdr.GetTrackMode() {
		targetLaunchCfg = srcHdr.GetLaunchConfigJson()
	}

	title, _ := arena.NormalizeLF(strings.TrimSpace(req.GetNewTitle()))
	if title == "" {
		title = ForkTitlePrefix + srcHdr.GetTitle()
	}

	spec := persistedForkSpec{
		SourceConversationID:    srcID,
		SourceRuntime:           srcHdr.GetRuntime(),
		SourceRuntimeName:       srcHdr.GetRuntimeName(),
		SourceTrackMode:         srcHdr.GetTrackMode(),
		UpToRoundID:             trimmedUpTo,
		KeepLastNRounds:         keepLastN,
		HandoffDepth:            handoffDepth,
		NewTitle:                title,
		TargetRuntime:           targetRuntime,
		TargetRuntimeName:       targetRuntimeName,
		TargetTrackMode:         targetTrack,
		TargetConnectionPoolKey: targetPool,
		RetainContext:           retainCtx,
		RetainAllowedModels:     retainAllowed,
		TargetModelID:           activeModel,
		TargetAllowedModelIDs:   allowedModels,
		TargetLaunchConfigJSON:  targetLaunchCfg,
		SimulateFailureForTest:  req.GetSimulateFailureForTest(),
	}
	specBytes, _ := json.Marshal(spec)

	newID := GenerateID("conv")
	dstDir := e.ConvDir(newID)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return nil, err
	}

	sortOrder, placedUpdatedAt := e.computeBelowSourcePlacement(srcHdr)
	now := time.Now().UnixMilli()
	samePool := targetPool == srcHdr.GetConnectionPoolKey()
	isGatewayTarget := strings.EqualFold(targetTrack, "custom") || strings.EqualFold(targetTrack, "gateway")
	allowedModelsInitialized := (retainAllowed && samePool && srcHdr.GetAllowedModelsInitialized()) ||
		len(allowedModels) > 0 ||
		isGatewayTarget

	targetNodeID := strings.TrimSpace(req.GetTargetNodeId())
	if targetNodeID == "" {
		targetNodeID = srcHdr.GetNodeId()
	} else if targetNodeID == "local" {
		targetNodeID = ""
	}
	var clonedRemote []*commonv1.MachinePath
	for _, m := range srcHdr.GetRemoteWorkspaces() {
		if m != nil {
			clonedRemote = append(clonedRemote, m.CloneVT())
		}
	}

	hdr := &conversationsv1.ConversationItem{
		Id:                       newID,
		Title:                    title,
		ProjectId:                srcHdr.GetProjectId(),
		ProjectTitle:             srcHdr.GetProjectTitle(),
		Preset:                   srcHdr.GetPreset(),
		Runtime:                  targetRuntime,
		RuntimeName:              targetRuntimeName,
		Branch:                   srcHdr.GetBranch(),
		NodeId:                   targetNodeID,
		FolderId:                 srcHdr.GetFolderId(),
		Pinned:                   srcHdr.GetPinned(),
		Tags:                     slices.Clone(srcHdr.GetTags()),
		WorkspaceRoots:           slices.Clone(srcHdr.GetWorkspaceRoots()),
		AccessibleMachineIds:     slices.Clone(srcHdr.GetAccessibleMachineIds()),
		RemoteWorkspaces:         clonedRemote,
		CreatedBy:                "你",
		Subscribers:              []string{"你"},
		CreatedAtUnixMs:          now,
		UpdatedAtUnixMs:          placedUpdatedAt,
		Revision:                 1,
		QueueRevision:            1,
		SortOrder:                sortOrder,
		TrackMode:                targetTrack,
		ConnectionPoolKey:        targetPool,
		AllowedModelIds:          allowedModels,
		AllowedModelsInitialized: allowedModelsInitialized,
		SubagentModelIds:         subagentModelsWithin(srcHdr.GetSubagentModelIds(), allowedModels),
		SubagentInheritDisabled:  srcHdr.GetSubagentInheritDisabled(),
		SubagentModelSlots: subagentSlotsWithin(srcHdr.GetSubagentModelSlots(),
			subagentModelsWithin(srcHdr.GetSubagentModelIds(), allowedModels)),
		ActiveModelId:    activeModel,
		ActiveEffort:     srcHdr.GetActiveEffort(),
		ActiveModeId:     srcHdr.GetActiveModeId(),
		ForkStatus:       "running",
		ForkProgressPct:  10,
		ForkStageLabel:   "preparing",
		ForkSpecJson:     string(specBytes),
		LaunchConfigJson: targetLaunchCfg,
		Temporary:        srcHdr.GetTemporary(),
	}
	if hdr.Temporary {
		hdr.TemporarySinceUnixMs = now
	}

	dstEntry := &convEntry{dir: dstDir, header: hdr}
	dstEntry.writeMu.Lock()
	err = writeInitialManifestLocked(dstEntry)
	dstEntry.writeMu.Unlock()
	if err != nil {
		_ = os.RemoveAll(dstDir)
		return nil, err
	}

	e.dirMu.Lock()
	e.entries[newID] = dstEntry
	e.dirMu.Unlock()

	initialSnap := cloneConvItem(hdr)
	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_UPSERT, initialSnap)

	if req.GetAsyncExecution() {
		go func() { _ = e.runForkJob(newID, spec) }()
		return initialSnap, nil
	}

	if err := e.runForkJob(newID, spec); err != nil {
		if errors.Is(err, ErrRoundNotFound) || !spec.SimulateFailureForTest {
			e.dirMu.Lock()
			delete(e.entries, newID)
			e.dirMu.Unlock()
			_ = os.RemoveAll(dstDir)
			e.broadcastConvRemove(newID, 1)
			return nil, err
		}
	}
	dstEntry.mu.RLock()
	finalSnap := cloneConvItem(dstEntry.header)
	dstEntry.mu.RUnlock()
	return finalSnap, nil
}

func (e *Engine) updateForkProgress(convID string, status string, pct uint32, stage string, errMsg string) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	if ce.deleted {
		ce.mu.Unlock()
		ce.writeMu.Unlock()
		return
	}
	ce.header.ForkStatus = status
	ce.header.ForkProgressPct = pct
	ce.header.ForkStageLabel = stage
	ce.header.ForkErrorMessage = errMsg
	ce.header.Revision++
	snap := cloneConvItem(ce.header)
	ce.mu.Unlock()
	_ = writeManifestLocked(ce, false)
	ce.writeMu.Unlock()

	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, snap)
}

func (e *Engine) runForkJob(newID string, spec persistedForkSpec) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("Fork 内部异常已隔离: %v", r)
			e.updateForkProgress(newID, "failed", 0, "failed", msg)
			retErr = errors.New(msg)
		}
	}()

	if e.closed.Load() {
		return os.ErrClosed
	}
	dst := e.lookupEntry(newID)
	if dst == nil {
		return ErrConversationNotFound
	}
	defer e.discardDeletedFork(dst, newID)
	if spec.SimulateFailureForTest {
		msg := "模拟 Fork 中途异常中断（故障已限制在当前会话，不影响其他会话）"
		e.updateForkProgress(newID, "failed", 42, "failed", msg)
		return errors.New(msg)
	}

	var srcArts []*conversationsv1.ConversationArtifactItem
	if spec.RetainContext {
		src := e.lookupEntry(spec.SourceConversationID)
		if src == nil {
			e.updateForkProgress(newID, "failed", 25, "failed", "源会话已不存在，无法复制历史上下文")
			return ErrConversationNotFound
		}
		_, clonedArts, cErr := e.cloneSourceHistory(src, dst.dir, spec.UpToRoundID, spec.KeepLastNRounds, func(pct uint32, stage string) {
			e.updateForkProgress(newID, "running", pct, stage, "")
		})
		if cErr != nil {
			e.updateForkProgress(newID, "failed", 50, "failed", "复制源会话历史失败："+cErr.Error())
			return cErr
		}
		srcArts = clonedArts
	}

	if spec.RetainContext && e.sessionFolders != nil {
		e.updateForkProgress(newID, "running", 80, "copying_files", "")
		fCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		downloads, err := e.sessionFolders.Fork(fCtx, spec.SourceConversationID, newID)
		cancel()
		if err != nil {
			e.updateForkProgress(newID, "failed", 80, "failed", "复制会话文件夹失败："+err.Error())
			return err
		}
		if err := repointForkAttachments(dst.dir, downloads); err != nil {
			e.updateForkProgress(newID, "failed", 84, "failed", "改写附件路径失败："+err.Error())
			return err
		}
	}

	e.updateForkProgress(newID, "running", 88, "rebuilding_index", "")
	rebuilt, err := RebuildIndexFromJSONL(dst.dir, e.fdPool)
	if err != nil {
		e.updateForkProgress(newID, "failed", 88, "failed", "构建新会话轮索引失败："+err.Error())
		return err
	}
	for _, a := range srcArts {
		a.ConversationId = newID
	}
	spec.ForkedRoundCount = uint32(rebuilt.Rounds.Len())
	if rebuilt.Rounds.Len() > 0 {
		lastSlot := rebuilt.Rounds.Get(uint32(rebuilt.Rounds.Len() - 1))
		spec.ForkedLastRoundID = rebuilt.StrArena.String(lastSlot.RoundIDRef)
	}
	updatedSpecBytes, _ := json.Marshal(spec)

	dst.writeMu.Lock()
	dst.mu.Lock()
	if dst.deleted {
		dst.mu.Unlock()
		dst.writeMu.Unlock()
		return ErrConversationNotFound
	}
	dst.arts = srcArts
	dst.idx = rebuilt
	dst.header.RoundCount = uint32(rebuilt.Rounds.Len())
	dst.header.EventCount = rebuilt.EventCount
	dst.header.TotalVolume = rebuilt.TotalVol
	dst.header.ForkSpecJson = string(updatedSpecBytes)
	dst.header.ForkStatus = ""
	dst.header.ForkProgressPct = 100
	dst.header.ForkStageLabel = ""
	dst.header.ForkErrorMessage = ""
	dst.header.Revision++
	finalSnap := cloneConvItem(dst.header)
	dst.mu.Unlock()
	_ = WriteRoundsIdxFile(dst.dir, rebuilt, false)
	_ = writeManifestLocked(dst, false)
	dst.writeMu.Unlock()

	e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_UPSERT, finalSnap)
	return nil
}
