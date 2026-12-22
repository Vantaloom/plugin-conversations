package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
)

const (
	ToolTaskMode   = "vantaloom_task_mode"
	ToolTaskPlan   = "vantaloom_task_plan"
	ToolTaskShould = "vantaloom_task_should"
)

type HarnessCapability struct {
	harnessv1connect.UnimplementedHarnessCapabilityServiceHandler
	s *Service
}

func (s *Service) Capability() *HarnessCapability { return &HarnessCapability{s: s} }

type toolDef struct {
	name, title, description, schema string
}

var taskModeTools = []toolDef{
	{
		name:  ToolTaskMode,
		title: "Task Mode Control",
		description: "Enter, exit, or inspect Vantaloom Task Mode (lightweight 2-part plan + user-perspective `should` verification table + " +
			"automatic continuation reflection). Call `action: \"enter\"` when the user asks you to enter task/goal mode, or `action: \"exit\"` " +
			"when explicitly asked to leave task mode.",
		schema: `{"type":"object","properties":{"action":{"type":"string","enum":["enter","exit","status"],"description":"enter, exit, or status"},"objective":{"type":"string","description":"Concise one-line overall goal when entering"},"reason":{"type":"string","description":"Why entering or exiting"}},"required":["action"]}`,
	},
	{
		name:  ToolTaskPlan,
		title: "Record Lightweight Two-Part Task Plan",
		description: "Record or update the conversation's lightweight Task Mode plan (automatically activates Task Mode if inactive and renders " +
			"a Plan Card in the conversation + side Plan tab). Keep the plan concise — NO long step-by-step essays, because plans change faster than execution: " +
			"(1) `framework`: the final goal's overall architecture, language/tech stack, or top-level workflow structure; " +
			"(2) `decisions_and_notes`: joint decisions made with the user (e.g. whether to ask the user vs decide optimal trade-offs on ambiguity), user constraints, and reminders.",
		schema: `{"type":"object","properties":{"objective":{"type":"string","description":"Short 1-line summary title of the final goal"},"framework":{"type":"string","description":"Part 1: Overall architecture, tech stack, or high-level workflow structure (concise Markdown, <= 4000 chars)"},"decisions_and_notes":{"type":"string","description":"Part 2: Joint decisions with the user, user requirements, constraints, and reminders (concise Markdown, <= 4000 chars)"}}}`,
	},
	{
		name:  ToolTaskShould,
		title: "Manage Task Mode Should Verification Table",
		description: "Manage the hierarchical `should` verification table in Vantaloom Task Mode. Write every `statement` from the USER's perspective " +
			"as a concrete verifiable outcome (e.g. '点击计划卡片应该打开侧边计划标签页' or 'Switching effort while idle should show pending state'). " +
			"Actions:\n" +
			"- `add`: Add one (`statement`, `origin`, `origin_note`, optional `parent_id`, `status`) or multiple (`items: [...]`) should targets. `origin` MUST be `\"user\"` (explicit user requirement) or `\"agent\"` (derived/split by you).\n" +
			"- `update`: Modify `statement`, `parent_id`, or `status` (`\"pending\"` | `\"in_progress\"`) of an existing should `id`.\n" +
			"- `finish`: Mark should `id` finished after verifying it. REQUIRES non-empty `evidence` stating HOW you verified it (and all child should items must be finished first). Finished items are automatically archived and omitted from future tool responses to prevent context bloat.\n" +
			"- `remove`: Delete an obsolete unarchived should `id` (and any children).\n" +
			"- `list`: List current unfinished, unarchived should items.",
		schema: `{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["add","update","finish","remove","list"]},` +
			`"id":{"type":"string","description":"Should ID (e.g. S1) for update / finish / remove"},` +
			`"parent_id":{"type":"string","description":"Optional parent Should ID (e.g. S1) for nested hierarchy"},` +
			`"statement":{"type":"string","description":"User-perspective verifiable target ('xxx 应该 xxx' / 'xxx should xxx')"},` +
			`"origin":{"type":"string","enum":["user","agent"],"description":"Required on add: 'user' (explicit user requirement) or 'agent' (split by agent)"},` +
			`"origin_note":{"type":"string","description":"Short note explaining the source requirement or why this sub-target was split"},` +
			`"status":{"type":"string","enum":["pending","in_progress"],"description":"Status for add or update (use action='finish' with evidence to complete)"},` +
			`"evidence":{"type":"string","description":"Required on finish: one clear sentence stating how this target was verified"},` +
			`"items":{"type":"array","description":"Optional batch list for action='add'","items":{"type":"object","properties":{"parent_id":{"type":"string"},"statement":{"type":"string"},"origin":{"type":"string","enum":["user","agent"]},"origin_note":{"type":"string"},"status":{"type":"string","enum":["pending","in_progress"]}},"required":["statement","origin"]}}` +
			`},"required":["action"]}`,
	},
}

