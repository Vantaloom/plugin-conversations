package store

import (
	"errors"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

func (e *Engine) wouldCreateFolderCycleLocked(folderID, candidateParentID string) bool {
	if candidateParentID == "" {
		return false
	}
	if candidateParentID == folderID {
		return true
	}
	byID := make(map[string]string, len(e.folders))
	for _, f := range e.folders {
		byID[f.GetId()] = f.GetParentFolderId()
	}
	if _, ok := byID[candidateParentID]; !ok {
		return true
	}
	visited := make(map[string]struct{}, len(e.folders))
	for cur := candidateParentID; cur != ""; cur = byID[cur] {
		if cur == folderID {
			return true
		}
		if _, seen := visited[cur]; seen {
			return true
		}
		visited[cur] = struct{}{}
	}
	return false
}

func (e *Engine) UpsertFolder(folderID, name string, sortOrder uint32, parentFolderID *string) (*conversationsv1.ConversationFolderItem, []*conversationsv1.ConversationFolderItem, error) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		folderID = GenerateID("cf")
	}
	name, _ = arena.NormalizeLF(strings.TrimSpace(name))
	if name == "" {
		name = "新建文件夹"
	}

	e.dirMu.Lock()
	var resolvedParent *string
	if parentFolderID != nil {
		cleanParent := strings.TrimSpace(*parentFolderID)
		if e.wouldCreateFolderCycleLocked(folderID, cleanParent) {
			e.dirMu.Unlock()
			return nil, nil, ErrFolderCycle
		}
		resolvedParent = &cleanParent
	}
	var target *conversationsv1.ConversationFolderItem
	for _, f := range e.folders {
		if f.GetId() == folderID {
			f.Name = name
			if sortOrder > 0 {
				f.SortOrder = sortOrder
			}
			if resolvedParent != nil {
				f.ParentFolderId = *resolvedParent
			}
			target = proto.Clone(f).(*conversationsv1.ConversationFolderItem)
			break
		}
	}
	if target == nil {
		parentVal := ""
		if resolvedParent != nil {
			parentVal = *resolvedParent
		}
		f := &conversationsv1.ConversationFolderItem{
			Id:              folderID,
			Name:            name,
			SortOrder:       sortOrder,
			CreatedAtUnixMs: time.Now().UnixMilli(),
			ParentFolderId:  parentVal,
		}
		e.folders = append(e.folders, f)
		target = proto.Clone(f).(*conversationsv1.ConversationFolderItem)
	}
	err := e.saveOrganizationLocked()
	foldersSnap := cloneFolderSlice(e.folders)
	tagsSnap := slices.Clone(e.tags)
	e.dirMu.Unlock()
	if err != nil {
		return nil, nil, err
	}

	e.broadcastFoldersUpdated(commonv1.DeltaOp_DELTA_OP_UPSERT, folderID, foldersSnap, tagsSnap)
	return target, foldersSnap, nil
}

func (e *Engine) DeleteFolder(folderID string) ([]*conversationsv1.ConversationFolderItem, error) {
	folderID = strings.TrimSpace(folderID)
	e.dirMu.Lock()
	deletedParent := ""
	for _, f := range e.folders {
		if f.GetId() == folderID {
			deletedParent = f.GetParentFolderId()
			break
		}
	}
	e.folders = slices.DeleteFunc(e.folders, func(f *conversationsv1.ConversationFolderItem) bool { return f.GetId() == folderID })
	for _, f := range e.folders {
		if f.GetParentFolderId() == folderID {
			f.ParentFolderId = deletedParent
		}
	}
	err := e.saveOrganizationLocked()
	foldersSnap := cloneFolderSlice(e.folders)
	tagsSnap := slices.Clone(e.tags)
	var affected []*convEntry
	for _, ce := range e.entries {
		ce.mu.RLock()
		if ce.header.GetFolderId() == folderID {
			affected = append(affected, ce)
		}
		ce.mu.RUnlock()
	}
	e.dirMu.Unlock()
	if err != nil {
		return nil, err
	}

	for _, ce := range affected {
		ce.writeMu.Lock()
		var cp *conversationsv1.ConversationItem
		ce.mu.Lock()
		if ce.header.GetFolderId() == folderID {
			ce.header.FolderId = ""
			ce.header.Revision++
			cp = cloneConvItem(ce.header)
		}
		ce.mu.Unlock()
		_ = writeManifestLocked(ce, false)
		ce.writeMu.Unlock()
		if cp != nil {
			e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
		}
	}

	e.broadcastFoldersUpdated(commonv1.DeltaOp_DELTA_OP_REMOVE, folderID, foldersSnap, tagsSnap)
	return foldersSnap, nil
}

