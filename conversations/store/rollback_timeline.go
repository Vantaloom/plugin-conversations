package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"google.golang.org/protobuf/proto"
	"io"
	"os"
	"path/filepath"
	"time"
	common "vantaloom.dev/proto/gen/vantaloom/common/v1"
	cv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/config"
)

// The saved event segments include references to immutable pack records.
// Attachment and artifact contents stay in their packs. Only affected event
// segments are copied. A fresh operation id never overwrites the old slot.
type timelineUndo struct {
	ID, Before, After string
	Original          map[uint16]string
	Prefix            string
	NextArtifacts     string
	First             uint16
	Cut               uint64
	Files             map[uint16]string
	Artifacts         []*cv.ConversationArtifactItem
}

func artifactBackupPath(dir, round, id string) string {
	return filepath.Join(dir, "rollback-artifacts", fmt.Sprintf("%x.pb", sha256.Sum256([]byte(round+"\x00"+id))))
}
func saveArtifactPreimage(dir, round string, old *cv.ConversationArtifactItem) error {
	path := artifactBackupPath(dir, round, old.Id)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	b, err := proto.Marshal(old)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, b, 0600)
}
func selectArtifacts(dir string, current []*cv.ConversationArtifactItem, dropped map[string]bool) ([]*cv.ConversationArtifactItem, error) {
	var out []*cv.ConversationArtifactItem
	for _, art := range current {
		v := art
		for i := 0; dropped[v.RoundId]; i++ {
			if i > len(dropped) {
				return nil, errors.New("artifact history cycle")
			}
			raw, err := os.ReadFile(artifactBackupPath(dir, v.RoundId, v.Id))
			if os.IsNotExist(err) {
				if v.Version > 1 {
					return nil, fmt.Errorf("交付物 %s 缺少历史版本，无法安全恢复", v.Name)
				}
				v = nil
				break
			}
			if err != nil {
				return nil, err
			}
			old := &cv.ConversationArtifactItem{}
			if err = proto.Unmarshal(raw, old); err != nil || old.Id != v.Id {
				return nil, errors.New("invalid artifact history")
			}
			v = old
		}
		if v != nil {
			out = append(out, v)
		}
	}
	return out, nil
}
func eventSHA(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func timelineDigest(ce *convEntry) (string, error) {
	segs, err := discoverEventSegments(ce.dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, seg := range segs {
		digest, err := eventSHA(eventSegmentPath(ce.dir, seg))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d:%s;", seg, digest)
	}
	ce.mu.RLock()
	arts := cloneArtifactSlice(ce.arts)
	for _, a := range arts {
		a.BlobRef = FromDiskBlobRef(ToDiskBlobRef(a.GetBlobRef()))
	}
	if len(arts) == 0 {
		arts = nil
	}
	err = json.NewEncoder(h).Encode(arts)
	ce.mu.RUnlock()
	return fmt.Sprintf("%x", h.Sum(nil)), err
}
func (j *timelineUndo) dir(ce *convEntry) string {
	return filepath.Join(ce.dir, fmt.Sprintf("rollback-%x", sha256.Sum256([]byte(j.ID))))
}
func (j *timelineUndo) persist(ce *convEntry, file string) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(ce.dir, file), b, 0600)
}
func readUndo(ce *convEntry) (*timelineUndo, error) {
	for _, name := range []string{"rollback-pending.json", "rollback-undo.json"} {
		b, err := os.ReadFile(filepath.Join(ce.dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var j timelineUndo
		if err = json.Unmarshal(b, &j); err != nil {
			return nil, err
		}
		return &j, nil
	}
	return nil, nil
}

// Interrupted transactions may have removed some tail segments. Only a
// subset of the exact original segment hashes, or the validated cut prefix,
// can be recovered. Unrelated writes must never be overwritten.
func (j *timelineUndo) recoverable(ce *convEntry) bool {
	if len(j.Original) == 0 || j.Prefix == "" {
		return false
	}
	segs, e := discoverEventSegments(ce.dir)
	if e != nil {
		return false
	}
	current := map[uint16]bool{}
	for _, seg := range segs {
		current[seg] = true
		got, e := eventSHA(eventSegmentPath(ce.dir, seg))
		if e != nil || (j.Original[seg] != got && !(seg == j.First && got == j.Prefix)) {
			return false
		}
	}
	for seg := range j.Original {
		if seg <= j.First && !current[seg] {
			return false
		}
	}
	ce.mu.RLock()
	hash := artifactDigest(ce.arts)
	ce.mu.RUnlock()
	return hash == j.NextArtifacts || hash == artifactDigest(j.Artifacts)
}
func artifactDigest(list []*cv.ConversationArtifactItem) string {
	arts := cloneArtifactSlice(list)
	for _, a := range arts {
		a.BlobRef = FromDiskBlobRef(ToDiskBlobRef(a.GetBlobRef()))
	}
	if len(arts) == 0 {
		arts = nil
	}
	b, _ := json.Marshal(arts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (j *timelineUndo) restore(ce *convEntry) error {
	for seg, want := range j.Files {
		got, e := eventSHA(eventSegmentPath(j.dir(ce), seg))
		if e != nil || want != got {
			return errors.New("corrupt timeline backup")
		}
	}
	for seg := range j.Files {
		b, e := os.ReadFile(eventSegmentPath(j.dir(ce), seg))
		if e != nil {
			return e
		}
		if e = config.WriteFileAtomic(eventSegmentPath(ce.dir, seg), b, 0600); e != nil {
			return e
		}
	}
	ce.mu.Lock()
	ce.arts = cloneArtifactSlice(j.Artifacts)
	ce.mu.Unlock()
	return nil
}
func (e *Engine) refreshTimeline(ce *convEntry) error {
	rebuilt, err := RebuildIndexFromJSONL(ce.dir, e.fdPool)
	if err != nil {
		return err
	}
	ce.idx = rebuilt
	ce.dirtyIndex = false
	clear(ce.liveEvents)
	clear(ce.liveBaseline)
	ce.mu.Lock()
	ce.header.RoundCount = uint32(rebuilt.Rounds.Len())
	ce.header.EventCount = rebuilt.EventCount
	ce.header.TotalVolume = rebuilt.TotalVol
	ce.header.Revision++
	ce.header.UpdatedAtUnixMs = time.Now().UnixMilli()
	ce.mu.Unlock()
	if err = writeManifestLocked(ce, true); err != nil {
		return err
	}
	ce.dirtyManifest = false
	return nil
}
func (e *Engine) RollbackTimeline(q *cv.TruncateAfterRoundRequest) (*cv.TruncateAfterRoundResponse, error) {
	ce := e.lookupEntry(q.ConversationId)
	if ce == nil {
		return nil, ErrConversationNotFound
	}
	ce.writeMu.Lock()
	defer ce.writeMu.Unlock()
	idx, err := e.ensureIndexLocked(ce)
	if err != nil {
		return nil, err
	}
	e.flushLiveEventsLocked(ce, idx)
	if ce.eventFile != nil {
		if err = ce.eventFile.Sync(); err != nil {
			return nil, err
		}
	}
	ce.mu.RLock()
	out := &cv.TruncateAfterRoundResponse{Conversation: cloneConvItem(ce.header)}
	arts := cloneArtifactSlice(ce.arts)
	ce.mu.RUnlock()
	if out.Conversation.Running {
		return nil, errors.New("conversation is running")
	}
	digest, err := timelineDigest(ce)
	if err != nil {
		return nil, err
	}
	out.TimelineDigest = digest
	saved, err := readUndo(ce)
	if err != nil {
		return nil, err
	}
	if saved != nil {
		out.OperationId = saved.ID
		out.CanRestore = digest == saved.After && saved.After != ""
		if saved.After == "" {
			out.CanRestore = saved.recoverable(ce)
			out.Warnings = append(out.Warnings, "未完成的上下文回退需要恢复")
		}
	}
	if q.Action == "status" {
		return out, nil
	}
	if q.ExpectedDigest != "" && q.ExpectedDigest != digest {
		return nil, errors.New("conversation changed since preview")
	}
	if q.Action == "restore" {
		if saved == nil || q.OperationId == "" || q.OperationId != saved.ID || !out.CanRestore {
			return nil, errors.New("conversation changed or undo unavailable")
		}
	} else if q.Action != "preview" && q.Action != "checkpoint" {
		return nil, errors.New("unknown timeline action")
	}
	if q.Action != "restore" {
		i, ok := idx.RoundByID[q.RoundId]
		if !ok {
			return nil, ErrRoundNotFound
		}
		if !q.Inclusive {
			i++
		}
		if int(i) >= idx.Rounds.Len() {
			return nil, ErrRoundNotFound
		}
		slot := idx.Rounds.Get(i)
		dropped := map[string]bool{}
		for key, index := range idx.RoundByID {
			if index >= i {
				dropped[key] = true
			}
		}
		for n := int(i); n < idx.Rounds.Len(); n++ {
			s := idx.Rounds.Get(uint32(n))
			out.DroppedEvents += 1 + uint64(s.MidCount)
			if s.FinalLen > 0 {
				out.DroppedEvents++
			}
		}
		for _, a := range arts {
			if dropped[a.RoundId] {
				out.Warnings = append(out.Warnings, "交付物版本 · "+a.Name)
			}
		}
		if q.Action == "preview" {
			return out, nil
		}
		if saved != nil && saved.After == "" {
			return nil, errors.New("pending timeline recovery")
		}
		if q.OperationId == "" || q.ExpectedDigest == "" {
			return nil, errors.New("confirmation required")
		}
		next := arts
		if q.Smart {
			next, err = selectArtifacts(ce.dir, arts, dropped)
			if err != nil {
				return nil, err
			}
		}
		j := &timelineUndo{ID: q.OperationId, Before: digest, First: slot.LeadSeg, Cut: slot.LeadOffset, Files: map[uint16]string{}, Artifacts: arts}
		j.Original = map[uint16]string{}
		j.NextArtifacts = artifactDigest(next)
		segs, err := discoverEventSegments(ce.dir)
		if err != nil {
			return nil, err
		}
		for _, seg := range segs {
			if seg < j.First {
				j.Original[seg], err = eventSHA(eventSegmentPath(ce.dir, seg))
				if err != nil {
					return nil, err
				}
			}
		}
		for n := int(j.First); n <= int(idx.LastSeg); n++ {
			seg := uint16(n)
			b, e := os.ReadFile(eventSegmentPath(ce.dir, seg))
			if e != nil {
				return nil, e
			}
			if e = config.WriteFileAtomic(eventSegmentPath(j.dir(ce), seg), b, 0600); e != nil {
				return nil, e
			}
			j.Files[seg] = fmt.Sprintf("%x", sha256.Sum256(b))
			j.Original[seg] = j.Files[seg]
			if seg == j.First {
				if j.Cut > uint64(len(b)) {
					return nil, errors.New("invalid cut offset")
				}
				j.Prefix = fmt.Sprintf("%x", sha256.Sum256(b[:j.Cut]))
			}
		}
		if err = j.persist(ce, "rollback-pending.json"); err != nil {
			return nil, err
		}
		e.closeTimeline(ce)
		err = os.Truncate(eventSegmentPath(ce.dir, j.First), int64(j.Cut))
		for n := int(j.First) + 1; n <= int(idx.LastSeg) && err == nil; n++ {
			err = os.Remove(eventSegmentPath(ce.dir, uint16(n)))
		}
		if err == nil {
			ce.mu.Lock()
			ce.arts = next
			ce.mu.Unlock()
			err = e.refreshTimeline(ce)
		}
		if err == nil {
			j.After, err = timelineDigest(ce)
		}
		if err == nil {
			err = j.persist(ce, "rollback-undo.json")
		}
		if err != nil {
			e.closeTimeline(ce)
			if er := j.restore(ce); er != nil {
				return nil, errors.Join(err, er)
			}
			if er := e.refreshTimeline(ce); er != nil {
				return nil, errors.Join(err, er)
			}
			return nil, errors.Join(err, os.Remove(filepath.Join(ce.dir, "rollback-pending.json")))
		}
		if err = os.Remove(filepath.Join(ce.dir, "rollback-pending.json")); err != nil {
			return nil, err
		}
		if saved != nil && saved.ID != j.ID {
			saved.discard(ce)
		}
		out.TimelineDigest = j.After
		out.OperationId = q.OperationId
		out.CanRestore = true
	} else {
		// Keep a recovery marker until the rebuilt index and manifest are durable.
		saved.After = ""
		if err = saved.persist(ce, "rollback-pending.json"); err != nil {
			return nil, err
		}
		e.closeTimeline(ce)
		if err = saved.restore(ce); err != nil {
			return nil, err
		}
		if err = e.refreshTimeline(ce); err != nil {
			return nil, err
		}
		if err = os.Remove(filepath.Join(ce.dir, "rollback-undo.json")); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err = os.Remove(filepath.Join(ce.dir, "rollback-pending.json")); err != nil {
			return nil, err
		}
		saved.discard(ce)
		out.CanRestore = false
		out.TimelineDigest = saved.Before
	}
	ce.mu.RLock()
	out.Conversation = cloneConvItem(ce.header)
	ce.mu.RUnlock()
	e.broadcastConvUpsert(common.DeltaOp_DELTA_OP_UPSERT, out.Conversation)
	return out, nil
}
func (e *Engine) closeTimeline(ce *convEntry) {
	if ce.eventFile != nil {
		ce.eventFile.Close()
		ce.eventFile = nil
	}
	e.fdPool.InvalidatePrefix(ce.dir)
}
func (j *timelineUndo) discard(ce *convEntry) {
	for seg := range j.Files {
		_ = os.Remove(eventSegmentPath(j.dir(ce), seg))
	}
	_ = os.Remove(j.dir(ce))
}