func (h *HarnessCapability) DescribeCapabilities(context.Context, *connect.Request[harnessv1.DescribeCapabilitiesRequest]) (*connect.Response[harnessv1.DescribeCapabilitiesResponse], error) {
	out := make([]*harnessv1.CapabilityToolDescriptor, 0, len(taskModeTools))
	for _, t := range taskModeTools {
		out = append(out, &harnessv1.CapabilityToolDescriptor{
			Name:            t.name,
			Title:           t.title,
			Description:     t.description,
			InputSchemaJson: t.schema,
			RiskLevel:       harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY,
			ReadOnly:        true,
			ParallelSafe:    false,
			OwnerPluginId:   pluginID,
			CrossAgent:      true,
			AlwaysLoad:      true,
		})
	}
	return connect.NewResponse(&harnessv1.DescribeCapabilitiesResponse{
		PluginId:      pluginID,
		PluginVersion: "3.0.0",
		Tools:         out,
	}), nil
}

func (h *HarnessCapability) InvokeCapabilityTool(ctx context.Context, req *connect.Request[harnessv1.InvokeCapabilityToolRequest]) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	msg := req.Msg
	raw := strings.TrimSpace(msg.GetArgumentsJson())
	if raw == "" {
		raw = "{}"
	}
	text, err := h.s.invokeTool(ctx, strings.TrimSpace(msg.GetConversationId()), strings.TrimSpace(msg.GetRoundId()), msg.GetToolName(), []byte(raw))
	if err != nil {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: err.Error(), IsError: true}), nil
	}
	return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: text}), nil
}

func (s *Service) invokeTool(ctx context.Context, convID, roundID, toolName string, raw []byte) (string, error) {
	if convID == "" {
		return "", errors.New("task mode tools require an active conversation")
	}
	switch toolName {
	case ToolTaskMode:
		return s.toolMode(ctx, convID, roundID, raw)
	case ToolTaskPlan:
		return s.toolPlan(ctx, convID, roundID, raw)
	case ToolTaskShould:
		return s.toolShould(ctx, convID, roundID, raw)
	default:
		return "", connect.NewError(connect.CodeNotFound, fmt.Errorf("unknown tool %q", toolName))
	}
}

func (s *Service) activateRecordLocked(rec *taskRecord, objective string) {
	nowMs := s.now().UnixMilli()
	if rec.Status != StatusActive {
		rec.Status = StatusActive
		rec.AutoContinue = true
		if rec.StartedAtUnixMs == 0 {
			rec.StartedAtUnixMs = nowMs
		}
		rec.ConsecutiveNoProgress = 0
		rec.ConsecutiveErrors = 0
		rec.LastHaltReason = ""
	}
	if obj := strings.TrimSpace(objective); obj != "" {
		if clamped, err := clampTextRunes(obj, MaxObjectiveRunes); err == nil {
			rec.Objective = clamped
		}
	}
}