func (e *Engine) ListFoldersAndTags() ([]*conversationsv1.ConversationFolderItem, []string) {
	e.dirMu.RLock()
	defer e.dirMu.RUnlock()
	return cloneFolderSlice(e.folders), slices.Clone(e.tags)
}

func (e *Engine) UpsertTag(tag, previousTag string) ([]string, error) {
	cleanTag, _ := arena.NormalizeLF(strings.TrimSpace(tag))
	prevTag, _ := arena.NormalizeLF(strings.TrimSpace(previousTag))
	if cleanTag == "" {
		return nil, errors.New("store: tag name is required")
	}

	e.dirMu.Lock()
	if prevTag != "" && prevTag != cleanTag {
		replaced := false
		nextTags := make([]string, 0, len(e.tags))
		for _, existing := range e.tags {
			if existing == prevTag {
				if !slices.Contains(nextTags, cleanTag) {
					nextTags = append(nextTags, cleanTag)
				}
				replaced = true
			} else if existing != cleanTag {
				nextTags = append(nextTags, existing)
			} else if !slices.Contains(nextTags, cleanTag) {
				nextTags = append(nextTags, cleanTag)
			}
		}
		if !replaced && !slices.Contains(nextTags, cleanTag) {
			nextTags = append(nextTags, cleanTag)
		}
		e.tags = nextTags
	} else if !slices.Contains(e.tags, cleanTag) {
		e.tags = append(e.tags, cleanTag)
	}
	err := e.saveOrganizationLocked()
	foldersSnap := cloneFolderSlice(e.folders)
	tagsSnap := slices.Clone(e.tags)
	var affected []*convEntry
	if prevTag != "" && prevTag != cleanTag {
		for _, ce := range e.entries {
			ce.mu.RLock()
			if slices.Contains(ce.header.GetTags(), prevTag) {
				affected = append(affected, ce)
			}
			ce.mu.RUnlock()
		}
	}
	e.dirMu.Unlock()
	if err != nil {
		return nil, err
	}

	for _, ce := range affected {
		ce.writeMu.Lock()
		ce.mu.Lock()
		var next []string
		for _, t := range ce.header.GetTags() {
			if t == prevTag {
				t = cleanTag
			}
			if !slices.Contains(next, t) {
				next = append(next, t)
			}
		}
		ce.header.Tags = next
		ce.header.Revision++
		cp := cloneConvItem(ce.header)
		ce.mu.Unlock()
		_ = writeManifestLocked(ce, false)
		ce.writeMu.Unlock()
		e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
	}

	e.broadcastFoldersUpdated(commonv1.DeltaOp_DELTA_OP_UPSERT, cleanTag, foldersSnap, tagsSnap)
	return tagsSnap, nil
}

func (e *Engine) DeleteTag(tag string) ([]string, error) {
	cleanTag, _ := arena.NormalizeLF(strings.TrimSpace(tag))
	if cleanTag == "" {
		return nil, errors.New("store: tag name is required")
	}

	e.dirMu.Lock()
	e.tags = slices.DeleteFunc(e.tags, func(t string) bool { return t == cleanTag })
	err := e.saveOrganizationLocked()
	foldersSnap := cloneFolderSlice(e.folders)
	tagsSnap := slices.Clone(e.tags)
	var affected []*convEntry
	for _, ce := range e.entries {
		ce.mu.RLock()
		if slices.Contains(ce.header.GetTags(), cleanTag) {
			affected = append(affected, ce)
		}
		ce.mu.RUnlock()
	}
	e.dirMu.Unlock()
	if err != nil {
		return nil, err
	}

	for _, ce := range affected {
		ce.writeMu.Lock()
		ce.mu.Lock()
		ce.header.Tags = slices.DeleteFunc(slices.Clone(ce.header.GetTags()), func(t string) bool { return t == cleanTag })
		ce.header.Revision++
		cp := cloneConvItem(ce.header)
		ce.mu.Unlock()
		_ = writeManifestLocked(ce, false)
		ce.writeMu.Unlock()
		e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, cp)
	}

	e.broadcastFoldersUpdated(commonv1.DeltaOp_DELTA_OP_REMOVE, cleanTag, foldersSnap, tagsSnap)
	return tagsSnap, nil
}
