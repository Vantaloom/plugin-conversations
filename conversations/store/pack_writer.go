package store

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	"vantaloom.dev/sdk/go/arena"
)

const (
	MaxPackSegmentBytes  = 64 * 1024 * 1024 // 64 MiB per blobs-NNNN.pack segment
	InlineTextThreshold  = 4 * 1024         // > 4 KiB text offloads into blobs-NNNN.pack
	InlinePreviewMaxByte = 512
	PackChunkBytes       = 64 * 1024 // 64 KiB random-access zstd sliceable chunks

	packFrameMagic = "VTLB"
	packHeaderSize = 32

	packFlagRaw         uint16 = 0x0001
	packFlagZstdSingle  uint16 = 0x0002
	packFlagZstdChunked uint16 = 0x0004
	packFlagIsUTF8Text  uint16 = 0x0010
)

var (
	ErrInvalidBlobID    = errors.New("store: invalid packfile blob_id coordinate")
	ErrCorruptBlobFrame = errors.New("store: corrupt packfile frame header or checksum")
	crcCastagnoliTable  = crc32.MakeTable(crc32.Castagnoli)
)

type blobCoord struct {
	seg       uint16
	offset    uint64
	storedLen uint64
	rawLen    uint64
	flags     uint16
}

func formatBlobID(c blobCoord) string {
	return fmt.Sprintf("p%04x:%x:%x:%x:%x", c.seg, c.offset, c.storedLen, c.rawLen, c.flags)
}

func parseBlobID(id string) (blobCoord, error) {
	if !strings.HasPrefix(id, "p") {
		return blobCoord{}, ErrInvalidBlobID
	}
	parts := strings.Split(id[1:], ":")
	if len(parts) != 5 {
		return blobCoord{}, ErrInvalidBlobID
	}
	seg, err := strconv.ParseUint(parts[0], 16, 16)
	if err != nil {
		return blobCoord{}, ErrInvalidBlobID
	}
	off, err := strconv.ParseUint(parts[1], 16, 64)
	if err != nil {
		return blobCoord{}, ErrInvalidBlobID
	}
	stored, err := strconv.ParseUint(parts[2], 16, 64)
	if err != nil {
		return blobCoord{}, ErrInvalidBlobID
	}
	raw, err := strconv.ParseUint(parts[3], 16, 64)
	if err != nil {
		return blobCoord{}, ErrInvalidBlobID
	}
	flags, err := strconv.ParseUint(parts[4], 16, 16)
	if err != nil {
		return blobCoord{}, ErrInvalidBlobID
	}
	return blobCoord{
		seg:       uint16(seg),
		offset:    off,
		storedLen: stored,
		rawLen:    raw,
		flags:     uint16(flags),
	}, nil
}

func packSegmentPath(convDir string, seg uint16) string {
	return filepath.Join(convDir, fmt.Sprintf("blobs-%04d.pack", seg))
}

// PackWriter appends zstd-compressed single or 64KiB-chunked frames into blobs-NNNN.pack for one conversation
// (owned exclusively by the conversation's Single-Writer).
type PackWriter struct {
	convDir string
	codec   *arena.ZstdCodec
	fdPool  *FDPool
	curSeg  uint16
	curFile *os.File
	curOff  uint64
}

func OpenPackWriter(convDir string, codec *arena.ZstdCodec, fdPool *FDPool) (*PackWriter, error) {
	pw := &PackWriter{
		convDir: convDir,
		codec:   codec,
		fdPool:  fdPool,
	}
	entries, err := os.ReadDir(convDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var maxSeg uint16
	found := false
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "blobs-") && strings.HasSuffix(name, ".pack") && len(name) == 15 {
			if v, pErr := strconv.ParseUint(name[6:10], 10, 16); pErr == nil {
				if !found || uint16(v) > maxSeg {
					maxSeg = uint16(v)
					found = true
				}
			}
		}
	}
	if found {
		pw.curSeg = maxSeg
		p := packSegmentPath(convDir, maxSeg)
		if st, sErr := os.Stat(p); sErr == nil {
			pw.curOff = uint64(st.Size())
		}
	}
	return pw, nil
}

func (pw *PackWriter) ensureOpen(needed uint64) error {
	if pw.curFile != nil && pw.curOff > 0 && pw.curOff+needed > MaxPackSegmentBytes {
		_ = pw.curFile.Close()
		pw.curFile = nil
		pw.curSeg++
		pw.curOff = 0
	}
	if pw.curFile == nil {
		if err := os.MkdirAll(pw.convDir, 0o755); err != nil {
			return err
		}
		p := packSegmentPath(pw.convDir, pw.curSeg)
		f, err := OpenFileRetry(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return err
		}
		pw.curFile = f
		pw.curOff = uint64(st.Size())
	}
	return nil
}