func (s *Service) toolMode(ctx context.Context, convID, roundID string, raw []byte) (string, error) {
	var args struct {
		Action    string `json:"action"`
		Objective string `json:"objective"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	var snap *taskRecord
	s.mu.Lock()
	switch action {
	case "enter":
		rec := s.getOrCreateLocked(convID)
		s.activateRecordLocked(rec, args.Objective)
		if err := s.saveRecordLocked(rec); err != nil {
			s.mu.Unlock()
			return "", err
		}
		snap = rec.clone()
	case "exit":
		rec := s.getOrCreateLocked(convID)
		rec.Status = StatusInactive
		if r := strings.TrimSpace(args.Reason); r != "" {
			rec.LastHaltReason = r
		}
		if err := s.saveRecordLocked(rec); err != nil {
			s.mu.Unlock()
			return "", err
		}
		snap = rec.clone()
	case "status":
		if rec := s.getRecordLocked(convID); rec != nil {
			snap = rec.clone()
		} else {
			snap = newTaskRecord(convID)
		}
	default:
		s.mu.Unlock()
		return "", fmt.Errorf("unsupported action %q (use enter, exit, or status)", args.Action)
	}
	s.mu.Unlock()

	if action == "enter" || action == "exit" {
		s.upsertGoalSnapshotEvent(ctx, snap, roundID)
		s.notifyUpdated(convID)
	}
	return formatToolSummary(snap, fmt.Sprintf("task mode %s (%s)", action, snap.Status)), nil
}

func (s *Service) toolPlan(ctx context.Context, convID, roundID string, raw []byte) (string, error) {
	var args struct {
		Objective         *string `json:"objective"`
		Framework         *string `json:"framework"`
		DecisionsAndNotes *string `json:"decisions_and_notes"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	if args.Objective == nil && args.Framework == nil && args.DecisionsAndNotes == nil {
		return "", errors.New("provide at least one of objective, framework, or decisions_and_notes")
	}
	var fw, dn, obj string
	var err error
	if args.Objective != nil {
		if obj, err = clampTextRunes(*args.Objective, MaxObjectiveRunes); err != nil {
			return "", fmt.Errorf("objective: %w", err)
		}
	}
	if args.Framework != nil {
		if fw, err = clampTextRunes(*args.Framework, MaxPlanSectionRunes); err != nil {
			return "", fmt.Errorf("framework: %w", err)
		}
	}
	if args.DecisionsAndNotes != nil {
		if dn, err = clampTextRunes(*args.DecisionsAndNotes, MaxPlanSectionRunes); err != nil {
			return "", fmt.Errorf("decisions_and_notes: %w", err)
		}
	}

	s.mu.Lock()
	rec := s.getOrCreateLocked(convID)
	s.activateRecordLocked(rec, obj)
	if args.Objective != nil {
		rec.Objective = obj
	}
	if args.Framework != nil {
		rec.Plan.Framework = fw
	}
	if args.DecisionsAndNotes != nil {
		rec.Plan.DecisionsAndNotes = dn
	}
	rec.Plan.UpdatedAtUnixMs = s.now().UnixMilli()
	if err := s.saveRecordLocked(rec); err != nil {
		s.mu.Unlock()
		return "", err
	}
	snap := rec.clone()
	s.mu.Unlock()

	s.upsertPlanCardEvent(ctx, snap, roundID)
	s.upsertGoalSnapshotEvent(ctx, snap, roundID)
	s.notifyUpdated(convID)
	return formatToolSummary(snap, "updated lightweight two-part plan"), nil
}

type addShouldSpec struct {
	ParentID   string `json:"parent_id"`
	Statement  string `json:"statement"`
	Origin     string `json:"origin"`
	OriginNote string `json:"origin_note"`
	Status     string `json:"status"`
}

func normalizeOrigin(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OriginUser:
		return OriginUser, nil
	case OriginAgent:
		return OriginAgent, nil
	default:
		return "", errors.New("origin is required and must be \"user\" (explicit user requirement) or \"agent\" (split/derived verification target)")
	}
}

func normalizeActiveShouldStatus(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ShouldPending:
		return ShouldPending, nil
	case ShouldInProgress:
		return ShouldInProgress, nil
	case ShouldFinished:
		return "", errors.New("cannot mark finished via add/update: call action=\"finish\" with non-empty verification evidence")
	default:
		return "", fmt.Errorf("invalid status %q (expected pending or in_progress)", raw)
	}
}

