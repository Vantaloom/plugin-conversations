package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tmv1 "vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1"
)

const (
	pluginID     = "builtin.task-mode"
	UpdatedTopic = "task-mode.updated"

	StatusInactive      = "inactive"
	StatusActive        = "active"
	StatusPaused        = "paused"
	StatusBlocked       = "blocked"
	StatusBudgetLimited = "budget_limited"
	StatusComplete      = "complete"

	ShouldPending    = "pending"
	ShouldInProgress = "in_progress"
	ShouldFinished   = "finished"

	OriginUser  = "user"
	OriginAgent = "agent"

	MaxPlanSectionRunes   = 4000
	MaxObjectiveRunes     = 200
	MaxShouldStatementLen = 600
	MaxShouldDepth        = 4

	MaxConsecutiveNoProgress = 3
	MaxConsecutiveErrors     = 3
	MaxAutoContinueTurns     = 25
	MaxAccumulatedRunMs      = 12 * 60 * 60 * 1000 // 12 hours
)

type planRecord struct {
	Framework         string `json:"framework"`
	DecisionsAndNotes string `json:"decisionsAndNotes"`
	UpdatedAtUnixMs   int64  `json:"updatedAtUnixMs"`
}

type shouldRecord struct {
	ID               string `json:"id"`
	ParentID         string `json:"parentId,omitempty"`
	Statement        string `json:"statement"`
	Origin           string `json:"origin"`
	OriginNote       string `json:"originNote,omitempty"`
	Status           string `json:"status"`
	Evidence         string `json:"evidence,omitempty"`
	Archived         bool   `json:"archived,omitempty"`
	CreatedAtUnixMs  int64  `json:"createdAtUnixMs"`
	UpdatedAtUnixMs  int64  `json:"updatedAtUnixMs"`
	FinishedAtUnixMs int64  `json:"finishedAtUnixMs,omitempty"`
}

type taskRecord struct {
	ConversationID        string         `json:"conversationId"`
	Status                string         `json:"status"`
	AutoContinue          bool           `json:"autoContinue"`
	Objective             string         `json:"objective,omitempty"`
	Plan                  planRecord     `json:"plan"`
	ShouldItems           []shouldRecord `json:"shouldItems,omitempty"`
	NextShouldSeq         uint32         `json:"nextShouldSeq"`
	StartedAtUnixMs       int64          `json:"startedAtUnixMs,omitempty"`
	UpdatedAtUnixMs       int64          `json:"updatedAtUnixMs,omitempty"`
	AccumulatedRunMs      uint64         `json:"accumulatedRunMs,omitempty"`
	AutoContinueCount     uint32         `json:"autoContinueCount,omitempty"`
	ConsecutiveNoProgress uint32         `json:"consecutiveNoProgress,omitempty"`
	ConsecutiveErrors     uint32         `json:"consecutiveErrors,omitempty"`
	LastHaltReason        string         `json:"lastHaltReason,omitempty"`
	LastReflectionReason  string         `json:"lastReflectionReason,omitempty"`
	TurnStartRevision     uint64         `json:"turnStartRevision,omitempty"`
	TurnAutoContinued     bool           `json:"turnAutoContinued,omitempty"`
	Revision              uint64         `json:"revision"`
}

func newTaskRecord(convID string) *taskRecord {
	return &taskRecord{
		ConversationID: convID,
		Status:         StatusInactive,
		AutoContinue:   true,
	}
}

func (r *taskRecord) clone() *taskRecord {
	if r == nil {
		return nil
	}
	cp := *r
	cp.ShouldItems = slices.Clone(r.ShouldItems)
	return &cp
}

