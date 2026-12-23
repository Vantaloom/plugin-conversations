package service

import (
	"connectrpc.com/connect"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	ac "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	cv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	sf "vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1"
	fh "vantaloom.dev/sdk/go/filehistory"
	"vantaloom.dev/sdk/go/node"
)

type conversationPlan struct {
	request    *ac.RollbackContextRequest
	report     *sf.FileRollbackReport
	timeline   *cv.TruncateAfterRoundResponse
	nodes      []string
	operations map[string]*sf.FileRollbackOperation
	kept       []string
	dropped    []string
	created    time.Time
}

func (h *Handler) ManageRollback(ctx context.Context, req *connect.Request[ac.ManageRollbackRequest]) (*connect.Response[ac.ManageRollbackResponse], error) {
	if req.Msg.Request == nil {
		return nil, errors.New("missing request")
	}
	out, e := h.coordinateRollback(ctx, req.Msg.Request)
	if e != nil {
		return nil, e
	}
	return connect.NewResponse(&ac.ManageRollbackResponse{Result: out.Msg}), nil
}
func (h *Handler) timeline(ctx context.Context, id, round, action, txn, digest string, smart bool) (*cv.TruncateAfterRoundResponse, error) {
	r, e := h.convClient.ManageTimeline(node.WithTargetNode(ctx, node.LocalID), connect.NewRequest(&cv.ManageTimelineRequest{Request: &cv.TruncateAfterRoundRequest{
		ConversationId: id, RoundId: round, Inclusive: true, Action: action, OperationId: txn, ExpectedDigest: digest, Smart: smart,
	}}))
	if e != nil {
		return nil, e
	}
	return r.Msg.Result, nil
}
func (h *Handler) planSmart(ctx context.Context, q *ac.RollbackContextRequest) (*conversationPlan, error) {
	id := q.ConversationId
	timeline, e := h.timeline(ctx, id, q.RoundId, "preview", "", "", false)
	if e != nil {
		return nil, e
	}
	if timeline.TimelineDigest == "" {
		return nil, errors.New("请先更新会话插件")
	}
	all, e := h.listConversationRoundIDs(node.WithTargetNode(ctx, node.LocalID), id)
	if e != nil {
		return nil, e
	}
	first := slices.Index(all, q.RoundId)
	if first < 0 {
		return nil, errors.New("未找到回退轮次")
	}
	prior, e := h.readCoordinator(id, false)
	if e != nil {
		return nil, e
	}
	pending, e := h.readCoordinator(id, true)
	if e != nil {
		return nil, e
	}
	if pending != nil {
		return nil, errors.New("上次回退未完成，请先恢复")
	}
	p := &conversationPlan{request: q.CloneVT(), timeline: timeline, kept: all[:first], dropped: all[first:], report: &sf.FileRollbackReport{Phase: "ready", OperationId: fh.NewMutationID()}, operations: map[string]*sf.FileRollbackOperation{}, created: time.Now()}
	p.report.Warnings = slices.Clone(timeline.Warnings)
	p.report.Warnings = append(p.report.Warnings, "Git 分支和提交历史、外部服务操作不会自动回退")
	roots := rollbackRoots(timeline.Conversation.GetWorkspaceRoots(), timeline.Conversation.GetRemoteWorkspaces())
	for _, mount := range timeline.Conversation.GetRemoteWorkspaces() {
		if mount.ReadOnly {
			p.report.Warnings = append(p.report.Warnings, mount.NodeId+" · 只读范围已跳过")
		}
	}
	var targets []string
	for n := range roots {
		targets = append(targets, n)
	}
	sort.Strings(targets)
	rounds := slices.Clone(p.dropped)
	if prior != nil {
		rounds = append(rounds, prior.Retained...)
	}
	for _, n := range targets {
		op := &sf.FileRollbackOperation{ConversationId: id, Roots: roots[n], DroppedRoundIds: rounds, OperationId: p.report.OperationId, Remote: n != node.LocalID}
		r, e := h.previewNode(ctx, n, op)
		if e != nil {
			if n != node.LocalID {
				p.report.Warnings = append(p.report.Warnings, n+" · 无法预检，将跳过 · "+e.Error())
				continue
			}
			p.report.Warnings = append(p.report.Warnings, "本机文件预检失败，仅可回退上下文 · "+e.Error())
			continue
		}
		p.addNode(n, op, r)
	}
	p.updateDigest()
	h.scoreRemoteSuggestions(ctx, p)
	return p, nil
}
func (h *Handler) previewNode(ctx context.Context, n string, op *sf.FileRollbackOperation) (*sf.FileRollbackReport, error) {
	if h.historyClient == nil {
		return nil, errors.New("文件历史服务未连接")
	}
	h.rollbackProgress.Store(op.ConversationId, n)
	timeout := 2 * time.Minute
	if n != node.LocalID {
		timeout = 20 * time.Second
	}
	c, cancel := context.WithTimeout(node.WithTargetNode(ctx, n), timeout)
	defer cancel()
	res, e := h.historyClient.PlanFileRollback(c, connect.NewRequest(&sf.PlanFileRollbackRequest{Operation: op}))
	if e != nil {
		return nil, e
	}
	if res.Msg.GetReport().GetPlanDigest() == "" {
		return nil, errors.New("节点不支持文件回退")
	}
	return res.Msg.Report, nil
}
func (p *conversationPlan) addNode(n string, op *sf.FileRollbackOperation, r *sf.FileRollbackReport) {
	op.PlanDigest = r.PlanDigest
	op.Choices = nil
	p.operations[n] = op
	p.nodes = append(p.nodes, n)
	for _, v := range r.Items {
		v.NodeId = n
		p.report.Items = append(p.report.Items, v)
	}
	for _, w := range r.Warnings {
		p.report.Warnings = append(p.report.Warnings, n+" · "+w)
	}
	p.report.Excluded += r.Excluded
	p.report.Affected += r.Affected
}
func (p *conversationPlan) updateDigest() {
	p.report.Total = uint64(len(p.report.Items))
	var values []string
	for _, n := range p.nodes {
		values = append(values, n, p.operations[n].PlanDigest)
	}
	p.report.PlanDigest = fh.Digest([]any{p.request.ConversationId, p.request.RoundId, p.timeline.TimelineDigest, p.report.OperationId, values})
}