func (s *Service) toolShould(ctx context.Context, convID, roundID string, raw []byte) (string, error) {
	var args struct {
		Action     string          `json:"action"`
		ID         string          `json:"id"`
		ParentID   *string         `json:"parent_id"`
		Statement  *string         `json:"statement"`
		Origin     string          `json:"origin"`
		OriginNote string          `json:"origin_note"`
		Status     *string         `json:"status"`
		Evidence   string          `json:"evidence"`
		Items      []addShouldSpec `json:"items"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %v", err)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "list" {
		s.mu.Lock()
		var snap *taskRecord
		if rec := s.getRecordLocked(convID); rec != nil {
			snap = rec.clone()
		} else {
			snap = newTaskRecord(convID)
		}
		s.mu.Unlock()
		return formatToolSummary(snap, "active should verification targets"), nil
	}

	nowMs := s.now().UnixMilli()
	var headline string
	var snap *taskRecord

	s.mu.Lock()
	rec := s.getOrCreateLocked(convID)
	switch action {
	case "add":
		specs := args.Items
		if len(specs) == 0 {
			stmt := ""
			if args.Statement != nil {
				stmt = *args.Statement
			}
			pid := ""
			if args.ParentID != nil {
				pid = *args.ParentID
			}
			st := ""
			if args.Status != nil {
				st = *args.Status
			}
			specs = []addShouldSpec{{
				ParentID:   pid,
				Statement:  stmt,
				Origin:     args.Origin,
				OriginNote: args.OriginNote,
				Status:     st,
			}}
		}
		s.activateRecordLocked(rec, "")
		var addedIDs []string
		// Roll back partial batch additions if any item in the batch fails validation.
		origItems := slices.Clone(rec.ShouldItems)
		origSeq := rec.NextShouldSeq
		for _, sp := range specs {
			stmt, err := clampTextRunes(sp.Statement, MaxShouldStatementLen)
			if err != nil || stmt == "" {
				rec.ShouldItems, rec.NextShouldSeq = origItems, origSeq
				s.mu.Unlock()
				if err != nil {
					return "", err
				}
				return "", errors.New("statement is required for action=\"add\"")
			}
			origin, err := normalizeOrigin(sp.Origin)
			if err != nil {
				rec.ShouldItems, rec.NextShouldSeq = origItems, origSeq
				s.mu.Unlock()
				return "", err
			}
			st, err := normalizeActiveShouldStatus(sp.Status)
			if err != nil {
				rec.ShouldItems, rec.NextShouldSeq = origItems, origSeq
				s.mu.Unlock()
				return "", err
			}
			parentID, err := rec.validateParent("", sp.ParentID)
			if err != nil {
				rec.ShouldItems, rec.NextShouldSeq = origItems, origSeq
				s.mu.Unlock()
				return "", err
			}
			note, err := clampTextRunes(sp.OriginNote, 300)
			if err != nil {
				rec.ShouldItems, rec.NextShouldSeq = origItems, origSeq
				s.mu.Unlock()
				return "", fmt.Errorf("origin_note: %w", err)
			}
			rec.NextShouldSeq++
			id := fmt.Sprintf("S%d", rec.NextShouldSeq)
			rec.ShouldItems = append(rec.ShouldItems, shouldRecord{
				ID:              id,
				ParentID:        parentID,
				Statement:       stmt,
				Origin:          origin,
				OriginNote:      note,
				Status:          st,
				CreatedAtUnixMs: nowMs,
				UpdatedAtUnixMs: nowMs,
			})
			addedIDs = append(addedIDs, id)
		}
		headline = "added should " + strings.Join(addedIDs, ", ")

	case "update":
		idx := rec.findShouldIndex(args.ID)
		if idx < 0 || rec.ShouldItems[idx].Archived {
			s.mu.Unlock()
			return "", fmt.Errorf("active should %q not found", args.ID)
		}
		it := rec.ShouldItems[idx]
		if args.Statement != nil {
			stmt, err := clampTextRunes(*args.Statement, MaxShouldStatementLen)
			if err != nil || stmt == "" {
				s.mu.Unlock()
				if err != nil {
					return "", err
				}
				return "", errors.New("statement cannot be empty")
			}
			it.Statement = stmt
		}
		if args.ParentID != nil {
			pid, err := rec.validateParent(it.ID, *args.ParentID)
			if err != nil {
				s.mu.Unlock()
				return "", err
			}
			it.ParentID = pid
		}
		if args.Status != nil {
			st, err := normalizeActiveShouldStatus(*args.Status)
			if err != nil {
				s.mu.Unlock()
				return "", err
			}
			it.Status = st
		}
		it.UpdatedAtUnixMs = nowMs
		rec.ShouldItems[idx] = it
		headline = "updated should " + it.ID

	case "finish":
		idx := rec.findShouldIndex(args.ID)
		if idx < 0 || rec.ShouldItems[idx].Archived {
			s.mu.Unlock()
			return "", fmt.Errorf("active should %q not found", args.ID)
		}
		evidence, err := clampTextRunes(args.Evidence, MaxShouldStatementLen)
		if err != nil {
			s.mu.Unlock()
			return "", fmt.Errorf("evidence: %w", err)
		}
		if evidence == "" {
			s.mu.Unlock()
			return "", errors.New("evidence is required to finish a should target (state clearly how you verified it; unverified items cannot be finished)")
		}
		targetID := rec.ShouldItems[idx].ID
		if openKids := rec.unfinishedDescendants(targetID); len(openKids) > 0 {
			s.mu.Unlock()
			return "", fmt.Errorf("cannot finish %s while child should items remain unfinished: %s", targetID, strings.Join(openKids, ", "))
		}
		rec.ShouldItems[idx].Status = ShouldFinished
		rec.ShouldItems[idx].Evidence = evidence
		rec.ShouldItems[idx].Archived = true
		rec.ShouldItems[idx].UpdatedAtUnixMs = nowMs
		rec.ShouldItems[idx].FinishedAtUnixMs = nowMs
		headline = fmt.Sprintf("finished & archived %s (hidden from future lists)", targetID)

	case "remove":
		idx := rec.findShouldIndex(args.ID)
		if idx < 0 || rec.ShouldItems[idx].Archived {
			s.mu.Unlock()
			return "", fmt.Errorf("active should %q not found", args.ID)
		}
		targetID := rec.ShouldItems[idx].ID
		// Remove the item and its unarchived descendants.
		drop := map[string]bool{targetID: true}
		changed := true
		for changed {
			changed = false
			for _, it := range rec.ShouldItems {
				if !it.Archived && it.ParentID != "" && drop[it.ParentID] && !drop[it.ID] {
					drop[it.ID] = true
					changed = true
				}
			}
		}
		kept := rec.ShouldItems[:0]
		for _, it := range rec.ShouldItems {
			if !drop[it.ID] {
				kept = append(kept, it)
			}
		}
		rec.ShouldItems = kept
		headline = "removed should " + targetID

	default:
		s.mu.Unlock()
		return "", fmt.Errorf("unsupported action %q (use add, update, finish, remove, or list)", args.Action)
	}

	if err := s.saveRecordLocked(rec); err != nil {
		s.mu.Unlock()
		return "", err
	}
	snap = rec.clone()
	s.mu.Unlock()

	s.upsertGoalSnapshotEvent(ctx, snap, roundID)
	s.notifyUpdated(convID)
	return formatToolSummary(snap, headline), nil
}

func formatToolSummary(rec *taskRecord, headline string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "OK: %s\n", headline)
	fmt.Fprintf(&b, "status: %s (auto_continue=%v)\n", rec.Status, rec.AutoContinue)
	if obj := strings.TrimSpace(rec.Objective); obj != "" {
		fmt.Fprintf(&b, "objective: %s\n", obj)
	}
	b.WriteString("active should targets (unfinished & unarchived only):\n")
	b.WriteString(rec.formatActiveShouldTree())
	return b.String()
}