func (r *taskRecord) toProto() *tmv1.TaskModeState {
	if r == nil {
		return &tmv1.TaskModeState{Status: StatusInactive}
	}
	items := make([]*tmv1.TaskModeShouldItem, 0, len(r.ShouldItems))
	for _, it := range r.ShouldItems {
		items = append(items, &tmv1.TaskModeShouldItem{
			Id:               it.ID,
			ParentId:         it.ParentID,
			Statement:        it.Statement,
			Origin:           it.Origin,
			OriginNote:       it.OriginNote,
			Status:           it.Status,
			Evidence:         it.Evidence,
			Archived:         it.Archived,
			CreatedAtUnixMs:  it.CreatedAtUnixMs,
			UpdatedAtUnixMs:  it.UpdatedAtUnixMs,
			FinishedAtUnixMs: it.FinishedAtUnixMs,
		})
	}
	return &tmv1.TaskModeState{
		ConversationId: r.ConversationID,
		Status:         r.Status,
		AutoContinue:   r.AutoContinue,
		Objective:      r.Objective,
		Plan: &tmv1.TaskModePlan{
			Framework:         r.Plan.Framework,
			DecisionsAndNotes: r.Plan.DecisionsAndNotes,
			UpdatedAtUnixMs:   r.Plan.UpdatedAtUnixMs,
		},
		ShouldItems:           items,
		StartedAtUnixMs:       r.StartedAtUnixMs,
		UpdatedAtUnixMs:       r.UpdatedAtUnixMs,
		AccumulatedRunMs:      r.AccumulatedRunMs,
		AutoContinueCount:     r.AutoContinueCount,
		ConsecutiveNoProgress: r.ConsecutiveNoProgress,
		ConsecutiveErrors:     r.ConsecutiveErrors,
		LastHaltReason:        r.LastHaltReason,
		LastReflectionReason:  r.LastReflectionReason,
		Revision:              r.Revision,
	}
}

func (r *taskRecord) findShouldIndex(id string) int {
	id = strings.TrimSpace(id)
	for i := range r.ShouldItems {
		if strings.EqualFold(r.ShouldItems[i].ID, id) {
			return i
		}
	}
	return -1
}

// validateParent checks that parentID exists, creates no cycle when assigned to itemID ("" for a new item),
// and stays within MaxShouldDepth.
func (r *taskRecord) validateParent(itemID, parentID string) (string, error) {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return "", nil
	}
	pIdx := r.findShouldIndex(parentID)
	if pIdx < 0 {
		return "", fmt.Errorf("parent should %q does not exist", parentID)
	}
	canonicalParent := r.ShouldItems[pIdx].ID
	if itemID != "" && strings.EqualFold(itemID, canonicalParent) {
		return "", errors.New("a should item cannot be its own parent")
	}
	// Walk ancestors to detect cycles and measure depth.
	depth := 1
	cur := canonicalParent
	seen := map[string]bool{}
	if itemID != "" {
		seen[strings.ToUpper(itemID)] = true
	}
	for cur != "" {
		key := strings.ToUpper(cur)
		if seen[key] {
			return "", fmt.Errorf("setting parent %q on %q would create a cycle", canonicalParent, itemID)
		}
		seen[key] = true
		depth++
		if depth > MaxShouldDepth {
			return "", fmt.Errorf("should hierarchy depth exceeds maximum (%d)", MaxShouldDepth)
		}
		idx := r.findShouldIndex(cur)
		if idx < 0 {
			break
		}
		cur = r.ShouldItems[idx].ParentID
	}
	return canonicalParent, nil
}

// unfinishedChildren returns the IDs of unarchived, unfinished direct or indirect descendants of parentID.
func (r *taskRecord) unfinishedDescendants(parentID string) []string {
	childrenByParent := map[string][]shouldRecord{}
	for _, it := range r.ShouldItems {
		if it.ParentID != "" {
			childrenByParent[it.ParentID] = append(childrenByParent[it.ParentID], it)
		}
	}
	var out []string
	var walk func(pid string)
	walk = func(pid string) {
		for _, ch := range childrenByParent[pid] {
			if !ch.Archived && ch.Status != ShouldFinished {
				out = append(out, ch.ID)
			}
			walk(ch.ID)
		}
	}
	walk(parentID)
	return out
}

// counts returns (unfinishedUnarchived, finishedOrArchived).
func (r *taskRecord) counts() (unfinished int, archivedOrDone int) {
	for _, it := range r.ShouldItems {
		if it.Archived || it.Status == ShouldFinished {
			archivedOrDone++
		} else {
			unfinished++
		}
	}
	return unfinished, archivedOrDone
}

// visibleToAgent: only unfinished and unarchived items are shown to the agent (L82 §7, §13).
func visibleToAgent(it shouldRecord) bool {
	return !it.Archived && it.Status != ShouldFinished
}

