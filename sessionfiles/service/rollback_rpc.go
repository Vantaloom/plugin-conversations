package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	"vantaloom.dev/sdk/go/config"
	fh "vantaloom.dev/sdk/go/filehistory"
)

func (h *FileHistory) progress(id, phase string, done, total int64) {
	h.rollback.progress.Store(id, &sf.FileRollbackReport{Phase: phase, Done: uint64(done), Total: uint64(total)})
}
func (h *FileHistory) GetFileRollbackProgress(_ context.Context, req *connect.Request[sf.GetFileRollbackProgressRequest]) (*connect.Response[sf.GetFileRollbackProgressResponse], error) {
	id := req.Msg.ConversationId
	p := &sf.FileRollbackReport{}
	if v, ok := h.rollback.progress.Load(id); ok {
		p = v.(*sf.FileRollbackReport).CloneVT()
	}
	if p.Phase == "ledger" || p.Phase == "inspect" || p.Phase == "apply" || p.Phase == "undo" {
		return connect.NewResponse(&sf.GetFileRollbackProgressResponse{Report: p}), nil
	}
	if l, e := h.ledger(id); e == nil {
		if j, err := l.Journal(); err != nil {
			return nil, storeErr(err)
		} else if j != nil {
			p.OperationId = j.Operation
			if p.Phase == "" || p.Phase == "done" {
				p.Phase = j.State
			}
		}
	}
	return connect.NewResponse(&sf.GetFileRollbackProgressResponse{Report: p}), nil
}
func (h *FileHistory) preferencesPath() string {
	return filepath.Join(h.sessions.root, "rollback-preferences.json")
}
func (h *FileHistory) preferences() (map[string]string, error) {
	m := map[string]string{}
	b, e := os.ReadFile(h.preferencesPath())
	if os.IsNotExist(e) {
		return m, nil
	}
	if e != nil {
		return nil, e
	}
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, errors.New("invalid rollback preferences")
	}
	return m, nil
}
func (h *FileHistory) compute(ctx context.Context, op *sf.FileRollbackOperation) (*fh.Ledger, fh.RollbackPlan, *sf.FileRollbackReport, error) {
	var empty fh.RollbackPlan
	id := op.GetConversationId()
	if validConversationID(id) != nil || len(op.DroppedRoundIds) == 0 {
		return nil, empty, nil, errors.New("conversation and round ids required")
	}
	var busy bool
	h.rollback.runs.Range(func(_, v any) bool { busy = v.(*runCapture).conv == id; return !busy })
	h.mu.Lock()
	for _, snap := range h.snapshots {
		if snap.convID == id && time.Since(snap.started) < commandSnapshotTTL {
			busy = true
			break
		}
	}
	h.mu.Unlock()
	if busy {
		return nil, empty, nil, errors.New("本次会话的文件变更仍在记录中")
	}
	l, e := h.ledger(id)
	if e != nil {
		return nil, empty, nil, e
	}
	roots, e := h.runtimeRoots(id, op.Roots, op.Remote)
	if e != nil {
		return nil, empty, nil, e
	}
	task := h.taskFile(id)
	if !op.Remote {
		roots = append(roots, filepath.Dir(task))
	}
	rules, e := fh.LoadRules(h.rulesPath)
	if e != nil {
		return nil, empty, nil, e
	}
	filter, e := fh.NewFilter(rules)
	if e != nil {
		return nil, empty, nil, e
	}
	prefs, e := h.preferences()
	if e != nil {
		return nil, empty, nil, e
	}
	if !op.Remote {
		go h.scorePending(2500 * time.Millisecond)
	}
	var policy scoreBudget
	scores := h.cachedScores()
	if !op.Remote && len(scores) > 0 {
		policy = h.scoreConfig()
	}
	p, e := l.PlanRollback(ctx, fh.RollbackOptions{Roots: roots, Rounds: op.DroppedRoundIds, Preferences: prefs, Filter: filter,
		Progress: func(phase string, d, n int64) { h.progress(id, phase, d, n) }})
	if e != nil {
		return nil, empty, nil, e
	}
	out := &sf.FileRollbackReport{PlanDigest: p.Digest, Excluded: uint32(p.Excluded), OperationId: op.OperationId, Phase: "ready"}
	for i := range p.Paths {
		v := &p.Paths[i]
		if v.Root == filepath.Dir(task) && v.Path != task {
			v.Blocked = true
			v.Selected = false
			v.Reason = "outside_scope"
		}
		// A shared memory/skill/rule can have many owners. Require explicit
		// consent even if a persistent include rule matches it.
		data := filepath.Dir(h.sessions.root)
		if !v.Blocked && (insideDir(v.Path, filepath.Join(data, "agent-memory")) || insideDir(v.Path, filepath.Join(data, "agent-rules")) || insideDir(v.Path, filepath.Join(data, "agent-skills"))) {
			v.Selected = false
			v.Reason = "shared"
		}
		if v.Decision.Source == "heuristic" {
			c := candidate(fh.MutationChange{Path: v.Path, Before: v.Target, After: v.Expected})
			if s, ok := scores[v.Key]; ok && c != nil && policy.Channel != "" && s.Channel == policy.Channel && s.Feature == c.Id {
				v.Decision = s.Value
				if !v.Blocked && !v.Conflict && v.Preference == "" && s.Value.Confidence != nil && *s.Value.Confidence >= policy.Confidence {
					if s.Value.Score < .3 {
						v.Reason = "suggest_ignore"
					} else if s.Value.Score >= .7 {
						v.Reason = "suggest_keep"
					}
				}
			}
		}
		if v.Selected {
			out.Affected++
		}
		out.Items = append(out.Items, &sf.FileRollbackItem{Path: v.Path, Root: v.Root, Key: v.Key, Action: v.Action, Reason: v.Reason, Score: v.Decision.Score, Confidence: v.Decision.Confidence, Source: v.Decision.Source, Selected: v.Selected, Blocked: v.Blocked, Conflict: v.Conflict, Directory: v.Target.IsDir || v.Expected.IsDir, Preference: v.Preference})
	}
	out.Total = uint64(len(out.Items))
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(l.Path()), "scope-summary.json")); err == nil {
		var m struct {
			Incomplete bool
			Excluded   uint32
		}
		if json.Unmarshal(b, &m) == nil {
			out.Excluded += m.Excluded
			if m.Incomplete {
				out.Warnings = append(out.Warnings, "扫描达到上限，部分内容不可恢复")
			}
		}
	}
	if len(out.Items) == 0 {
		out.Warnings = append(out.Warnings, "未找到可归属的文件变更，旧轮次可能缺少快照")
	}
	return l, p, out, nil
}
func (h *FileHistory) PlanFileRollback(ctx context.Context, req *connect.Request[sf.PlanFileRollbackRequest]) (*connect.Response[sf.PlanFileRollbackResponse], error) {
	op := req.Msg.Operation
	h.rollback.lock.Lock()
	defer h.rollback.lock.Unlock()
	_, p, r, e := h.compute(ctx, op)
	if e != nil {
		return nil, storeErr(e)
	}
	if len(op.Choices) > 0 {
		if op.PlanDigest != p.Digest {
			return nil, invalidArg(errors.New("预览已失效"))
		}
		valid := map[string]bool{}
		for _, it := range p.Paths {
			valid[it.Key] = !it.Blocked
		}
		prefs, err := h.preferences()
		if err != nil {
			return nil, storeErr(err)
		}
		for _, v := range op.Choices {
			if !valid[v.Key] {
				return nil, invalidArg(errors.New("invalid path selection"))
			}
			switch v.Preference {
			case "keep", "ignore":
				prefs[v.Key] = v.Preference
			case "auto":
				delete(prefs, v.Key)
			default:
				return nil, invalidArg(errors.New("unknown preference"))
			}
		}
		b, _ := json.Marshal(prefs)
		if e = config.WriteFileAtomic(h.preferencesPath(), b, 0600); e != nil {
			return nil, storeErr(e)
		}
		_, _, r, e = h.compute(ctx, op)
		if e != nil {
			return nil, storeErr(e)
		}
	}
	h.progress(op.ConversationId, "ready", int64(len(r.Items)), int64(len(r.Items)))
	return connect.NewResponse(&sf.PlanFileRollbackResponse{Report: r}), nil
}
func (h *FileHistory) ApplyFileRollback(ctx context.Context, req *connect.Request[sf.ApplyFileRollbackRequest]) (*connect.Response[sf.ApplyFileRollbackResponse], error) {
	op := req.Msg.Operation
	if op.GetOperationId() == "" {
		return nil, invalidArg(errors.New("missing transaction"))
	}
	h.rollback.lock.Lock()
	defer h.rollback.lock.Unlock()
	defer h.progress(op.ConversationId, "done", 1, 1)
	if l, e := h.ledger(op.ConversationId); e == nil {
		if j, e := l.Journal(); e != nil {
			return nil, storeErr(e)
		} else if j != nil && j.Operation == op.OperationId && j.State == "committed" && j.Digest == op.PlanDigest {
			return connect.NewResponse(&sf.ApplyFileRollbackResponse{Report: &sf.FileRollbackReport{OperationId: j.Operation, Phase: j.State, Affected: uint32(len(j.Changes))}}), nil
		}
	}
	l, p, r, e := h.compute(ctx, op)
	if e != nil {
		return nil, storeErr(e)
	}
	if op.PlanDigest != p.Digest {
		return nil, connect.NewError(connect.CodeAborted, errors.New("磁盘或范围已变化，请刷新预览"))
	}
	choices := map[string]fh.Selection{}
	for _, ch := range op.Choices {
		choices[ch.Key] = fh.Selection{Include: ch.Include, Overwrite: ch.Overwrite}
	}
	rows, e := p.Chosen(choices)
	if e != nil {
		return nil, storeErr(e)
	}
	r.Items = nil
	r.Affected = uint32(len(rows))
	if !op.CheckOnly {
		if e = l.ApplyRollback(ctx, p, choices, op.OperationId, func(d, n int64) { h.progress(op.ConversationId, "apply", d, n) }); e != nil {
			return nil, storeErr(e)
		}
		r.Phase = "committed"
		h.progress(op.ConversationId, "done", int64(len(rows)), int64(len(rows)))
	}
	return connect.NewResponse(&sf.ApplyFileRollbackResponse{Report: r}), nil
}
func (h *FileHistory) UndoFileRollback(ctx context.Context, req *connect.Request[sf.UndoFileRollbackRequest]) (*connect.Response[sf.UndoFileRollbackResponse], error) {
	op := req.Msg.Operation
	if op.GetOperationId() == "" {
		return nil, invalidArg(errors.New("missing transaction"))
	}
	h.rollback.lock.Lock()
	defer h.rollback.lock.Unlock()
	l, e := h.ledger(op.ConversationId)
	if e != nil {
		return nil, storeErr(e)
	}
	if e = l.UndoRollback(ctx, op.OperationId, op.CheckOnly, func(i, n int64) { h.progress(op.ConversationId, "undo", i, n) }); e != nil {
		return nil, storeErr(e)
	}
	h.progress(op.ConversationId, "done", 1, 1)
	return connect.NewResponse(&sf.UndoFileRollbackResponse{Report: &sf.FileRollbackReport{OperationId: op.OperationId, Phase: "undone"}}), nil
}
