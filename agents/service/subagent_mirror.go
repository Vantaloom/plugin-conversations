package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// Sub-agents that run inside an external agent process stream their own messages and tool calls as `session/update`s
// tagged `_meta.parentToolCallId` (acp.MetaParentToolCallID). Each one is mirrored into a read-only child conversation.

type subagentMirror struct {
	conversationID string
	roundID        string
	background     bool
	finished       bool

	seq       int
	replyID   string
	reply     strings.Builder
	thoughtID string
	thought   strings.Builder
	tools     map[string]*mirroredTool
	retryID   string // the retry event of the turn it is in

	// What it last reported of its context (0: nothing yet).
	contextUsed, contextWindow uint64
}

type mirroredTool struct {
	eventID     string
	toolName    string
	acpKind     string
	rawInput    string
	title       string
	startedAt   time.Time
	startedAtMs int64
	trail       *approvalTrail
	ended       bool
	mounted     bool // it has reached Vantaloom's mount (mounted_call_id.go)
}

// ensureSubagentMirror resolves or creates the read-only child conversation for `parentToolCallID` WITHOUT holding
// `s.mirrorMu` across cross-process ConnectRPC calls (`GetConversation` / `CreateConversation` / `SendMessage`, P1-05).
func (s *managedACPSession) ensureSubagentMirror(parentToolCallID string) *subagentMirror {
	for {
		s.mirrorMu.Lock()
		if m := s.mirrors[parentToolCallID]; m != nil {
			s.mirrorMu.Unlock()
			return m
		}
		if waitCh, opening := s.openingMirrors[parentToolCallID]; opening {
			s.mirrorMu.Unlock()
			<-waitCh
			continue
		}
		if s.openingMirrors == nil {
			s.openingMirrors = make(map[string]chan struct{})
		}
		readyCh := make(chan struct{})
		s.openingMirrors[parentToolCallID] = readyCh
		s.mirrorMu.Unlock()

		created, _ := s.createSubagentMirrorRPC(parentToolCallID)

		s.mirrorMu.Lock()
		delete(s.openingMirrors, parentToolCallID)
		if created != nil {
			if s.mirrors == nil {
				s.mirrors = make(map[string]*subagentMirror)
			}
			s.mirrors[parentToolCallID] = created
		}
		close(readyCh)
		s.mirrorMu.Unlock()
		return created
	}
}

func (s *managedACPSession) createSubagentMirrorRPC(parentToolCallID string) (*subagentMirror, error) {
	if s.host.convClient == nil {
		return nil, nil
	}
	s.mu.Lock()
	var parentEventID, rawInput, toolTitle, toolName string
	if ts := s.activeTurn; ts != nil {
		if tc := ts.openTools[parentToolCallID]; tc != nil {
			parentEventID, rawInput, toolTitle, toolName = tc.eventID, tc.rawInput, tc.title, tc.toolName
		}
	}
	if parentEventID == "" {
		if d, ok := s.dispatches[parentToolCallID]; ok {
			parentEventID, rawInput, toolTitle, toolName = d.eventID, d.rawInput, d.title, d.toolName
		}
	}
	s.mu.Unlock()
	if parentEventID == "" {
		return nil, nil
	}
	dispatch := parseSubagentDispatch(rawInput)
	prompt := firstNonBlank(dispatch.Prompt, dispatch.Description, toolTitle)
	title := subagentTitle(dispatch.Description, prompt)

	meta := &commonv1.CommandMeta{TargetNodeId: "local"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parentRes, err := s.host.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{
		Target:         &commonv1.NodeTarget{NodeId: "local"},
		ConversationId: s.conversationID,
	}))
	if err != nil {
		return nil, err
	}
	parent := parentRes.Msg.GetConversation()
	var model string
	if dispatch.Model == "" || strings.EqualFold(dispatch.Model, "inherit") {
		model = parent.GetActiveModelId()
	}
	var roots []string
	if dispatch.Workspace == "" || strings.EqualFold(dispatch.Workspace, "inherit") {
		roots = parent.GetWorkspaceRoots()
	}
	created, err := s.host.convClient.CreateConversation(ctx, connect.NewRequest(&conversationsv1.CreateConversationRequest{
		Meta:                 meta,
		Title:                title,
		NodeId:               parent.GetNodeId(),
		Runtime:              parent.GetRuntime(),
		RuntimeName:          parent.GetRuntimeName(),
		Preset:               parent.GetPreset(),
		ProjectId:            parent.GetProjectId(),
		ProjectTitle:         parent.GetProjectTitle(),
		ParentConversationId: s.conversationID,
		ParentEventId:        parentEventID,
		ActiveModelId:        model,
		WorkspaceRoots:       roots,
		ReadOnly:             true,
		TrackMode:            parent.GetTrackMode(),
	}))
	if err != nil {
		return nil, err
	}
	childID := created.Msg.GetConversation().GetId()
	sent, err := s.host.convClient.SendMessage(ctx, connect.NewRequest(&conversationsv1.SendMessageRequest{
		Meta:           meta,
		ConversationId: childID,
		Text:           prompt,
		Source:         "subagent",
	}))
	if err != nil {
		return nil, err
	}
	s.host.setConversationRunning(childID, true, false)
	s.host.setSubagentStatus(childID, subagentRunning)
	return &subagentMirror{
		conversationID: childID,
		roundID:        sent.Msg.GetRound().GetRoundId(),
		background:     dispatch.Background || s.effectiveToolProfile().IsDetachedSubagentDispatch(toolName),
		tools:          make(map[string]*mirroredTool),
	}, nil
}