func pageFor(p *conversationPlan, q *ac.RollbackContextRequest) *ac.RollbackContextResponse {
	src := p.report
	report := &sf.FileRollbackReport{Phase: src.Phase, PlanDigest: src.PlanDigest, OperationId: src.OperationId, Total: src.Total, Excluded: src.Excluded, Warnings: slices.Clone(src.Warnings), Affected: src.Affected}
	query := strings.ToLower(strings.TrimSpace(q.Query))
	var filtered []*sf.FileRollbackItem
	for _, v := range src.Items {
		if query == "" || strings.Contains(strings.ToLower(v.NodeId+" "+v.Path+" "+v.Action+" "+v.Reason), query) {
			filtered = append(filtered, v)
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.NodeId != b.NodeId {
			return a.NodeId < b.NodeId
		}
		switch q.Sort {
		case "confidence":
			if a.GetConfidence() != b.GetConfidence() {
				return a.GetConfidence() < b.GetConfidence()
			}
		case "score":
			if a.Score != b.Score {
				return a.Score > b.Score
			}
		case "state":
			if a.Conflict != b.Conflict {
				return a.Conflict
			}
			if a.Selected != b.Selected {
				return a.Selected
			}
			if a.Reason != b.Reason {
				return a.Reason < b.Reason
			}
		}
		return a.Path < b.Path
	})
	start := min(len(filtered), int(q.Offset))
	report.Items = filtered[start:min(start+100, len(filtered))]
	return &ac.RollbackContextResponse{Report: report, DroppedRounds: uint32(len(p.dropped)), DroppedEvents: p.timeline.DroppedEvents, CanUndo: p.timeline.CanRestore, Matches: uint32(len(filtered))}
}
func (h *Handler) coordinateRollback(ctx context.Context, q *ac.RollbackContextRequest) (*connect.Response[ac.RollbackContextResponse], error) {
	id := strings.TrimSpace(q.ConversationId)
	if id == "" || len(id) > 200 || filepath.Base(id) != id || id == "." || id == ".." || h.convClient == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid conversation"))
	}
	if q.Action == "progress" {
		var r *sf.FileRollbackReport
		if n, ok := h.rollbackProgress.Load(id); ok && h.historyClient != nil {
			v, e := h.historyClient.GetFileRollbackProgress(node.WithTargetNode(ctx, n.(string)), connect.NewRequest(&sf.GetFileRollbackProgressRequest{ConversationId: id}))
			if e == nil {
				r = v.Msg.Report
			}
		}
		return connect.NewResponse(&ac.RollbackContextResponse{Report: r}), nil
	}
	lock := h.convMutationLock(id)
	lock.Lock()
	defer lock.Unlock()
	defer h.rollbackProgress.Delete(id)
	if h.conversationBusy(id) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errRollbackWhileRunning)
	}
	if q.Action == "undo" || q.Action == "status" || q.Action == "recover" {
		return h.restoreTransaction(ctx, q)
	}
	if q.Action == "preview" {
		p, e := h.planSmart(ctx, q)
		if e != nil {
			return nil, e
		}
		h.rollbackPlans.Range(func(key, val any) bool {
			if time.Since(val.(*conversationPlan).created) > 15*time.Minute {
				h.rollbackPlans.Delete(key)
			}
			return true
		})
		h.rollbackPlans.Store(id, p)
		return connect.NewResponse(pageFor(p, q)), nil
	}
	raw, ok := h.rollbackPlans.Load(id)
	if !ok {
		return nil, connect.NewError(connect.CodeAborted, errors.New("请重新预览"))
	}
	p := raw.(*conversationPlan)
	if p.report.PlanDigest != q.PlanDigest || p.request.RoundId != q.RoundId || time.Since(p.created) > 15*time.Minute {
		return nil, connect.NewError(connect.CodeAborted, errors.New("预览已失效"))
	}
	switch q.Action {
	case "page":
		return connect.NewResponse(pageFor(p, q)), nil
	case "preference":
		if len(q.Choices) != 1 {
			return nil, errors.New("choose one preference")
		}
		choice := q.Choices[0]
		op := p.operations[choice.NodeId]
		if op == nil {
			return nil, errors.New("unknown node")
		}
		change := op.CloneVT()
		change.Choices = q.Choices
		if _, e := h.previewNode(ctx, choice.NodeId, change); e != nil {
			return nil, e
		}
		next, e := h.planSmart(ctx, q)
		if e != nil {
			return nil, e
		}
		h.rollbackPlans.Store(id, next)
		return connect.NewResponse(pageFor(next, q)), nil
	case "context", "smart":
		if q.Action == "smart" && p.operations[node.LocalID] == nil {
			return nil, errors.New("本机文件预检未完成")
		}
		return h.applyTransaction(ctx, q, p)
	default:
		return nil, fmt.Errorf("unknown rollback action %q", q.Action)
	}
}
