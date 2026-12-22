package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

// RecoverConversation handles fault-isolated recovery actions on a `failed` or `corrupted` conversation:
//   - `"retry_fork"`: cleans partial fork output files and re-runs the persisted `forkSpecJson` asynchronously
//   - `"salvage_minimal"`: non-destructively salvages valid JSONL lines (quarantining corrupt bytes into `.corrupt`
//     backup files without ever deleting `events-*.jsonl`) and rebuilds `rounds.idx`
//   - `"force_delete"`: safely purges the directory and evicts memory/FD entries even if files are corrupted
func (e *Engine) RecoverConversation(convID string, action string) (*conversationsv1.ConversationItem, bool, error) {
	id := strings.TrimSpace(convID)
	ce := e.lookupEntry(id)
	if ce == nil {
		return nil, false, ErrConversationNotFound
	}

	switch strings.ToLower(strings.TrimSpace(action)) {
	case "force_delete":
		e.dirMu.Lock()
		delete(e.entries, id)
		e.dirMu.Unlock()

		ce.writeMu.Lock()
		ce.mu.Lock()
		ce.deleted = true
		rev := ce.header.GetRevision() + 1
		dirToRemove := ce.dir
		ce.mu.Unlock()
		e.evictEntryResourcesLocked(ce, true)
		e.fdPool.InvalidatePrefix(dirToRemove)
		ce.writeMu.Unlock()

		if dirToRemove != "" {
			_ = os.RemoveAll(dirToRemove)
		}
		e.broadcastConvRemove(id, rev)
		return nil, true, nil

	case "retry_fork":
		ce.mu.RLock()
		rawSpec := ce.header.GetForkSpecJson()
		ce.mu.RUnlock()
		var spec persistedForkSpec
		if rawSpec == "" || json.Unmarshal([]byte(rawSpec), &spec) != nil || spec.SourceConversationID == "" {
			return nil, false, errors.New("未找到可重试的 Fork 参数记录，可选择「清理并保留最小会话」或直接删除")
		}
		spec.SimulateFailureForTest = false

		ce.writeMu.Lock()
		e.evictEntryResourcesLocked(ce, false)
		e.fdPool.InvalidatePrefix(ce.dir)
		if entries, dErr := os.ReadDir(ce.dir); dErr == nil {
			for _, ent := range entries {
				if ent.Name() != "manifest.json" {
					_ = os.RemoveAll(filepath.Join(ce.dir, ent.Name()))
				}
			}
		}
		ce.mu.Lock()
		ce.header.ForkStatus = "running"
		ce.header.ForkProgressPct = 10
		ce.header.ForkStageLabel = "retrying"
		ce.header.ForkErrorMessage = ""
		ce.header.Revision++
		snap := cloneConvItem(ce.header)
		ce.mu.Unlock()
		if err := writeManifestLocked(ce, false); err != nil {
			ce.writeMu.Unlock()
			return nil, false, err
		}
		ce.writeMu.Unlock()

		e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, snap)
		go func() {
			_ = e.runForkJob(id, spec)
		}()
		return snap, false, nil

	case "salvage_minimal":
		ce.writeMu.Lock()
		e.evictEntryResourcesLocked(ce, false)
		e.fdPool.InvalidatePrefix(ce.dir)
		_ = os.Remove(roundsIdxPath(ce.dir))

		if err := salvageBrokenJSONLSegments(ce.dir, e.fdPool); err != nil {
			ce.writeMu.Unlock()
			return nil, false, err
		}
		rebuilt, rErr := RebuildIndexFromJSONL(ce.dir, e.fdPool)
		if rErr != nil {
			// NEVER delete events-*.jsonl on rebuild error; preserve user history intact and surface the error.
			ce.writeMu.Unlock()
			return nil, false, rErr
		}

		ce.mu.Lock()
		ce.idx = rebuilt
		ce.header.RoundCount = uint32(rebuilt.Rounds.Len())
		ce.header.EventCount = rebuilt.EventCount
		ce.header.TotalVolume = rebuilt.TotalVol
		if strings.HasPrefix(ce.header.Title, "异常会话 (") {
			ce.header.Title = "已恢复会话"
		}
		ce.header.ForkStatus = ""
		ce.header.ForkProgressPct = 100
		ce.header.ForkStageLabel = ""
		ce.header.ForkErrorMessage = ""
		ce.header.Revision++
		snap := cloneConvItem(ce.header)
		ce.mu.Unlock()

		if err := WriteRoundsIdxFile(ce.dir, rebuilt, false); err != nil {
			ce.writeMu.Unlock()
			return nil, false, err
		}
		if err := writeManifestLocked(ce, true); err != nil {
			ce.writeMu.Unlock()
			return nil, false, err
		}
		ce.writeMu.Unlock()

		e.broadcastConvUpsert(commonv1.DeltaOp_DELTA_OP_PATCH, snap)
		return snap, false, nil

	default:
		return nil, false, fmt.Errorf("unknown recovery action %q", action)
	}
}