// mirrorSubagentUpdate projects one sub-agent update into its mirror (opening the mirror on the first one).
func (s *managedACPSession) mirrorSubagentUpdate(parentToolCallID string, u acp.NormalizedUpdate) {
	if how, ended := u.Meta[acp.MetaSubagentEnded].(string); ended {
		status := mirrorEndStatus(how)
		if status == subagentStopped || status == subagentFailed {
			// Cancellation or failure can precede the first chunk. Only a recorded
			// dispatch owns a child: ordinary background tools also send end notices.
			s.mu.Lock()
			_, dispatched := s.dispatches[parentToolCallID]
			s.mu.Unlock()
			if dispatched {
				s.ensureSubagentMirror(parentToolCallID)
			}
		}
		s.mirrorMu.Lock()
		if m := s.mirrors[parentToolCallID]; m != nil {
			s.finishMirrorLocked(m, status)
		}
		s.mirrorMu.Unlock()
		return
	}

	m := s.ensureSubagentMirror(parentToolCallID)
	if m == nil {
		return
	}
	if u.UpdateKind == "usage_update" {
		s.recordSubagentUsage(m, u) // may come after its turn's end: it does not mean the sub-agent works again
		return
	}
	s.mu.Lock()
	mode := s.lastTurnMode
	s.mu.Unlock()

	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	if m.finished {
		m.finished = false
		s.host.setConversationRunning(m.conversationID, true, false)
		go s.host.setSubagentStatus(m.conversationID, subagentRunning)
	}
	switch u.UpdateKind {
	case "agent_thought_chunk":
		if u.Content == nil || u.Content.Text == "" {
			return
		}
		s.sealMirrorReplyLocked(m)
		m.thought.WriteString(u.Content.Text)
		if m.thoughtID == "" {
			m.thoughtID = fmt.Sprintf("th-%s-%d", sanitizePathToken(m.roundID), m.nextSeq())
			s.host.appendConvEvent(m.conversationID, &conversationsv1.ConversationEventItem{
				Id: m.thoughtID, RoundId: m.roundID, Kind: "thought", ActionLabel: "思考", Title: "思考",
				Detail: m.thought.String(), Status: "running", ModelLabel: s.runtimeID, IsStreaming: true,
				CreatedAtUnixMs: time.Now().UnixMilli(),
			}, m.thought.String())
			return
		}
		detail := m.thought.String()
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: m.conversationID, EventId: m.thoughtID, Detail: &detail,
		})

	case "agent_message_chunk":
		if u.Content == nil || u.Content.Text == "" {
			return
		}
		s.sealMirrorThoughtLocked(m)
		m.reply.WriteString(u.Content.Text)
		if m.replyID == "" {
			m.replyID = fmt.Sprintf("asst-%s-%d", sanitizePathToken(m.roundID), m.nextSeq())
			s.host.appendConvEvent(m.conversationID, &conversationsv1.ConversationEventItem{
				Id: m.replyID, RoundId: m.roundID, Kind: "assistant", Title: m.reply.String(),
				ModelLabel: s.runtimeID, IsStreaming: true, CreatedAtUnixMs: time.Now().UnixMilli(),
			}, "")
			return
		}
		text := m.reply.String()
		s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: m.conversationID, EventId: m.replyID, Title: &text,
		})

	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		s.sealMirrorThoughtLocked(m)
		s.sealMirrorReplyLocked(m)
		s.mirrorToolLocked(m, u, mode)

	case "api_retry":
		if m.retryID == "" {
			m.retryID = fmt.Sprintf("retry-%s-%d", sanitizePathToken(m.roundID), m.nextSeq())
		}
		s.host.showRetry(m.conversationID, m.roundID, "", s.runtimeID, m.retryID, u)
	}
}

