package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// discardDeletedFork removes what a fork job wrote after its conversation was deleted.
func (e *Engine) discardDeletedFork(dst *convEntry, convID string) {
	dst.mu.RLock()
	deleted := dst.deleted
	dst.mu.RUnlock()
	if !deleted {
		return
	}
	dst.writeMu.Lock()
	if err := os.RemoveAll(dst.dir); err != nil {
		log.Printf("conversations: remove the folder a deleted fork's copy recreated %s: %v", dst.dir, err)
	}
	dst.writeMu.Unlock()
	if e.sessionFolders != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := e.sessionFolders.Delete(ctx, convID, false); err != nil {
			log.Printf("conversations: remove the session folder a deleted fork's copy recreated (%s): %v", convID, err)
		}
	}
}

// packFileFromBlobID resolves the packfile filename ("blobs-NNNN.pack") from a blobId ("pNNNN:offset:...").
func packFileFromBlobID(blobID string) string {
	trimmed := strings.TrimSpace(blobID)
	if !strings.HasPrefix(trimmed, "p") {
		return ""
	}
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 1 {
		return ""
	}
	num, err := strconv.ParseUint(trimmed[1:colon], 10, 16)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("blobs-%04d.pack", num)
}

func collectRecordPacks(rec *DiskEventRecord, packs map[string]bool) {
	if rec == nil {
		return
	}
	for _, b := range []*DiskBlobRef{rec.DetailBlob, rec.RawInBlob, rec.RawOutBlob} {
		if b != nil {
			if name := packFileFromBlobID(b.BlobID); name != "" {
				packs[name] = true
			}
		}
	}
	for _, att := range rec.Attachments {
		if att.Blob != nil {
			if name := packFileFromBlobID(att.Blob.BlobID); name != "" {
				packs[name] = true
			}
		}
	}
}