// formatActiveShouldTree renders ONLY unfinished, unarchived should items in a compact indented hierarchy
// so finished/archived items never bloat the agent's context (L82 §7, §13).
func (r *taskRecord) formatActiveShouldTree() string {
	unfinished, doneCount := r.counts()
	if unfinished == 0 && doneCount == 0 {
		return "（尚未记录任何 should 验证目标——请按用户视角新增「xxx 应该 xxx / xxx should xxx」）"
	}
	if unfinished == 0 {
		return fmt.Sprintf("（当前没有未完成的 should；已完成并归档 %d 项）", doneCount)
	}
	visibleIDs := map[string]bool{}
	for _, it := range r.ShouldItems {
		if visibleToAgent(it) {
			visibleIDs[it.ID] = true
		}
	}
	var roots []shouldRecord
	children := map[string][]shouldRecord{}
	for _, it := range r.ShouldItems {
		if !visibleToAgent(it) {
			continue
		}
		// If an item's parent was archived while the child remained unfinished, hoist it to root so it is never lost.
		if it.ParentID == "" || !visibleIDs[it.ParentID] {
			roots = append(roots, it)
		} else {
			children[it.ParentID] = append(children[it.ParentID], it)
		}
	}
	var b strings.Builder
	var writeNode func(it shouldRecord, depth int)
	writeNode = func(it shouldRecord, depth int) {
		indent := strings.Repeat("  ", depth)
		mark := "[ ]"
		if it.Status == ShouldInProgress {
			mark = "[~]"
		}
		originTag := "用户要求"
		if it.Origin == OriginAgent {
			originTag = "拆解验证"
		}
		fmt.Fprintf(&b, "%s- %s %s: %s （%s）\n", indent, mark, it.ID, it.Statement, originTag)
		for _, ch := range children[it.ID] {
			writeNode(ch, depth+1)
		}
	}
	for _, root := range roots {
		writeNode(root, 0)
	}
	if doneCount > 0 {
		fmt.Fprintf(&b, "（另已完成并归档 %d 项 should，已对智能体隐藏）\n", doneCount)
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatTurnContextBlock builds the byte-deterministic <vantaloom_task_mode> block injected at turn start
// and re-injected after context compaction whenever Task Mode is active (L82 §14).
func (r *taskRecord) formatTurnContextBlock() (text, fingerprint string) {
	if r == nil || r.Status != StatusActive {
		return "", ""
	}
	var b strings.Builder
	b.WriteString("<vantaloom_task_mode>\n")
	b.WriteString("本会话正处于 Vantaloom 任务模式（持久化目标 + 轻量双段计划 + should 验证表）：\n")
	b.WriteString("- 计划只记「总体框架」与「共同的决策与注意事项」两部分（用 vantaloom_task_plan 随时更新），不写假大空长清单，把用户要求和决策记牢，其余随变化调整；\n")
	b.WriteString("- 验证目标写在 should 表（vantaloom_task_should）：一律站在用户视角写成可验证的「xxx 应该 xxx / xxx should xxx」，新增时写明是用户要求（user）还是你拆解出来的（agent）；\n")
	b.WriteString("- 完成一条 should 前必须亲自验证，调 vantaloom_task_should(action=\"finish\", id=..., evidence=\"怎么验证的\") 附上真实证据，不给证据不算完成；完成后的 should 会自动归档隐藏，保持上下文精简；\n")
	b.WriteString("- 收工前先对照未完成的 should 自检：只要还有可在职责范围内推进或验证的项，就继续推进，不要半途停下。\n")
	if obj := strings.TrimSpace(r.Objective); obj != "" {
		fmt.Fprintf(&b, "\n【总目标】%s\n", obj)
	}
	b.WriteString("\n【计划 · 总体框架】\n")
	if fw := strings.TrimSpace(r.Plan.Framework); fw != "" {
		b.WriteString(fw + "\n")
	} else {
		b.WriteString("（尚未记录，请尽快调用 vantaloom_task_plan 填写）\n")
	}
	b.WriteString("\n【计划 · 共同的决策与注意事项】\n")
	if dn := strings.TrimSpace(r.Plan.DecisionsAndNotes); dn != "" {
		b.WriteString(dn + "\n")
	} else {
		b.WriteString("（尚未记录，请尽快调用 vantaloom_task_plan 填写）\n")
	}
	b.WriteString("\n【未完成的 should 验证表】\n")
	b.WriteString(r.formatActiveShouldTree() + "\n")
	b.WriteString("</vantaloom_task_mode>")
	out := b.String()
	sum := sha256.Sum256([]byte(out))
	return out, hex.EncodeToString(sum[:12])
}

func clampTextRunes(s string, maxRunes int) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		return "", fmt.Errorf("text exceeds %d characters (%d) — keep it concise, no bloated long plans", maxRunes, utf8.RuneCountInString(s))
	}
	return s, nil
}