// salvageBrokenJSONLSegments scans every `events-*.jsonl` segment inside `convDir`, quarantining any torn/corrupt
// lines or trailing garbage into `<segment>.corrupt` and atomically rewriting all valid JSONL lines in place
// without ever deleting user history files.
func salvageBrokenJSONLSegments(convDir string, fdPool *FDPool) error {
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, "events-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		segPath := filepath.Join(convDir, name)
		fdPool.Invalidate(segPath)
		if err := salvageSingleJSONLSegment(segPath, fdPool); err != nil {
			return err
		}
	}
	return nil
}

func salvageSingleJSONLSegment(segPath string, fdPool *FDPool) error {
	f, err := OpenFileRetry(segPath, os.O_RDONLY, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	reader := bufio.NewReaderSize(f, 256*1024)
	var cleanBuf bytes.Buffer
	var corruptBuf bytes.Buffer
	modified := false

	for {
		line, rErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			hasNL := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				if !hasNL {
					modified = true
				}
			} else {
				var probe DiskEventRecord
				if json.Unmarshal(trimmed, &probe) == nil && probe.ID != "" {
					if !hasNL {
						modified = true
					}
					cleanBuf.Write(trimmed)
					cleanBuf.WriteByte('\n')
				} else if idx := bytes.Index(trimmed, []byte(`{"id":`)); idx > 0 {
					// Recover a valid JSON record that was appended directly onto an unterminated torn tail!
					var tailProbe DiskEventRecord
					if json.Unmarshal(trimmed[idx:], &tailProbe) == nil && tailProbe.ID != "" {
						corruptBuf.Write(trimmed[:idx])
						corruptBuf.WriteByte('\n')
						cleanBuf.Write(trimmed[idx:])
						cleanBuf.WriteByte('\n')
						modified = true
					} else {
						corruptBuf.Write(trimmed)
						corruptBuf.WriteByte('\n')
						modified = true
					}
				} else {
					corruptBuf.Write(trimmed)
					corruptBuf.WriteByte('\n')
					modified = true
				}
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			_ = f.Close()
			return rErr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}

	if !modified {
		return nil
	}

	if corruptBuf.Len() > 0 {
		quarantinePath := segPath + ".corrupt"
		var combined bytes.Buffer
		if prev, pErr := os.ReadFile(quarantinePath); pErr == nil && len(prev) > 0 {
			combined.Write(prev)
			if prev[len(prev)-1] != '\n' {
				combined.WriteByte('\n')
			}
		}
		combined.Write(corruptBuf.Bytes())
		if err := AtomicWriteFile(quarantinePath, combined.Bytes(), true); err != nil {
			return err
		}
	}

	fdPool.Invalidate(segPath)
	return AtomicWriteFile(segPath, cleanBuf.Bytes(), true)
}
