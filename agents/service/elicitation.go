package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// Agent questions (ACP `elicitation/create`, form mode). A question becomes a "question" event in the
// conversation (persisted; the workbench shows it as a card above the composer and, once answered, as a tidy
// Q&A row); the agent waits until the user answers, skips, the optional time limit runs out before the user
// started answering (the agent is told the user is away), or the turn is stopped.

type askedQuestion struct {
	ID          string        `json:"id"`
	Question    string        `json:"question"`
	Header      string        `json:"header,omitempty"`
	MultiSelect bool          `json:"multiSelect,omitempty"`
	Options     []askedOption `json:"options,omitempty"`
	AllowCustom bool          `json:"allowCustom"`
	Optional    bool          `json:"optional,omitempty"`
}

type askedOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type pendingElicitation struct {
	turn      *turnState
	patchMu   sync.Mutex // serialize a deadline update with the final event patch
	id        string
	sess      *managedACPSession
	eventID   string
	message   string
	questions []askedQuestion
	fields    map[string]formField // standard form: how each answer goes back (nil for Vantaloom's own questions)
	resultCh  chan acp.ElicitationCreateResult
	// title / createdAtUnixMs: the event's, for the list of what waits on the user (pending_inputs.go).
	title           string
	createdAtUnixMs int64

	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	touched  bool
}

type elicitationRegistry struct {
	mu    sync.Mutex
	seq   uint64
	items map[string]*pendingElicitation
}

func (r *elicitationRegistry) add(p *pendingElicitation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = map[string]*pendingElicitation{}
	}
	r.items[p.id] = p
}

// The registry entry, not the capacity of resultCh, decides who won. The
// receiver may already have drained the channel while flushing history.
func (pe *pendingElicitation) resolve(result acp.ElicitationCreateResult, timeout bool) bool {
	h := pe.sess.host
	r := &h.elicitations
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items[pe.id] != pe {
		return false
	}
	pe.mu.Lock()
	defer pe.mu.Unlock()
	if timeout && pe.touched {
		return false
	}
	if pe.timer != nil {
		pe.timer.Stop()
	}
	delete(r.items, pe.id)
	pe.resultCh <- result
	h.markPendingChanged()
	return true
}

func (r *elicitationRegistry) get(id string) *pendingElicitation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.items[id]
}

func (r *elicitationRegistry) forSession(s *managedACPSession) []*pendingElicitation {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*pendingElicitation
	for _, p := range r.items {
		if p.sess == s {
			out = append(out, p)
		}
	}
	return out
}

func (r *elicitationRegistry) nextID(convID string) string {
	r.mu.Lock()
	r.seq++
	n := r.seq
	r.mu.Unlock()
	return fmt.Sprintf("el-%s-%s-%d", sanitizePathToken(convID), strconv.FormatInt(time.Now().UnixMilli(), 36), n)
}

