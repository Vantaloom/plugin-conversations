package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"unicode/utf8"

	"vantaloom.dev/sdk/go/arena"
)

const packInlineCRCVerifyMaxBytes = 256 * 1024

// ReadBlobResult represents a positional byte/UTF-8 window read from blobs-NNNN.pack.
type ReadBlobResult struct {
	Data        []byte
	StartOffset uint64
	EndOffset   uint64
	TotalBytes  uint64
	HasEarlier  bool
	HasMore     bool
	IsUTF8Text  bool
}

func verifyStoredPayloadCRC(fdPool *FDPool, segPath string, payloadOff int64, storedLen uint64, expectedCRC uint32) error {
	h := crc32.New(crcCastagnoliTable)
	bufSize := int(min(storedLen, uint64(packInlineCRCVerifyMaxBytes)))
	if bufSize <= 0 {
		if expectedCRC != 0 {
			return fmt.Errorf("%w: empty payload crc32 mismatch (want 0x%08x)", ErrCorruptBlobFrame, expectedCRC)
		}
		return nil
	}
	buf := make([]byte, bufSize)
	var readTotal uint64
	for readTotal < storedLen {
		want := int(min(uint64(len(buf)), storedLen-readTotal))
		n, rErr := fdPool.ReadAt(segPath, buf[:want], payloadOff+int64(readTotal))
		if rErr != nil || n != want {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return rErr
			}
			return ErrCorruptBlobFrame
		}
		_, _ = h.Write(buf[:n])
		readTotal += uint64(n)
	}
	if got := h.Sum32(); got != expectedCRC {
		return fmt.Errorf("%w: crc32 mismatch (got 0x%08x, want 0x%08x)", ErrCorruptBlobFrame, got, expectedCRC)
	}
	return nil
}

