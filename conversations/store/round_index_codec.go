package store

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/arena"
)

const (
	MaxEventSegmentBytes = 64 * 1024 * 1024 // 64 MiB per events-NNNN.jsonl segment

	roundsIdxMagic      = "VTLRI006"
	roundsIdxVersion    = uint32(6)
	roundsIdxHeaderSize = 64
	roundsIdxRecordSize = 64

	maxUint40 = uint64(0xff_ffff_ffff)

	roundFlagHasFinal    uint8 = 1 << 0
	roundFlagHasError    uint8 = 1 << 1
	roundFlagInterrupted uint8 = 1 << 2
	roundFlagHasPinned   uint8 = 1 << 3
	roundFlagLive        uint8 = 1 << 4
)

// DiskBlobRef is the compact JSON representation of BlobRef inside human-readable events-NNNN.jsonl.
type DiskBlobRef struct {
	BlobID        string `json:"blobId"`
	ByteLength    uint64 `json:"byteLength"`
	LineCount     uint32 `json:"lineCount,omitempty"`
	MimeType      string `json:"mimeType,omitempty"`
	InlinePreview string `json:"inlinePreview,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
}

type DiskAttachment struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	MimeType  string       `json:"mimeType,omitempty"`
	Bytes     uint64       `json:"byteLength,omitempty"`
	Blob      *DiskBlobRef `json:"blob,omitempty"`
	Width     uint32       `json:"width,omitempty"`
	Height    uint32       `json:"height,omitempty"`
	ImgFormat string       `json:"imgFormat,omitempty"`
	LocalPath string       `json:"localPath,omitempty"`
	Label     string       `json:"label,omitempty"`
}

// DiskEventRecord is one append-only UTF-8 JSONL line inside events-NNNN.jsonl (honoring D-21 human/grep readability).
// Updates or removals append a newer line with a higher Rev (or Tombstone=true), keeping events-NNNN.jsonl 100% append-only.
type DiskEventRecord struct {
	ID          string           `json:"id"`
	Seq         uint64           `json:"seq"`
	Rev         uint64           `json:"rev"`
	Tombstone   bool             `json:"tombstone,omitempty"`
	RoundID     string           `json:"roundId,omitempty"`
	RunID       string           `json:"runId,omitempty"`
	Kind        string           `json:"kind"`
	Title       string           `json:"title,omitempty"`
	Detail      string           `json:"detail,omitempty"`
	DetailBlob  *DiskBlobRef     `json:"detailBlob,omitempty"`
	RawInBlob   *DiskBlobRef     `json:"rawInputBlob,omitempty"`
	RawOutBlob  *DiskBlobRef     `json:"rawOutputBlob,omitempty"`
	Status      string           `json:"status,omitempty"`
	ToolPhase   string           `json:"toolPhase,omitempty"`
	ActionLabel string           `json:"actionLabel,omitempty"`
	Meta        string           `json:"meta,omitempty"`
	ModelLabel  string           `json:"modelLabel,omitempty"`
	IsStreaming bool             `json:"isStreaming,omitempty"`
	WakeAnchor  bool             `json:"wakeAnchor,omitempty"`
	CreatedAtMs int64            `json:"createdAt"`
	DurationMs  uint64           `json:"durationMs,omitempty"`
	Tokens      uint64           `json:"tokens,omitempty"`
	Attachments []DiskAttachment `json:"attachments,omitempty"`
	Payload     json.RawMessage  `json:"payload,omitempty"`
}

func ToDiskBlobRef(b *commonv1.BlobRef) *DiskBlobRef {
	if b == nil || b.GetBlobId() == "" {
		return nil
	}
	return &DiskBlobRef{
		BlobID:        b.GetBlobId(),
		ByteLength:    b.GetByteLength(),
		LineCount:     b.GetLineCount(),
		MimeType:      b.GetMimeType(),
		InlinePreview: b.GetInlinePreview(),
		Truncated:     b.GetTruncated(),
	}
}

func FromDiskBlobRef(b *DiskBlobRef) *commonv1.BlobRef {
	if b == nil || b.BlobID == "" {
		return nil
	}
	return &commonv1.BlobRef{
		BlobId:        b.BlobID,
		ByteLength:    b.ByteLength,
		LineCount:     b.LineCount,
		MimeType:      b.MimeType,
		InlinePreview: b.InlinePreview,
		Truncated:     b.Truncated,
	}
}

func isRedundantAssistantDetail(d *DiskEventRecord) bool {
	if d == nil || d.Kind != "assistant" || d.Title == "" {
		return false
	}
	if d.Detail != "" {
		return d.Detail == d.Title
	}
	if d.DetailBlob != nil && d.DetailBlob.BlobID != "" {
		return d.DetailBlob.ByteLength == uint64(len(d.Title)) &&
			strings.HasPrefix(d.Title, d.DetailBlob.InlinePreview)
	}
	return false
}

func ToProtoEvent(d *DiskEventRecord) *conversationsv1.ConversationEventItem {
	if d == nil {
		return nil
	}
	var atts []*conversationsv1.ConversationAttachment
	if len(d.Attachments) > 0 {
		atts = make([]*conversationsv1.ConversationAttachment, 0, len(d.Attachments))
		for _, a := range d.Attachments {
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
			atts = append(atts, pa)
		}
	}
	redundantAssistant := isRedundantAssistantDetail(d)
	detail := d.Detail
	if redundantAssistant {
		detail = ""
	} else if detail == "" && d.DetailBlob != nil && d.DetailBlob.InlinePreview != "" {
		detail = d.DetailBlob.InlinePreview
	}
	var detailBlob *commonv1.BlobRef
	if !redundantAssistant {
		detailBlob = FromDiskBlobRef(d.DetailBlob)
	}
	var payloadStr string
	if len(d.Payload) > 0 {
		payloadStr = string(d.Payload)
	}
	return &conversationsv1.ConversationEventItem{
		Id:              d.ID,
		Seq:             d.Seq,
		Rev:             d.Rev,
		RoundId:         d.RoundID,
		RunId:           d.RunID,
		Kind:            d.Kind,
		Title:           d.Title,
		Detail:          detail,
		DetailBlob:      detailBlob,
		RawInputBlob:    FromDiskBlobRef(d.RawInBlob),
		RawOutputBlob:   FromDiskBlobRef(d.RawOutBlob),
		Status:          d.Status,
		ToolPhase:       d.ToolPhase,
		ActionLabel:     d.ActionLabel,
		Meta:            d.Meta,
		ModelLabel:      d.ModelLabel,
		IsStreaming:     d.IsStreaming,
		WakeAnchor:      d.WakeAnchor,
		CreatedAtUnixMs: d.CreatedAtMs,
		DurationMs:      d.DurationMs,
		Tokens:          d.Tokens,
		Attachments:     atts,
		PayloadJson:     payloadStr,
	}
}

func CloneProtoEvent(e *conversationsv1.ConversationEventItem) *conversationsv1.ConversationEventItem {
	if e == nil {
		return nil
	}
	return proto.Clone(e).(*conversationsv1.ConversationEventItem)
}

func eventSegmentPath(convDir string, seg uint16) string {
	return filepath.Join(convDir, fmt.Sprintf("events-%04d.jsonl", seg))
}

func roundsIdxPath(convDir string) string {
	return filepath.Join(convDir, "rounds.idx")
}

// EventLoc is a pointer-free 16-byte coordinate locating a single JSONL line in events-NNNN.jsonl.
type EventLoc struct {
	Seg    uint16
	Flags  uint16
	Length uint32
	Offset uint64
}

// RoundSlot is a pointer-free struct stored in FlatTable[RoundSlot] and persisted as a fixed 64-byte record in rounds.idx.
// Zero Go heap pointers -> 5,000 rounds = ~380 KB flat memory with 0 GC mark overhead and < 2ms cold-boot load.
type RoundSlot struct {
	RoundIDRef   arena.StringRef
	LeadOffset   uint64
	LeadLen      uint32
	LeadSeg      uint16
	FinalSeg     uint16
	FinalOffset  uint64
	FinalLen     uint32
	StartedAtMs  int64
	EndedAtMs    int64
	Volume       uint64
	TotalTokens  uint64
	DurationMs   uint64
	MidCount     uint32
	ToolCount    uint32
	ThoughtCount uint16
	ReadCount    uint16
	EditCount    uint16
	SearchCount  uint16
	CommandCount uint16
	Flags        uint8
	_pad         uint8
}

// Fixed 64-byte VTLRI004 record layout in rounds.idx:
//
//	[0:4]   RoundIDRef.Offset uint32
//	[4:6]   RoundIDRef.Len uint16
//	[6:8]   LeadSeg uint16
//	[8:12]  LeadOffsetLo uint32
//	[12]    LeadOffsetHi uint8  (40-bit LeadOffset up to 1 TiB per segment)
//	[13]    FinalOffsetHi uint8 (40-bit FinalOffset up to 1 TiB per segment)
//	[14:16] FinalSeg uint16
//	[16:20] LeadLen uint32
//	[20:24] FinalLen uint32
//	[24:28] FinalOffsetLo uint32
//	[28:32] MidCount uint32
//	[32:36] StartedAtLo uint32
//	[36:38] StartedAtHi uint16  (signed 48-bit StartedAtMs)
//	[38]    Flags uint8
//	[39]    VolumeHi uint8      (40-bit Volume up to 1 TiB per round)
//	[40:44] DurationMs uint32
//	[44:48] TotalTokens uint32
//	[48:52] VolumeLo uint32
//	[52:54] ToolCount uint16
//	[54:56] ThoughtCount uint16
//	[56:58] ReadCount uint16
//	[58:60] EditCount uint16
//	[60:62] SearchCount uint16
//	[62:64] CommandCount uint16
func encodeRoundRecord64(dst []byte, s *RoundSlot) {
	_ = dst[63]
	leadOff := min(s.LeadOffset, maxUint40)
	finalOff := min(s.FinalOffset, maxUint40)
	vol := min(s.Volume, maxUint40)
	uStart := uint64(s.StartedAtMs)

	binary.LittleEndian.PutUint32(dst[0:4], s.RoundIDRef.Offset)
	binary.LittleEndian.PutUint16(dst[4:6], uint16(min(s.RoundIDRef.Len, 65535)))
	binary.LittleEndian.PutUint16(dst[6:8], s.LeadSeg)
	binary.LittleEndian.PutUint32(dst[8:12], uint32(leadOff&0xffff_ffff))
	dst[12] = uint8((leadOff >> 32) & 0xff)
	dst[13] = uint8((finalOff >> 32) & 0xff)
	binary.LittleEndian.PutUint16(dst[14:16], s.FinalSeg)
	binary.LittleEndian.PutUint32(dst[16:20], s.LeadLen)
	binary.LittleEndian.PutUint32(dst[20:24], s.FinalLen)
	binary.LittleEndian.PutUint32(dst[24:28], uint32(finalOff&0xffff_ffff))
	binary.LittleEndian.PutUint32(dst[28:32], s.MidCount)
	binary.LittleEndian.PutUint32(dst[32:36], uint32(uStart&0xffff_ffff))
	binary.LittleEndian.PutUint16(dst[36:38], uint16((uStart>>32)&0xffff))
	dst[38] = s.Flags
	dst[39] = uint8((vol >> 32) & 0xff)
	binary.LittleEndian.PutUint32(dst[40:44], uint32(min(s.DurationMs, uint64(^uint32(0)))))
	binary.LittleEndian.PutUint32(dst[44:48], uint32(min(s.TotalTokens, uint64(^uint32(0)))))
	binary.LittleEndian.PutUint32(dst[48:52], uint32(vol&0xffff_ffff))
	binary.LittleEndian.PutUint16(dst[52:54], uint16(min(s.ToolCount, 65535)))
	binary.LittleEndian.PutUint16(dst[54:56], s.ThoughtCount)
	binary.LittleEndian.PutUint16(dst[56:58], s.ReadCount)
	binary.LittleEndian.PutUint16(dst[58:60], s.EditCount)
	binary.LittleEndian.PutUint16(dst[60:62], s.SearchCount)
	binary.LittleEndian.PutUint16(dst[62:64], s.CommandCount)
}

func decodeRoundRecord64(src []byte) RoundSlot {
	_ = src[63]
	strOff := binary.LittleEndian.Uint32(src[0:4])
	strLen := uint32(binary.LittleEndian.Uint16(src[4:6]))
	leadSeg := binary.LittleEndian.Uint16(src[6:8])
	leadOff := uint64(binary.LittleEndian.Uint32(src[8:12])) | (uint64(src[12]) << 32)
	finalOff := uint64(binary.LittleEndian.Uint32(src[24:28])) | (uint64(src[13]) << 32)
	finalSeg := binary.LittleEndian.Uint16(src[14:16])
	leadLen := binary.LittleEndian.Uint32(src[16:20])
	finalLen := binary.LittleEndian.Uint32(src[20:24])
	midCnt := binary.LittleEndian.Uint32(src[28:32])
	startU48 := uint64(binary.LittleEndian.Uint32(src[32:36])) | (uint64(binary.LittleEndian.Uint16(src[36:38])) << 32)
	startedAt := int64(startU48<<16) >> 16
	flags := src[38]
	durMs := uint64(binary.LittleEndian.Uint32(src[40:44]))
	tok := uint64(binary.LittleEndian.Uint32(src[44:48]))
	vol := uint64(binary.LittleEndian.Uint32(src[48:52])) | (uint64(src[39]) << 32)
	toolCnt := uint32(binary.LittleEndian.Uint16(src[52:54]))
	thoughtCnt := binary.LittleEndian.Uint16(src[54:56])
	readCnt := binary.LittleEndian.Uint16(src[56:58])
	editCnt := binary.LittleEndian.Uint16(src[58:60])
	searchCnt := binary.LittleEndian.Uint16(src[60:62])
	cmdCnt := binary.LittleEndian.Uint16(src[62:64])

	return RoundSlot{
		RoundIDRef:   arena.StringRef{Offset: strOff, Len: strLen},
		LeadSeg:      leadSeg,
		LeadOffset:   leadOff,
		LeadLen:      leadLen,
		FinalSeg:     finalSeg,
		FinalOffset:  finalOff,
		FinalLen:     finalLen,
		StartedAtMs:  startedAt,
		EndedAtMs:    startedAt + int64(durMs),
		DurationMs:   durMs,
		Volume:       vol,
		TotalTokens:  tok,
		MidCount:     midCnt,
		ToolCount:    toolCnt,
		ThoughtCount: thoughtCnt,
		ReadCount:    readCnt,
		EditCount:    editCnt,
		SearchCount:  searchCnt,
		CommandCount: cmdCnt,
		Flags:        flags,
	}
}

// WriteRoundsIdxFile writes:
//
//	[0:64]                    64B VTLRI004 Header
//	[64 : 64 + N*64]          N * 64B Fixed-Stride RoundSlot records
//	[64 + N*64 : end]         Contiguous RoundID UTF-8 string pool + 4B BodyCRC32
func WriteRoundsIdxFile(convDir string, idx *ConvIndex, syncDisk bool) error {
	roundCount := idx.Rounds.Len()
	strBytes := idx.StrArena.Bytes(arena.StringRef{Offset: 0, Len: uint32(idx.StrArena.Len())})
	bodyLen := roundCount*roundsIdxRecordSize + len(strBytes)
	buf := make([]byte, roundsIdxHeaderSize+bodyLen+4)

	copy(buf[0:8], roundsIdxMagic)
	binary.LittleEndian.PutUint32(buf[8:12], roundsIdxVersion)
	binary.LittleEndian.PutUint16(buf[12:14], idx.LastSeg)
	binary.LittleEndian.PutUint16(buf[14:16], 0)
	binary.LittleEndian.PutUint64(buf[16:24], idx.LastOffset)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(roundCount))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(len(strBytes)))
	binary.LittleEndian.PutUint64(buf[32:40], idx.TotalVol)
	binary.LittleEndian.PutUint64(buf[40:48], idx.NextSeq)
	binary.LittleEndian.PutUint64(buf[48:56], idx.EventCount)
	hdrCRC := crc32.Checksum(buf[0:60], crcCastagnoliTable)
	binary.LittleEndian.PutUint32(buf[60:64], hdrCRC)

	rawSlots := idx.Rounds.Slice()
	for i := range rawSlots {
		off := roundsIdxHeaderSize + i*roundsIdxRecordSize
		encodeRoundRecord64(buf[off:off+roundsIdxRecordSize], &rawSlots[i])
	}
	strStart := roundsIdxHeaderSize + roundCount*roundsIdxRecordSize
	copy(buf[strStart:strStart+len(strBytes)], strBytes)

	bodyCRC := crc32.Checksum(buf[roundsIdxHeaderSize:roundsIdxHeaderSize+bodyLen], crcCastagnoliTable)
	binary.LittleEndian.PutUint32(buf[roundsIdxHeaderSize+bodyLen:], bodyCRC)

	return AtomicWriteFile(roundsIdxPath(convDir), buf, syncDisk)
}