func (s *managedACPSession) handleElicitation(ctx context.Context, raw json.RawMessage) (any, error) {
	var p acp.ElicitationCreateParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	if p.Mode != "" && p.Mode != "form" {
		return acp.ElicitationCreateResult{Action: "decline"}, nil
	}
	questions, fields, err := questionsFromElicitation(p)
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	timeout := time.Duration(metaInt(p.Meta, "vantaloom/timeoutSeconds")) * time.Second

	h := s.host
	pe := &pendingElicitation{
		id:        h.elicitations.nextID(s.conversationID),
		sess:      s,
		message:   askMessage(p.Message, questions),
		questions: questions,
		fields:    fields,
		resultCh:  make(chan acp.ElicitationCreateResult, 1),
	}
	pe.eventID = "q-" + pe.id
	if timeout > 0 {
		pe.deadline = time.Now().Add(timeout)
	}

	pe.title = pe.message
	if pe.title == "" {
		pe.title = questions[0].Question
	}
	pe.createdAtUnixMs = time.Now().UnixMilli()

	// Finalization detaches the turn under the same lock. A late callback
	// must never create an answerable card after that point.
	s.mu.Lock()
	ts := s.activeTurn
	if ts == nil || s.closed || ctx.Err() != nil || (ts.promptCtx != nil && ts.promptCtx.Err() != nil) {
		s.mu.Unlock()
		return acp.ElicitationCreateResult{Action: "cancel"}, nil
	}
	pe.turn = ts
	roundID, runID := ts.roundID, ts.runID
	h.elicitations.add(pe)
	s.mu.Unlock()
	ctx, cancel := mergeTurnContext(ctx, ts.promptCtx)
	defer cancel()
	h.markPendingChanged()

	appended := h.appendConvEvent(s.conversationID, &conversationsv1.ConversationEventItem{
		Id:              pe.eventID,
		RoundId:         roundID,
		RunId:           runID,
		Kind:            "question",
		ActionLabel:     "提问",
		Title:           pe.title,
		Status:          "running",
		PayloadJson:     pe.payload("pending", nil),
		CreatedAtUnixMs: pe.createdAtUnixMs,
	}, "")
	s.syncPendingInputs()

	if !pe.deadline.IsZero() {
		pe.mu.Lock()
		if !pe.touched && len(pe.resultCh) == 0 {
			pe.timer = time.AfterFunc(time.Until(pe.deadline), func() {
				pe.resolve(acp.ElicitationCreateResult{Action: "cancel", Content: json.RawMessage(`{"timedOut":true}`)}, true)
			})
		}
		pe.mu.Unlock()
	}

	var result acp.ElicitationCreateResult
	select {
	case result = <-pe.resultCh:
	case <-ctx.Done():
		pe.resolve(acp.ElicitationCreateResult{Action: "cancel"}, false)
		result = <-pe.resultCh
	}
	s.syncPendingInputs()

	status := "answered"
	switch result.Action {
	case "decline":
		status = "skipped"
	case "cancel":
		status = "cancelled"
		var c struct {
			TimedOut bool `json:"timedOut"`
		}
		if json.Unmarshal(result.Content, &c) == nil && c.TimedOut {
			status = "expired"
		}
	}
	done := "done"
	payload := pe.payload(status, result.Content)
	pe.patchMu.Lock()
	patched := h.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: s.conversationID,
		EventId:        pe.eventID,
		Status:         &done,
		PayloadJson:    &payload,
		FinalFlush:     true,
	})
	pe.patchMu.Unlock()
	h.timings.record("conversation=%s turn=%d stage=question_finished status=%s appended=%t patched=%t", timingID(s.conversationID), ts.seq, status, appended, patched)
	if pe.fields != nil && result.Action == "accept" {
		content, err := formContent(pe.fields, result.Content)
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		result.Content = content
	}
	return result, nil
}

func (pe *pendingElicitation) stopTimer() {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	if pe.timer != nil {
		pe.timer.Stop()
		pe.timer = nil
	}
}

// payload is the event's structured part the workbench renders (question card / answered Q&A row).
func (pe *pendingElicitation) payload(status string, answers json.RawMessage) string {
	pe.mu.Lock()
	deadline := int64(0)
	if !pe.deadline.IsZero() && !pe.touched && status == "pending" {
		deadline = pe.deadline.UnixMilli()
	}
	pe.mu.Unlock()
	q := map[string]any{
		"id":        pe.id,
		"message":   pe.message,
		"questions": pe.questions,
		"status":    status,
	}
	if deadline > 0 {
		q["deadlineUnixMs"] = deadline
	}
	if len(answers) > 0 && status == "answered" {
		q["answers"] = json.RawMessage(answers)
	}
	b, _ := json.Marshal(map[string]any{"question": q})
	return string(b)
}

// questionsFromElicitation takes Vantaloom's structured questions from _meta, or derives them from a plain
// requestedSchema (see elicitation_form.go; then the answers go back schema-shaped).
func questionsFromElicitation(p acp.ElicitationCreateParams) ([]askedQuestion, map[string]formField, error) {
	if raw, ok := p.Meta["vantaloom/questions"]; ok {
		b, _ := json.Marshal(raw)
		var qs []askedQuestion
		if err := json.Unmarshal(b, &qs); err != nil {
			return nil, nil, fmt.Errorf("_meta vantaloom/questions: %w", err)
		}
		qs, err := validateQuestions(qs)
		return qs, nil, err
	}
	return questionsFromSchema(p)
}

// askMessage is what the asker says above its questions. Several questions without a sentence of their own arrive with
// a filler from the bridge ("2 questions", for clients that show only the message): the workbench counts them in the
// user's language, so the filler is dropped.
func askMessage(message string, questions []askedQuestion) string {
	message = strings.TrimSpace(message)
	if message == fmt.Sprintf("%d questions", len(questions)) {
		return ""
	}
	return message
}