// ReadBlobSlice reads either the full blob or a random-access byte window [start, end) via lock-free pread (FDPool),
// verifying the frame's Castagnoli CRC32C checksum across raw, single-zstd, and 64KiB-chunked zstd frames, while
// decompressing ONLY the intersecting 64KiB zstd chunks when reading multi-megabyte logs.
func ReadBlobSlice(
	convDir string,
	fdPool *FDPool,
	codec *arena.ZstdCodec,
	blobID string,
	beforeOffset *uint64,
	afterOffset *uint64,
	maxBytes uint32,
) (ReadBlobResult, error) {
	coord, err := parseBlobID(blobID)
	if err != nil {
		return ReadBlobResult{}, err
	}
	segPath := packSegmentPath(convDir, coord.seg)

	var hdr [packHeaderSize]byte
	if n, rErr := fdPool.ReadAt(segPath, hdr[:], int64(coord.offset)); rErr != nil || n != packHeaderSize {
		if rErr != nil {
			if errors.Is(rErr, os.ErrNotExist) || (errors.Is(rErr, io.EOF) && n == 0) {
				return ReadBlobResult{}, ErrBlobNotFound
			}
			return ReadBlobResult{}, rErr
		}
		return ReadBlobResult{}, ErrCorruptBlobFrame
	}
	if string(hdr[0:4]) != packFrameMagic {
		return ReadBlobResult{}, ErrCorruptBlobFrame
	}
	flags := binary.LittleEndian.Uint16(hdr[4:6])
	rawLen := binary.LittleEndian.Uint64(hdr[8:16])
	storedLen := binary.LittleEndian.Uint64(hdr[16:24])
	expectedCRC := binary.LittleEndian.Uint32(hdr[24:28])
	if rawLen != coord.rawLen || storedLen != coord.storedLen {
		return ReadBlobResult{}, ErrCorruptBlobFrame
	}

	isText := (flags & packFlagIsUTF8Text) != 0
	if rawLen == 0 {
		if storedLen != 0 || expectedCRC != 0 {
			return ReadBlobResult{}, ErrCorruptBlobFrame
		}
		return ReadBlobResult{IsUTF8Text: isText}, nil
	}

	limit := uint64(maxBytes)
	if limit == 0 {
		limit = 64 * 1024
	}
	if limit > 8*1024*1024 {
		limit = 8 * 1024 * 1024
	}

	var reqStart, reqEnd uint64
	switch {
	case beforeOffset != nil:
		reqEnd = min(*beforeOffset, rawLen)
		if reqEnd > limit {
			reqStart = reqEnd - limit
		} else {
			reqStart = 0
		}
	case afterOffset != nil:
		reqStart = min(*afterOffset, rawLen)
		reqEnd = min(reqStart+limit, rawLen)
	default:
		reqEnd = rawLen
		if reqEnd > limit {
			reqStart = reqEnd - limit
		} else {
			reqStart = 0
		}
	}

	payloadOff := int64(coord.offset + packHeaderSize)
	if reqStart >= reqEnd {
		if err := verifyStoredPayloadCRC(fdPool, segPath, payloadOff, storedLen, expectedCRC); err != nil {
			return ReadBlobResult{}, err
		}
		return ReadBlobResult{
			StartOffset: reqStart,
			EndOffset:   reqStart,
			TotalBytes:  rawLen,
			HasEarlier:  reqStart > 0,
			HasMore:     reqStart < rawLen,
			IsUTF8Text:  isText,
		}, nil
	}

	var window []byte
	switch {
	case (flags & packFlagRaw) != 0:
		if storedLen != rawLen {
			return ReadBlobResult{}, ErrCorruptBlobFrame
		}
		if storedLen <= packInlineCRCVerifyMaxBytes {
			full := make([]byte, int(storedLen))
			if n, rErr := fdPool.ReadAt(segPath, full, payloadOff); rErr != nil || n != int(storedLen) {
				if rErr != nil && !errors.Is(rErr, io.EOF) {
					return ReadBlobResult{}, rErr
				}
				return ReadBlobResult{}, ErrCorruptBlobFrame
			}
			if got := crc32.Checksum(full, crcCastagnoliTable); got != expectedCRC {
				return ReadBlobResult{}, fmt.Errorf("%w: raw frame crc32 mismatch (got 0x%08x, want 0x%08x)", ErrCorruptBlobFrame, got, expectedCRC)
			}
			window = full[reqStart:reqEnd]
		} else {
			if err := verifyStoredPayloadCRC(fdPool, segPath, payloadOff, storedLen, expectedCRC); err != nil {
				return ReadBlobResult{}, err
			}
			winLen := int(reqEnd - reqStart)
			window = make([]byte, winLen)
			if n, rErr := fdPool.ReadAt(segPath, window, payloadOff+int64(reqStart)); rErr != nil || n != winLen {
				if rErr != nil && !errors.Is(rErr, io.EOF) {
					return ReadBlobResult{}, rErr
				}
				return ReadBlobResult{}, ErrCorruptBlobFrame
			}
		}

	case (flags & packFlagZstdSingle) != 0:
		comp := make([]byte, int(storedLen))
		if n, rErr := fdPool.ReadAt(segPath, comp, payloadOff); rErr != nil || n != int(storedLen) {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return ReadBlobResult{}, rErr
			}
			return ReadBlobResult{}, ErrCorruptBlobFrame
		}
		if got := crc32.Checksum(comp, crcCastagnoliTable); got != expectedCRC {
			return ReadBlobResult{}, fmt.Errorf("%w: zstd frame crc32 mismatch (got 0x%08x, want 0x%08x)", ErrCorruptBlobFrame, got, expectedCRC)
		}
		full, dErr := codec.Decode(nil, comp)
		if dErr != nil || uint64(len(full)) != rawLen {
			return ReadBlobResult{}, ErrCorruptBlobFrame
		}
		window = full[reqStart:reqEnd]

	case (flags & packFlagZstdChunked) != 0:
		var err error
		window, err = readChunkedZstdWindow(fdPool, codec, segPath, payloadOff, storedLen, expectedCRC, reqStart, reqEnd)
		if err != nil {
			return ReadBlobResult{}, err
		}

	default:
		return ReadBlobResult{}, ErrCorruptBlobFrame
	}

	// Snap UTF-8 boundaries when slicing inside multi-byte UTF-8 text so we never emit half a rune!
	if isText && len(window) > 0 {
		trimLeft := 0
		if reqStart > 0 {
			trimLeft = snapUTF8Start(window)
		}
		trimRight := len(window)
		if reqEnd < rawLen {
			trimRight = snapUTF8End(window, len(window))
		}
		if trimLeft < trimRight {
			window = window[trimLeft:trimRight]
			reqStart += uint64(trimLeft)
			reqEnd = reqStart + uint64(len(window))
		}
	}

	return ReadBlobResult{
		Data:        window,
		StartOffset: reqStart,
		EndOffset:   reqEnd,
		TotalBytes:  rawLen,
		HasEarlier:  reqStart > 0,
		HasMore:     reqEnd < rawLen,
		IsUTF8Text:  isText,
	}, nil
}