// cloneSourceHistory copies packfile blobs and JSONL event segments up to optional upToRoundID (and optionally sliced
// to the trailing keepLastNRounds rounds) from src into dstDir. Fails fast with ErrRoundNotFound if upToRoundID is
// non-empty and unknown.
func (e *Engine) cloneSourceHistory(
	src *convEntry,
	dstDir string,
	upToRoundID string,
	keepLastNRounds int32,
	onProgress func(pct uint32, stage string),
) (*conversationsv1.ConversationItem, []*conversationsv1.ConversationArtifactItem, error) {
	if onProgress != nil {
		onProgress(35, "copying_blobs")
	}

	src.writeMu.Lock()
	defer src.writeMu.Unlock()

	srcIdx, err := e.ensureIndexLocked(src)
	if err != nil {
		return nil, nil, err
	}
	e.flushLiveEventsLocked(src, srcIdx)
	if src.eventFile != nil {
		_ = src.eventFile.Sync()
	}

	nRounds := srcIdx.Rounds.Len()
	endRoundIdx := nRounds - 1
	trimmedRound := strings.TrimSpace(upToRoundID)
	if trimmedRound != "" {
		rIdx, ok := srcIdx.RoundByID[trimmedRound]
		if !ok {
			return nil, nil, fmt.Errorf("%w: up_to_round_id %q", ErrRoundNotFound, trimmedRound)
		}
		endRoundIdx = int(rIdx)
	}

	src.mu.RLock()
	srcHdr := cloneConvItem(src.header)
	srcArts := cloneArtifactSlice(src.arts)
	src.mu.RUnlock()

	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return nil, nil, err
	}
	if endRoundIdx < 0 {
		return srcHdr, nil, nil
	}

	startRoundIdx := 0
	if keepLastNRounds > 0 && endRoundIdx+1 > int(keepLastNRounds) {
		startRoundIdx = endRoundIdx - int(keepLastNRounds) + 1
	}

	keepRoundIDs := make(map[string]bool, endRoundIdx-startRoundIdx+1)
	for r := startRoundIdx; r <= endRoundIdx; r++ {
		slot := srcIdx.Rounds.Get(uint32(r))
		if rid := srcIdx.StrArena.String(slot.RoundIDRef); rid != "" {
			keepRoundIDs[rid] = true
		}
	}

	keptArts := srcArts
	if startRoundIdx > 0 || trimmedRound != "" {
		keptArts = make([]*conversationsv1.ConversationArtifactItem, 0, len(srcArts))
		for _, a := range srcArts {
			rid := strings.TrimSpace(a.GetRoundId())
			if rid == "" || keepRoundIDs[rid] {
				keptArts = append(keptArts, a)
			}
		}
	}

	endSeg := srcIdx.LastSeg
	endOff := srcIdx.LastOffset
	if endRoundIdx+1 < nRounds {
		nextSlot := srcIdx.Rounds.Get(uint32(endRoundIdx + 1))
		endSeg = nextSlot.LeadSeg
		endOff = nextSlot.LeadOffset
	}

	if startRoundIdx == 0 {
		dirEntries, dErr := os.ReadDir(src.dir)
		if dErr != nil && !os.IsNotExist(dErr) {
			return nil, nil, dErr
		}
		for _, de := range dirEntries {
			if !de.IsDir() && strings.HasPrefix(de.Name(), "blobs-") && strings.HasSuffix(de.Name(), ".pack") {
				if cErr := copyFileSimple(filepath.Join(src.dir, de.Name()), filepath.Join(dstDir, de.Name())); cErr != nil && !os.IsNotExist(cErr) {
					return nil, nil, cErr
				}
			}
		}
		if onProgress != nil {
			onProgress(68, "copying_context")
		}
		for seg := uint16(0); seg <= endSeg; seg++ {
			srcSeg := eventSegmentPath(src.dir, seg)
			dstSeg := eventSegmentPath(dstDir, seg)
			if seg < endSeg {
				if cErr := copyFileSimple(srcSeg, dstSeg); cErr != nil && !os.IsNotExist(cErr) {
					return nil, nil, cErr
				}
			} else if endOff > 0 {
				if cErr := copyFilePrefix(srcSeg, dstSeg, int64(endOff)); cErr != nil && !os.IsNotExist(cErr) {
					return nil, nil, cErr
				}
			}
		}
		return srcHdr, keptArts, nil
	}

	// Tail-sliced clone (startRoundIdx > 0): stream [startSeg:startOff .. endSeg:endOff] into dst segments starting
	// at events-0000.jsonl and copy only the packfiles referenced by retained events and artifacts.
	if onProgress != nil {
		onProgress(55, "copying_context")
	}
	startSlot := srcIdx.Rounds.Get(uint32(startRoundIdx))
	startSeg := startSlot.LeadSeg
	startOff := startSlot.LeadOffset

	referencedPacks := make(map[string]bool)
	for _, a := range keptArts {
		if name := packFileFromBlobID(a.GetBlobRef().GetBlobId()); name != "" {
			referencedPacks[name] = true
		}
	}

	var dstSeg uint16
	var dstWritten int64
	var outFile *os.File
	closeOut := func() error {
		if outFile == nil {
			return nil
		}
		err := outFile.Close()
		outFile = nil
		return err
	}
	defer func() { _ = closeOut() }()

	writeLine := func(line []byte) error {
		if outFile != nil && dstWritten > 0 && dstWritten+int64(len(line)) > MaxEventSegmentBytes {
			if err := closeOut(); err != nil {
				return err
			}
			dstSeg++
			dstWritten = 0
		}
		if outFile == nil {
			f, err := os.OpenFile(eventSegmentPath(dstDir, dstSeg), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			outFile = f
		}
		n, err := outFile.Write(line)
		dstWritten += int64(n)
		return err
	}

	for seg := startSeg; seg <= endSeg; seg++ {
		segPath := eventSegmentPath(src.dir, seg)
		var sOff uint64
		if seg == startSeg {
			sOff = startOff
		}
		var eOff uint64
		if seg == endSeg {
			eOff = endOff
		} else {
			st, stErr := os.Stat(segPath)
			if stErr != nil {
				if os.IsNotExist(stErr) {
					continue
				}
				return nil, nil, stErr
			}
			eOff = uint64(st.Size())
		}
		if eOff <= sOff {
			continue
		}
		f, oErr := OpenFileRetry(segPath, os.O_RDONLY, 0)
		if oErr != nil {
			return nil, nil, oErr
		}
		if sOff > 0 {
			if _, skErr := f.Seek(int64(sOff), io.SeekStart); skErr != nil {
				_ = f.Close()
				return nil, nil, skErr
			}
		}
		br := bufio.NewReaderSize(io.LimitReader(f, int64(eOff-sOff)), 256*1024)
		for {
			line, rErr := br.ReadBytes('\n')
			if len(line) > 0 {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var rec DiskEventRecord
					if json.Unmarshal(trimmed, &rec) == nil && rec.ID != "" && (keepRoundIDs[rec.RoundID] || keepRoundIDs[rec.ID]) {
						collectRecordPacks(&rec, referencedPacks)
						if !bytes.HasSuffix(line, []byte("\n")) {
							line = append(line, '\n')
						}
						if wErr := writeLine(line); wErr != nil {
							_ = f.Close()
							return nil, nil, wErr
						}
					}
				}
			}
			if errors.Is(rErr, io.EOF) {
				break
			}
			if rErr != nil {
				_ = f.Close()
				return nil, nil, rErr
			}
		}
		_ = f.Close()
	}
	if err := closeOut(); err != nil {
		return nil, nil, err
	}

	if onProgress != nil {
		onProgress(72, "copying_blobs")
	}
	for packName := range referencedPacks {
		srcPack := filepath.Join(src.dir, packName)
		dstPack := filepath.Join(dstDir, packName)
		if cErr := copyFileSimple(srcPack, dstPack); cErr != nil && !os.IsNotExist(cErr) {
			return nil, nil, cErr
		}
	}
	return srcHdr, keptArts, nil
}

func copyFileSimple(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cErr := io.Copy(out, in)
	clErr := out.Close()
	if cErr != nil {
		return cErr
	}
	return clErr
}

func copyFilePrefix(src, dst string, limit int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cErr := io.CopyN(out, in, limit)
	if errors.Is(cErr, io.EOF) {
		cErr = nil
	}
	clErr := out.Close()
	if cErr != nil {
		return cErr
	}
	return clErr
}