func validateQuestions(qs []askedQuestion) ([]askedQuestion, error) {
	if len(qs) == 0 {
		return nil, errors.New("no questions")
	}
	seen := map[string]bool{}
	for i := range qs {
		qs[i].Question = strings.TrimSpace(qs[i].Question)
		if qs[i].Question == "" {
			return nil, fmt.Errorf("question %d is empty", i+1)
		}
		if strings.TrimSpace(qs[i].ID) == "" {
			qs[i].ID = "q" + strconv.Itoa(i+1)
		}
		if seen[qs[i].ID] {
			return nil, fmt.Errorf("duplicate question id %q", qs[i].ID)
		}
		seen[qs[i].ID] = true
		if len(qs[i].Options) == 0 {
			qs[i].AllowCustom = true
		}
	}
	return qs, nil
}

func metaInt(meta map[string]any, key string) int64 {
	switch v := meta[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	default:
		return 0
	}
}

func (h *Handler) cancelTurnElicitations(s *managedACPSession, turn *turnState) {
	for _, pe := range h.elicitations.forSession(s) {
		if pe.turn == turn {
			pe.resolve(acp.ElicitationCreateResult{Action: "cancel"}, false)
		}
	}
}

func (h *Handler) AnswerElicitation(_ context.Context, req *connect.Request[acphostv1.AnswerElicitationRequest]) (*connect.Response[acphostv1.AnswerElicitationResponse], error) {
	pe := h.elicitations.get(strings.TrimSpace(req.Msg.GetElicitationId()))
	if pe == nil || pe.sess.conversationID != strings.TrimSpace(req.Msg.GetConversationId()) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("question is no longer waiting for an answer"))
	}
	action := req.Msg.GetAction()
	var content json.RawMessage
	switch action {
	case "accept":
		if !json.Valid([]byte(req.Msg.GetContentJson())) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("content_json is not valid JSON"))
		}
		content = json.RawMessage(req.Msg.GetContentJson())
		if pe.fields != nil {
			if _, err := formContent(pe.fields, content); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err)
			}
		}
	case "decline", "cancel":
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unknown action %q", action))
	}
	if !pe.resolve(acp.ElicitationCreateResult{Action: action, Content: content}, false) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("question was already answered"))
	}
	return connect.NewResponse(&acphostv1.AnswerElicitationResponse{}), nil
}

// TouchElicitation: the user started answering — the time limit no longer applies.
func (h *Handler) TouchElicitation(_ context.Context, req *connect.Request[acphostv1.TouchElicitationRequest]) (*connect.Response[acphostv1.TouchElicitationResponse], error) {
	pe := h.elicitations.get(strings.TrimSpace(req.Msg.GetElicitationId()))
	if pe == nil || pe.sess.conversationID != strings.TrimSpace(req.Msg.GetConversationId()) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("question is no longer waiting for an answer"))
	}
	pe.patchMu.Lock()
	defer pe.patchMu.Unlock()
	if h.elicitations.get(pe.id) != pe {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("question is no longer waiting for an answer"))
	}
	pe.mu.Lock()
	already := pe.touched
	pe.touched = true
	pe.mu.Unlock()
	if already {
		return connect.NewResponse(&acphostv1.TouchElicitationResponse{}), nil
	}
	pe.stopTimer()
	payload := pe.payload("pending", nil)
	h.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
		ConversationId: pe.sess.conversationID,
		EventId:        pe.eventID,
		PayloadJson:    &payload,
	})
	h.markPendingChanged() // the time limit left the payload
	return connect.NewResponse(&acphostv1.TouchElicitationResponse{}), nil
}

// closePendingQuestions marks every question still waiting as cancelled right away. Used on shutdown: the
// per-question goroutines that would record it may not get to run before the process exits, and a question left
// "pending" in the conversation would stay answerable after the restart while nobody waits for it.
func (h *Handler) closePendingQuestions() {
	h.elicitations.mu.Lock()
	pending := make([]*pendingElicitation, 0, len(h.elicitations.items))
	for _, pe := range h.elicitations.items {
		pending = append(pending, pe)
	}
	h.elicitations.mu.Unlock()
	done := "done"
	for _, pe := range pending {
		if !pe.resolve(acp.ElicitationCreateResult{Action: "cancel"}, false) {
			continue
		}
		pe.patchMu.Lock()
		payload := pe.payload("cancelled", nil)
		h.patchConvEvent(&conversationsv1.PatchConversationEventRequest{
			ConversationId: pe.sess.conversationID,
			EventId:        pe.eventID,
			Status:         &done,
			PayloadJson:    &payload,
			FinalFlush:     true,
		})
		pe.patchMu.Unlock()
	}
}