// recordSubagentUsage shows how full the sub-agent's own context is, as it reports it, on its conversation.
func (s *managedACPSession) recordSubagentUsage(m *subagentMirror, u acp.NormalizedUpdate) {
	if u.UsedTokens == 0 {
		return
	}
	unknown, _ := u.Meta["contextWindowUnknown"].(bool)
	s.mirrorMu.Lock()
	window := u.SizeTokens
	if window == 0 && !unknown {
		window = m.contextWindow
	}
	changed := u.UsedTokens != m.contextUsed || window != m.contextWindow
	m.contextUsed, m.contextWindow = u.UsedTokens, window
	s.mirrorMu.Unlock()
	if changed {
		s.host.writeContextUsage(m.conversationID, u.UsedTokens, window, unknown, contextSegmentsJSON(u.Meta))
	}
}

func (s *managedACPSession) mirrorToolLocked(m *subagentMirror, u acp.NormalizedUpdate, mode string) {
	rawIn := extractNonNullRawJSON(u.RawInput)
	trackLbl := trackModeLabel(s.trackMode)
	root, roots := s.folders()
	tc := m.tools[u.ToolCallID]
	if tc == nil {
		now := time.Now()
		assim := harness.AssimilateToolUpdateWithProfile(s.effectiveToolProfile(), u, extractUpdateToolName(u), u.ToolKind, rawIn, now.UnixMilli(), 0, root, roots)
		stored := rawIn
		if stored == "" {
			stored = assim.CanonicalArgsJSON
		}
		tc = &mirroredTool{
			eventID:     fmt.Sprintf("tc-%s-%s", sanitizePathToken(m.roundID), sanitizePathToken(u.ToolCallID)),
			toolName:    assim.OriginTool,
			acpKind:     assim.ACPKind,
			rawInput:    stored,
			title:       assim.Title,
			startedAt:   now,
			startedAtMs: now.UnixMilli(),
		}
		tc.ended = mapACPStatusToFlow(u.Status) != "running"
		tc.trail = s.rowTrail(nil, u.ToolCallID, assim.OriginTool, stored, mode, assim, tc.ended)
		m.tools[u.ToolCallID] = tc
		s.host.appendConvEventWithIO(m.conversationID, &conversationsv1.ConversationEventItem{
			Id: tc.eventID, RoundId: m.roundID, Kind: assim.FlowKind, ActionLabel: assim.ActionLabel, Title: assim.Title,
			Detail: truncateInline(assim.Detail, 2048), Status: mapACPStatusToFlow(u.Status), ModelLabel: s.runtimeID,
			CreatedAtUnixMs: tc.startedAtMs, PayloadJson: withApprovalTrail(assim.BuildPayloadJSON(u.ToolCallID, s.runtimeID, trackLbl, stored), tc.trail),
		}, assim.Detail, stored, assim.Detail)
		return
	}
	if rawIn != "" {
		tc.rawInput = rawIn
	}
	durMs := uint64(time.Since(tc.startedAt).Milliseconds())
	assim := harness.AssimilateToolUpdateWithProfile(s.effectiveToolProfile(), u, tc.toolName, tc.acpKind, tc.rawInput, tc.startedAtMs, durMs, root, roots)
	if assim.Title != "" && (u.HasTitle || rawIn != "" || tc.title == "") {
		tc.title = assim.Title
	}
	if assim.OriginTool != "" {
		tc.toolName = assim.OriginTool
	}
	if assim.ACPKind != "" {
		tc.acpKind = assim.ACPKind
	}
	status := mapACPStatusToFlow(u.Status)
	title := tc.title
	patch := &conversationsv1.PatchConversationEventRequest{
		ConversationId: m.conversationID,
		EventId:        tc.eventID,
		Title:          &title,
		Status:         &status,
		DurationMs:     &durMs,
		FinalFlush:     status == "done" || status == "failed",
	}
	tc.ended = patch.FinalFlush
	if rawIn != "" {
		patch.RawInput = &rawIn
	}
	if assim.Detail != "" {
		inline := truncateInline(assim.Detail, 2048)
		patch.Detail = &inline
		patch.RawOutput = &assim.Detail
	}
	tc.trail = s.rowTrail(tc.trail, u.ToolCallID, tc.toolName, tc.rawInput, mode, assim, patch.FinalFlush)
	payload := withApprovalTrail(assim.BuildPayloadJSON(u.ToolCallID, s.runtimeID, trackLbl, tc.rawInput), tc.trail)
	patch.PayloadJson = &payload
	s.host.patchConvEvent(patch)
}

