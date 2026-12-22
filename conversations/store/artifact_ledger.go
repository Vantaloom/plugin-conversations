package store

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/node"
)

func cloneArtifactSlice(src []*conversationsv1.ConversationArtifactItem) []*conversationsv1.ConversationArtifactItem {
	if len(src) == 0 {
		return nil
	}
	out := make([]*conversationsv1.ConversationArtifactItem, len(src))
	for i, a := range src {
		out[i] = proto.Clone(a).(*conversationsv1.ConversationArtifactItem)
	}
	return out
}

func diskAttsToProto(src []DiskAttachment) []*conversationsv1.ConversationAttachment {
	if len(src) == 0 {
		return nil
	}
	out := make([]*conversationsv1.ConversationAttachment, 0, len(src))
	for _, a := range src {
		pa := &conversationsv1.ConversationAttachment{
			Id:         a.ID,
			Name:       a.Name,
			MimeType:   a.MimeType,
			ByteLength: a.Bytes,
			BlobRef:    FromDiskBlobRef(a.Blob),
			LocalPath:  a.LocalPath,
			Label:      a.Label,
		}
		if a.Width > 0 && a.Height > 0 {
			pa.ImageDimensions = &commonv1.ImageDimensions{
				Width:  a.Width,
				Height: a.Height,
				Format: a.ImgFormat,
			}
		}
		out = append(out, pa)
	}
	return out
}

func protoAttsToDisk(src []*conversationsv1.ConversationAttachment) []DiskAttachment {
	if len(src) == 0 {
		return nil
	}
	out := make([]DiskAttachment, 0, len(src))
	for _, a := range src {
		da := DiskAttachment{
			ID:        a.GetId(),
			Name:      a.GetName(),
			MimeType:  a.GetMimeType(),
			Bytes:     a.GetByteLength(),
			Blob:      ToDiskBlobRef(a.GetBlobRef()),
			LocalPath: a.GetLocalPath(),
			Label:     a.GetLabel(),
		}
		if dim := a.GetImageDimensions(); dim != nil {
			da.Width = dim.GetWidth()
			da.Height = dim.GetHeight()
			da.ImgFormat = dim.GetFormat()
		}
		out = append(out, da)
	}
	return out
}

func (e *Engine) UploadAttachment(req *conversationsv1.UploadAttachmentRequest) (*conversationsv1.ConversationAttachment, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		if _, err := e.CreateConversation(&conversationsv1.CreateConversationRequest{ConversationId: convID}); err != nil {
			return nil, err
		}
		ce = e.lookupEntry(convID)
	}
	if ce == nil {
		return nil, ErrConversationNotFound
	}

	data := req.GetData()
	var dims *commonv1.ImageDimensions
	if meta, ok := arena.SniffImageDimensions(data); ok {
		dims = &commonv1.ImageDimensions{
			Width:  meta.Width,
			Height: meta.Height,
			Format: meta.Format,
		}
	}

	ce.writeMu.Lock()
	pw, err := e.ensurePackWriterLocked(ce)
	if err != nil {
		ce.writeMu.Unlock()
		return nil, err
	}
	blobRef, err := pw.AppendBytes(data, req.GetMimeType())
	ce.writeMu.Unlock()
	if err != nil {
		return nil, err
	}

	return &conversationsv1.ConversationAttachment{
		Id:              GenerateID("att"),
		Name:            req.GetName(),
		MimeType:        req.GetMimeType(),
		ByteLength:      uint64(len(data)),
		BlobRef:         blobRef,
		ImageDimensions: dims,
		LocalPath:       req.GetLocalPath(),
	}, nil
}

func (e *Engine) ListArtifacts(convID, query string, page *commonv1.PageRequest) ([]*conversationsv1.ConversationArtifactItem, *commonv1.PageMeta) {
	q := strings.ToLower(strings.TrimSpace(query))
	convID = strings.TrimSpace(convID)

	var all []*conversationsv1.ConversationArtifactItem
	e.dirMu.RLock()
	if convID != "" {
		if ce := e.entries[convID]; ce != nil {
			ce.mu.RLock()
			if !ce.deleted {
				all = append(all, cloneArtifactSlice(ce.arts)...)
			}
			ce.mu.RUnlock()
		}
	} else {
		for _, ce := range e.entries {
			ce.mu.RLock()
			if !ce.deleted && len(ce.arts) > 0 {
				all = append(all, cloneArtifactSlice(ce.arts)...)
			}
			ce.mu.RUnlock()
		}
	}
	e.dirMu.RUnlock()

	if q != "" {
		all = slices.DeleteFunc(all, func(a *conversationsv1.ConversationArtifactItem) bool {
			hay := strings.ToLower(a.GetName() + " " + a.GetSummary())
			return !strings.Contains(hay, q)
		})
	}
	slices.SortFunc(all, func(a, b *conversationsv1.ConversationArtifactItem) int {
		if a.GetUpdatedAtUnixMs() != b.GetUpdatedAtUnixMs() {
			if a.GetUpdatedAtUnixMs() > b.GetUpdatedAtUnixMs() {
				return -1
			}
			return 1
		}
		return strings.Compare(b.GetId(), a.GetId())
	})

	total := len(all)
	limit := int(page.GetLimit())
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	startIdx := 0
	if cur := strings.TrimSpace(page.GetCursor()); cur != "" {
		if p, pErr := strconv.Atoi(cur); pErr == nil {
			startIdx = max(0, min(total, p))
		}
	}
	endIdx := min(total, startIdx+limit)
	var nextCur string
	if endIdx < total {
		nextCur = strconv.Itoa(endIdx)
	}
	return all[startIdx:endIdx], &commonv1.PageMeta{
		NextCursor: nextCur,
		HasMore:    endIdx < total,
		TotalCount: uint64(total),
	}
}

