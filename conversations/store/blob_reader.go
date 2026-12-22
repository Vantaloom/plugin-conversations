package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

func (e *Engine) ensurePackWriterLocked(ce *convEntry) (*PackWriter, error) {
	if ce.packWriter == nil {
		pw, err := OpenPackWriter(ce.dir, e.zstd, e.fdPool)
		if err != nil {
			return nil, err
		}
		ce.packWriter = pw
	}
	e.touchActiveCache(ce)
	return ce.packWriter, nil
}

func (e *Engine) offloadTextBlobLocked(ce *convEntry, raw string, mimeType string) (*DiskBlobRef, error) {
	pw, err := e.ensurePackWriterLocked(ce)
	if err != nil {
		return nil, err
	}
	ref, err := pw.AppendText(raw, mimeType)
	if err != nil {
		return nil, err
	}
	return ToDiskBlobRef(ref), nil
}

func (e *Engine) appendJSONLRecordLocked(ce *convEntry, idx *ConvIndex, rec *DiskEventRecord) (EventLoc, error) {
	rawLine, err := json.Marshal(rec)
	if err != nil {
		return EventLoc{}, err
	}
	rawLine = append(rawLine, '\n')
	lineLen := uint64(len(rawLine))

	if idx.LastOffset > 0 && idx.LastOffset+lineLen > MaxEventSegmentBytes {
		if ce.eventFile != nil {
			_ = ce.eventFile.Sync()
			_ = ce.eventFile.Close()
			ce.eventFile = nil
		}
		idx.LastSeg++
		idx.LastOffset = 0
	}

	if ce.eventFile == nil {
		if err := os.MkdirAll(ce.dir, 0o755); err != nil {
			return EventLoc{}, err
		}
		segPath := eventSegmentPath(ce.dir, idx.LastSeg)
		f, err := OpenFileRetry(segPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil && IsEMFILE(err) {
			e.trimActiveCacheOverflow()
			e.fdPool.evictIdleOne()
			f, err = OpenFileRetry(segPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		}
		if err != nil {
			return EventLoc{}, err
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return EventLoc{}, err
		}
		ce.eventFile = f
		idx.LastOffset = uint64(st.Size())
	}

	writeOff := idx.LastOffset
	if _, err := ce.eventFile.Write(rawLine); err != nil {
		return EventLoc{}, err
	}
	idx.LastOffset += lineLen

	return EventLoc{
		Seg:    idx.LastSeg,
		Length: uint32(lineLen),
		Offset: writeOff,
	}, nil
}

// ReadBlob reads a positional UTF-8 or binary window of an offloaded Packfile blob by BlobId or EventId.
// Returns ErrConversationNotFound if the conversation does not exist, and ErrBlobNotFound if the target blob does not exist.
func (e *Engine) ReadBlob(req *conversationsv1.ReadConversationBlobRequest) (*conversationsv1.ReadConversationBlobResponse, error) {
	convID := strings.TrimSpace(req.GetConversationId())
	ce := e.lookupEntry(convID)
	if ce == nil {
		return nil, ErrConversationNotFound
	}

	blobID := strings.TrimSpace(req.GetBlobId())
	if blobID == "" && req.GetEventId() != "" {
		evID := strings.TrimSpace(req.GetEventId())
		ce.writeMu.Lock()
		if ce.liveEvents != nil {
			if liveRec, ok := ce.liveEvents[evID]; ok && liveRec != nil {
				if liveRec.DetailBlob != nil && liveRec.DetailBlob.BlobID != "" {
					blobID = liveRec.DetailBlob.BlobID
				} else if liveRec.RawOutBlob != nil && liveRec.RawOutBlob.BlobID != "" {
					blobID = liveRec.RawOutBlob.BlobID
				}
			}
		}
		if blobID == "" {
			if idx, err := e.ensureIndexLocked(ce); err == nil {
				blobID = idx.BlobByEvID[evID]
				if blobID == "" {
					if loc, ok := idx.RecentLocs[evID]; ok {
						if rec, rErr := ReadEventAt(ce.dir, e.fdPool, loc.Seg, loc.Offset, loc.Length); rErr == nil {
							if rec.DetailBlob != nil {
								blobID = rec.DetailBlob.BlobID
							} else if rec.RawOutBlob != nil {
								blobID = rec.RawOutBlob.BlobID
							}
						}
					}
				}
				if blobID == "" {
					blobID = e.findBlobIDByEventScan(ce.dir, evID)
					if blobID != "" {
						idx.BlobByEvID[evID] = blobID
					}
				}
			}
		}
		ce.writeMu.Unlock()
	}
	if blobID == "" {
		return nil, ErrBlobNotFound
	}

	res, err := ReadBlobSlice(ce.dir, e.fdPool, e.zstd, blobID, req.BeforeOffset, req.AfterOffset, req.GetMaxBytes())
	if err != nil {
		if errors.Is(err, ErrInvalidBlobID) || errors.Is(err, ErrBlobNotFound) {
			return nil, fmt.Errorf("%w: %s", ErrBlobNotFound, blobID)
		}
		return nil, err
	}
	out := &conversationsv1.ReadConversationBlobResponse{
		StartOffset: res.StartOffset,
		EndOffset:   res.EndOffset,
		TotalBytes:  res.TotalBytes,
		HasEarlier:  res.HasEarlier,
		HasMore:     res.HasMore,
	}
	if res.IsUTF8Text {
		out.Text = string(res.Data)
		out.MimeType = "text/plain; charset=utf-8"
	} else {
		out.Data = res.Data
		out.MimeType = "application/octet-stream"
	}
	return out, nil
}

func (e *Engine) findBlobIDByEventScan(convDir, evID string) string {
	segs, err := discoverEventSegments(convDir)
	if err != nil {
		return ""
	}
	needle := []byte(`"id":"` + evID + `"`)
	for i := len(segs) - 1; i >= 0; i-- {
		f, oErr := OpenFileRetry(eventSegmentPath(convDir, segs[i]), os.O_RDONLY, 0)
		if oErr != nil {
			continue
		}
		sc := NewLargeLineScanner(f)
		var found string
		var tombstoned bool
		for sc.Scan() {
			line := sc.Bytes()
			if bytes.Contains(line, needle) {
				var rec DiskEventRecord
				if json.Unmarshal(line, &rec) == nil && rec.ID == evID {
					if rec.Tombstone {
						found = ""
						tombstoned = true
					} else {
						tombstoned = false
						if rec.DetailBlob != nil && rec.DetailBlob.BlobID != "" {
							found = rec.DetailBlob.BlobID
						} else if rec.RawOutBlob != nil && rec.RawOutBlob.BlobID != "" {
							found = rec.RawOutBlob.BlobID
						}
					}
				}
			}
		}
		_ = f.Close()
		if tombstoned {
			return ""
		}
		if found != "" {
			return found
		}
	}
	return ""
}

// LargeLineScanner wraps a 16MiB-capable line scanner for JSONL fallback lookup.
type LargeLineScanner struct {
	r  *os.File
	sc interface {
		Scan() bool
		Bytes() []byte
	}
}

func NewLargeLineScanner(f *os.File) *LargeLineScanner {
	s := newBufioScanner16M(f)
	return &LargeLineScanner{r: f, sc: s}
}

func (l *LargeLineScanner) Scan() bool    { return l.sc.Scan() }
func (l *LargeLineScanner) Bytes() []byte { return l.sc.Bytes() }