func readChunkedZstdWindow(
	fdPool *FDPool,
	codec *arena.ZstdCodec,
	segPath string,
	payloadOff int64,
	storedLen uint64,
	expectedCRC uint32,
	reqStart uint64,
	reqEnd uint64,
) ([]byte, error) {
	if storedLen < 8 {
		return nil, ErrCorruptBlobFrame
	}
	var dirBuf []byte
	var chunkCount int
	var dirBytes int
	var inlinePayload []byte

	if storedLen <= packInlineCRCVerifyMaxBytes {
		inlinePayload = make([]byte, int(storedLen))
		if n, rErr := fdPool.ReadAt(segPath, inlinePayload, payloadOff); rErr != nil || n != int(storedLen) {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return nil, rErr
			}
			return nil, ErrCorruptBlobFrame
		}
		if got := crc32.Checksum(inlinePayload, crcCastagnoliTable); got != expectedCRC {
			return nil, fmt.Errorf("%w: chunked zstd crc32 mismatch (got 0x%08x, want 0x%08x)", ErrCorruptBlobFrame, got, expectedCRC)
		}
		chunkCount = int(binary.LittleEndian.Uint32(inlinePayload[0:4]))
		dirBytes = 4 + chunkCount*4
		if chunkCount <= 0 || uint64(dirBytes) > storedLen {
			return nil, ErrCorruptBlobFrame
		}
		dirBuf = inlinePayload[4:dirBytes]
	} else {
		if err := verifyStoredPayloadCRC(fdPool, segPath, payloadOff, storedLen, expectedCRC); err != nil {
			return nil, err
		}
		var countBuf [4]byte
		if n, rErr := fdPool.ReadAt(segPath, countBuf[:], payloadOff); rErr != nil || n != 4 {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return nil, rErr
			}
			return nil, ErrCorruptBlobFrame
		}
		chunkCount = int(binary.LittleEndian.Uint32(countBuf[:]))
		dirBytes = 4 + chunkCount*4
		if chunkCount <= 0 || uint64(dirBytes) > storedLen {
			return nil, ErrCorruptBlobFrame
		}
		dirBuf = make([]byte, chunkCount*4)
		if n, rErr := fdPool.ReadAt(segPath, dirBuf, payloadOff+4); rErr != nil || n != len(dirBuf) {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return nil, rErr
			}
			return nil, ErrCorruptBlobFrame
		}
	}

	firstChunk := int(reqStart / PackChunkBytes)
	lastChunk := int((reqEnd - 1) / PackChunkBytes)
	if firstChunk >= chunkCount {
		return nil, ErrCorruptBlobFrame
	}
	if lastChunk >= chunkCount {
		lastChunk = chunkCount - 1
	}

	var compStart uint32
	if firstChunk > 0 {
		compStart = binary.LittleEndian.Uint32(dirBuf[(firstChunk-1)*4 : firstChunk*4])
	}
	compEnd := binary.LittleEndian.Uint32(dirBuf[lastChunk*4 : (lastChunk+1)*4])
	if uint64(dirBytes)+uint64(compEnd) > storedLen || compEnd < compStart {
		return nil, ErrCorruptBlobFrame
	}

	var compSpan []byte
	if inlinePayload != nil {
		compSpan = inlinePayload[dirBytes+int(compStart) : dirBytes+int(compEnd)]
	} else {
		dataBase := payloadOff + int64(dirBytes)
		compSpan = make([]byte, int(compEnd-compStart))
		if n, rErr := fdPool.ReadAt(segPath, compSpan, dataBase+int64(compStart)); rErr != nil || n != len(compSpan) {
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return nil, rErr
			}
			return nil, ErrCorruptBlobFrame
		}
	}

	rawOut := make([]byte, 0, (lastChunk-firstChunk+1)*PackChunkBytes)
	for ci := firstChunk; ci <= lastChunk; ci++ {
		var cs uint32
		if ci > 0 {
			cs = binary.LittleEndian.Uint32(dirBuf[(ci-1)*4 : ci*4])
		}
		ce := binary.LittleEndian.Uint32(dirBuf[ci*4 : (ci+1)*4])
		if ce < cs || cs < compStart || ce > compEnd {
			return nil, ErrCorruptBlobFrame
		}
		relS := int(cs - compStart)
		relE := int(ce - compStart)
		var dErr error
		rawOut, dErr = codec.Decode(rawOut, compSpan[relS:relE])
		if dErr != nil {
			return nil, ErrCorruptBlobFrame
		}
	}

	chunkBaseRaw := uint64(firstChunk) * PackChunkBytes
	localStart := int(reqStart - chunkBaseRaw)
	localEnd := int(reqEnd - chunkBaseRaw)
	if localStart < 0 || localEnd > len(rawOut) || localStart > localEnd {
		return nil, ErrCorruptBlobFrame
	}
	return rawOut[localStart:localEnd], nil
}

func snapUTF8Start(b []byte) int {
	i := 0
	for i < len(b) && i < 4 && !utf8.RuneStart(b[i]) {
		i++
	}
	return i
}

func snapUTF8End(b []byte, limit int) int {
	if limit >= len(b) {
		limit = len(b)
	}
	if limit <= 0 {
		return 0
	}
	for back := 1; back <= 4 && limit-back >= 0; back++ {
		idx := limit - back
		if utf8.RuneStart(b[idx]) {
			r, size := utf8.DecodeRune(b[idx:limit])
			if r == utf8.RuneError && size == 1 && (limit-idx) < 4 {
				if b[idx] >= 0x80 {
					return idx
				}
			}
			return limit
		}
	}
	return limit
}