func (e *Engine) GetArtifact(convID, artID string, includeContent bool) (*conversationsv1.GetArtifactResponse, error) {
	convID = strings.TrimSpace(convID)
	artID = strings.TrimSpace(artID)

	var foundEntry *convEntry
	var foundArt *conversationsv1.ConversationArtifactItem

	e.dirMu.RLock()
	if convID != "" {
		if ce := e.entries[convID]; ce != nil {
			ce.mu.RLock()
			if !ce.deleted {
				for _, a := range ce.arts {
					if a.GetId() == artID {
						foundEntry = ce
						foundArt = proto.Clone(a).(*conversationsv1.ConversationArtifactItem)
						break
					}
				}
			}
			ce.mu.RUnlock()
		}
	} else {
		for _, ce := range e.entries {
			ce.mu.RLock()
			if !ce.deleted {
				for _, a := range ce.arts {
					if a.GetId() == artID {
						foundEntry = ce
						foundArt = proto.Clone(a).(*conversationsv1.ConversationArtifactItem)
						break
					}
				}
			}
			ce.mu.RUnlock()
			if foundArt != nil {
				break
			}
		}
	}
	e.dirMu.RUnlock()

	if foundArt == nil || foundEntry == nil {
		return nil, ErrArtifactNotFound
	}
	resp := &conversationsv1.GetArtifactResponse{
		Artifact: foundArt,
	}
	if includeContent && foundArt.GetBlobRef().GetBlobId() != "" {
		maxB := uint32(min(foundArt.GetBlobRef().GetByteLength()+1, 8*1024*1024))
		slice, err := ReadBlobSlice(foundEntry.dir, e.fdPool, e.zstd, foundArt.GetBlobRef().GetBlobId(), nil, nil, maxB)
		if err != nil {
			return nil, err
		}
		if slice.IsUTF8Text || (utf8.Valid(slice.Data) && isTextArtifact(foundArt.GetKind(), foundArt.GetMimeType())) {
			resp.Text = string(slice.Data)
		} else {
			resp.Data = slice.Data
		}
	}
	return resp, nil
}