func (m *subagentMirror) nextSeq() int {
	m.seq++
	return m.seq
}

func (s *managedACPSession) sealMirrorReplyLocked(m *subagentMirror) {
	if m.replyID == "" {
		return
	}
	text := m.reply.String()
	streaming := false
	s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: m.conversationID, EventId: m.replyID, Title: &text, IsStreaming: &streaming, FinalFlush: true,
	})
	m.replyID = ""
	m.reply.Reset()
}

func (s *managedACPSession) sealMirrorThoughtLocked(m *subagentMirror) {
	if m.thoughtID == "" {
		return
	}
	detail := m.thought.String()
	streaming := false
	status := "done"
	s.host.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: m.conversationID, EventId: m.thoughtID, Detail: &detail, Status: &status, IsStreaming: &streaming, FinalFlush: true,
	})
	m.thoughtID = ""
	m.thought.Reset()
}

func (s *managedACPSession) finishSubagentMirror(parentToolCallID string) {
	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	if m := s.mirrors[parentToolCallID]; m != nil && !m.background {
		s.finishMirrorLocked(m, subagentFinished)
	}
}

func (s *managedACPSession) finishSubagentMirrors() {
	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	for _, m := range s.mirrors {
		if !m.background {
			s.finishMirrorLocked(m, subagentFinished)
		}
	}
}

func (s *managedACPSession) endAllSubagentMirrors() {
	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	for _, m := range s.mirrors {
		s.finishMirrorLocked(m, subagentStopped)
	}
}

func (s *managedACPSession) finishMirrorLocked(m *subagentMirror, status string) {
	if m.finished {
		return
	}
	m.finished, m.retryID = true, ""
	s.sealMirrorThoughtLocked(m)
	s.sealMirrorReplyLocked(m)
	s.host.setConversationRunning(m.conversationID, false, false)
	go s.host.setSubagentStatus(m.conversationID, status)
}

func mirrorEndStatus(how string) string {
	switch strings.ToLower(strings.TrimSpace(how)) {
	case "failed", "error":
		return subagentFailed
	case "killed", "stopped", "cancelled":
		return subagentStopped
	default:
		return subagentFinished
	}
}

type subagentDispatchRow struct {
	eventID  string
	rawInput string
	title    string
	toolName string
}

type subagentDispatch struct {
	Description string
	Prompt      string
	Background  bool
	Model       string
	Workspace   string
}

func parseSubagentDispatch(rawInput string) subagentDispatch {
	var in map[string]any
	if json.Unmarshal([]byte(rawInput), &in) != nil {
		return subagentDispatch{}
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	bg, _ := in["run_in_background"].(bool)
	return subagentDispatch{
		Description: str("description", "title", "name", "Role"),
		Prompt:      str("prompt", "message", "task", "Prompt"),
		Background:  bg,
		Model:       str("model", "Model"),
		Workspace:   str("workspace", "Workspace", "isolation"),
	}
}