// AppendText normalizes bare \r / \r\n -> \n and writes the UTF-8 payload into blobs-NNNN.pack.
func (pw *PackWriter) AppendText(raw string, mimeType string) (*commonv1.BlobRef, error) {
	clean, lines := arena.NormalizeLF(raw)
	if mimeType == "" {
		mimeType = "text/plain; charset=utf-8"
	}
	preview := clean
	truncated := false
	if len(preview) > InlinePreviewMaxByte {
		end := snapUTF8End([]byte(preview), InlinePreviewMaxByte)
		preview = preview[:end]
		truncated = true
	}
	ref, err := pw.appendRaw([]byte(clean), lines, mimeType, true)
	if err != nil {
		return nil, err
	}
	ref.InlinePreview = preview
	ref.Truncated = truncated
	return ref, nil
}

// AppendBytes writes binary bytes (e.g., images, PDFs, binary artifacts) into blobs-NNNN.pack without text mutation.
func (pw *PackWriter) AppendBytes(data []byte, mimeType string) (*commonv1.BlobRef, error) {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return pw.appendRaw(data, 0, mimeType, false)
}

func (pw *PackWriter) appendRaw(raw []byte, lineCount uint32, mimeType string, isText bool) (*commonv1.BlobRef, error) {
	rawLen := uint64(len(raw))
	sum := sha256.Sum256(raw)

	var payload []byte
	var flags uint16
	if isText {
		flags |= packFlagIsUTF8Text
	}

	if rawLen <= 256 || pw.codec == nil {
		flags |= packFlagRaw
		payload = raw
	} else if rawLen <= PackChunkBytes {
		compressed := pw.codec.Encode(nil, raw)
		if len(compressed)+8 < len(raw) {
			flags |= packFlagZstdSingle
			payload = compressed
		} else {
			flags |= packFlagRaw
			payload = raw
		}
	} else {
		// Multi-chunk 64KiB zstd layout for O(1) random-access window slicing on multi-MB outputs:
		// [chunkCount uint32][endOff_0 uint32]...[endOff_{N-1} uint32][chunk_0 bytes]...[chunk_{N-1} bytes]
		flags |= packFlagZstdChunked
		chunkCount := int((rawLen + PackChunkBytes - 1) / PackChunkBytes)
		dirBytes := 4 + chunkCount*4
		buf := make([]byte, dirBytes, dirBytes+int(rawLen/2))
		binary.LittleEndian.PutUint32(buf[0:4], uint32(chunkCount))
		dataStart := dirBytes
		for i := range chunkCount {
			cs := i * PackChunkBytes
			ce := min(cs+PackChunkBytes, len(raw))
			buf = pw.codec.Encode(buf, raw[cs:ce])
			relEnd := uint32(len(buf) - dataStart)
			binary.LittleEndian.PutUint32(buf[4+i*4:8+i*4], relEnd)
		}
		payload = buf
	}

	storedLen := uint64(len(payload))
	totalFrame := packHeaderSize + storedLen
	if err := pw.ensureOpen(totalFrame); err != nil {
		return nil, err
	}

	// CRC32C (Castagnoli) is computed over the exact stored frame payload bytes (`payload` of length `storedLen`).
	var hdr [packHeaderSize]byte
	copy(hdr[0:4], packFrameMagic)
	binary.LittleEndian.PutUint16(hdr[4:6], flags)
	binary.LittleEndian.PutUint16(hdr[6:8], 0)
	binary.LittleEndian.PutUint64(hdr[8:16], rawLen)
	binary.LittleEndian.PutUint64(hdr[16:24], storedLen)
	binary.LittleEndian.PutUint32(hdr[24:28], crc32.Checksum(payload, crcCastagnoliTable))
	binary.LittleEndian.PutUint32(hdr[28:32], lineCount)

	frameStart := pw.curOff
	frameBuf := make([]byte, totalFrame)
	copy(frameBuf[0:packHeaderSize], hdr[:])
	copy(frameBuf[packHeaderSize:], payload)

	if _, err := pw.curFile.Write(frameBuf); err != nil {
		return nil, err
	}
	pw.curOff += totalFrame

	coord := blobCoord{
		seg:       pw.curSeg,
		offset:    frameStart,
		storedLen: storedLen,
		rawLen:    rawLen,
		flags:     flags,
	}
	return &commonv1.BlobRef{
		BlobId:     formatBlobID(coord),
		ByteLength: rawLen,
		LineCount:  lineCount,
		MimeType:   mimeType,
		Sha256:     sum[:],
	}, nil
}

func (pw *PackWriter) Sync() error {
	if pw.curFile != nil {
		return pw.curFile.Sync()
	}
	return nil
}

func (pw *PackWriter) Close() error {
	if pw.curFile != nil {
		err := pw.curFile.Close()
		pw.curFile = nil
		return err
	}
	return nil
}