// PutArtifact writes one artifact into the conversation's ledger: its bytes go into the conversation's pack (so they
// count towards the conversation's storage and leave with it), the entry into the manifest. Without an artifact id an
// artifact of the same name in this conversation gets a new version (L68: delivering the same name again = a new
// version, the UI shows the latest); otherwise a new one is created.
func (e *Engine) PutArtifact(req *conversationsv1.PutArtifactRequest) (*conversationsv1.ConversationArtifactItem, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, ErrConversationNotFound
	}

	artID := strings.TrimSpace(req.GetArtifactId())
	name, _ := arena.NormalizeLF(strings.TrimSpace(req.GetName()))
	summary, _ := arena.NormalizeLF(strings.TrimSpace(req.GetSummary()))
	kind := strings.TrimSpace(req.GetKind())
	if kind == "" {
		kind = "report"
	}
	mimeType := strings.TrimSpace(req.GetMimeType())
	roundID := strings.TrimSpace(req.GetRoundId())
	rawSourcePath := strings.TrimSpace(req.GetSourcePath())
	sourcePath := rawSourcePath
	sourceNodeID := ""
	if nID, nativePath, isRemote := node.ParseWorkspaceURI(rawSourcePath, e.nodeID); isRemote {
		sourceNodeID = nID
		sourcePath = nativePath
	} else if rawSourcePath != "" && nativePath != "" && strings.HasPrefix(strings.ToLower(rawSourcePath), "machine://") {
		sourcePath = nativePath
	}
	data := req.GetData()

	var dims *commonv1.ImageDimensions
	if meta, ok := arena.SniffImageDimensions(data); ok {
		dims = &commonv1.ImageDimensions{
			Width:  meta.Width,
			Height: meta.Height,
			Format: meta.Format,
		}
	} else if d := req.GetImageDimensions(); d.GetWidth() > 0 && d.GetHeight() > 0 {
		dims = proto.Clone(d).(*commonv1.ImageDimensions)
	}

	ce.writeMu.Lock()
	var blobRef *commonv1.BlobRef
	if len(data) > 0 {
		pw, err := e.ensurePackWriterLocked(ce)
		if err != nil {
			ce.writeMu.Unlock()
			return nil, err
		}
		if utf8.Valid(data) && isTextArtifact(kind, mimeType) {
			blobRef, err = pw.AppendText(string(data), mimeType)
		} else {
			blobRef, err = pw.AppendBytes(data, mimeType)
		}
		if err != nil {
			ce.writeMu.Unlock()
			return nil, err
		}
	}

	now := time.Now().UnixMilli()
	ce.mu.Lock()
	var existing *conversationsv1.ConversationArtifactItem
	for _, a := range ce.arts {
		if (artID != "" && a.GetId() == artID) || (artID == "" && name != "" && a.GetName() == name) {
			existing = a
			break
		}
	}
	var item *conversationsv1.ConversationArtifactItem
	if existing != nil && roundID != "" && existing.RoundId != roundID {
		if err := saveArtifactPreimage(ce.dir, roundID, existing); err != nil {
			ce.mu.Unlock()
			ce.writeMu.Unlock()
			return nil, err
		}
	}
	if existing != nil {
		existing.Name = name
		existing.Kind = kind
		existing.MimeType = mimeType
		existing.Summary = summary
		if blobRef != nil {
			existing.BlobRef = blobRef
			existing.ImageDimensions = dims
			existing.Version = max(existing.GetVersion(), 1) + 1
		}
		if roundID != "" {
			existing.RoundId = roundID
		}
		if sourcePath != "" {
			existing.SourcePath = sourcePath
			existing.SourceNodeId = sourceNodeID
		}
		existing.UpdatedAtUnixMs = now
		item = proto.Clone(existing).(*conversationsv1.ConversationArtifactItem)
	} else {
		if artID == "" {
			artID = GenerateID("art")
		}
		created := &conversationsv1.ConversationArtifactItem{
			Id:              artID,
			ConversationId:  convID,
			Name:            name,
			Kind:            kind,
			MimeType:        mimeType,
			Summary:         summary,
			BlobRef:         blobRef,
			ImageDimensions: dims,
			CreatedAtUnixMs: now,
			UpdatedAtUnixMs: now,
			RoundId:         roundID,
			Version:         1,
			SourcePath:      sourcePath,
			SourceNodeId:    sourceNodeID,
		}
		ce.arts = append(ce.arts, created)
		item = proto.Clone(created).(*conversationsv1.ConversationArtifactItem)
	}
	ce.header.Revision++
	rev := ce.header.GetRevision()
	ce.mu.Unlock()

	err := writeManifestLocked(ce, false)
	ce.dirtyManifest = false
	ce.writeMu.Unlock()
	if err != nil {
		return nil, err
	}

	e.broadcastArtifactUpsert(convID, item, rev)
	return item, nil
}

// isTextArtifact: the artifact's bytes are text (stored as text in the pack, served as text by GetArtifact).
func isTextArtifact(kind, mimeType string) bool {
	switch kind {
	case "report", "table", "code", "html", "text":
		return true
	}
	mt, _, _ := strings.Cut(strings.ToLower(mimeType), ";")
	mt = strings.TrimSpace(mt)
	switch {
	case strings.HasPrefix(mt, "text/"), strings.HasSuffix(mt, "+json"), strings.HasSuffix(mt, "+xml"):
		return true
	}
	switch mt {
	case "application/json", "application/xml", "application/javascript", "application/x-sh", "application/toml", "application/yaml":
		return true
	}
	return false
}

func (e *Engine) DeleteArtifact(convID, artID string) (bool, error) {
	ce := e.lookupEntry(convID)
	if ce == nil {
		return false, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	ce.mu.Lock()
	before := len(ce.arts)
	ce.arts = slices.DeleteFunc(ce.arts, func(a *conversationsv1.ConversationArtifactItem) bool {
		return a.GetId() == artID
	})
	removed := len(ce.arts) < before
	var rev uint64
	if removed {
		ce.header.Revision++
		rev = ce.header.GetRevision()
	}
	ce.mu.Unlock()
	if removed {
		if err := writeManifestLocked(ce, false); err != nil {
			ce.dirtyManifest = true
			ce.writeMu.Unlock()
			return false, err
		}
		ce.dirtyManifest = false
	}
	ce.writeMu.Unlock()

	if removed {
		e.broadcastArtifactRemove(convID, artID, rev)
	}
	return removed, nil
}
