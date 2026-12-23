package service

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/security"
)

// The approval trail says how one tool call got through (or did not). Harness is the only one that knows it for
// Vantaloom's own tools; the row in the conversation belongs to acp-host, so the trail goes back with the answer, in
// a response header (agents/service/approval_trail.go reads it — the two plugins share the format, not code).

// approvalTrailHeader carries the trail as base64 JSON.
const approvalTrailHeader = "X-Vantaloom-Approval-Trail"

// Where a decision came from.
const (
	trailUnrestricted = "unrestricted" // unrestricted mode
	trailAllowlist    = "allowlist"    // the user's command allowlist
	trailGranted      = "granted"      // 「始终允许」 given earlier
	trailRule         = "rule"         // a policy rule (note: its id)
	trailPolicy       = "policy"       // the policy's default action
	trailAgentAuto    = "agentAuto"    // the agent's own auto mode guards the call
	trailGate         = "gate"         // builtin.auto-approval (record)
	trailUser         = "user"         // a card the user answered
	trailTimeout      = "timeout"      // a card's countdown
)

// How it ended.
const (
	trailExecuted = "executed"
	trailRejected = "rejected"
	trailRefused  = "refused"
	trailStopped  = "stopped" // the run was stopped before anyone decided
)

type approvalTrail struct {
	Source  string `json:"source"`
	Outcome string `json:"outcome"`
	Note    string `json:"note,omitempty"`
	// GateError: auto-approval was asked and could not answer.
	GateError string           `json:"gateError,omitempty"`
	Record    json.RawMessage  `json:"record,omitempty"`
	byUser    bool             // the user answered the card auto-approval asked for
	unseen    *aav1.GateRecord // nobody answered that card: its wait ran out and the call was let through
}

// trailSlot collects the trail of one call. The first decision is the call's own; what a tool asks for while it
// already runs does not replace it, unless that settles the call (runningTrails).
type trailSlot struct {
	mu        sync.Mutex
	trail     *approvalTrail
	gateError string
}

type trailSlotKey struct{}

func withTrailSlot(ctx context.Context) (context.Context, *trailSlot) {
	slot := &trailSlot{}
	return context.WithValue(ctx, trailSlotKey{}, slot), slot
}

func noteTrail(ctx context.Context, t approvalTrail) {
	slot, _ := ctx.Value(trailSlotKey{}).(*trailSlot)
	if slot == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.trail != nil {
		return
	}
	if t.GateError == "" {
		t.GateError = slot.gateError
	}
	slot.trail = &t
}

// noteGateError: auto-approval failed and the call goes on to a plain card.
func noteGateError(ctx context.Context, err error) {
	if slot, _ := ctx.Value(trailSlotKey{}).(*trailSlot); slot != nil {
		slot.mu.Lock()
		slot.gateError = err.Error()
		slot.mu.Unlock()
	}
}

// approvedInPerson: the user answered this call's card.
func approvedInPerson(ctx context.Context) bool {
	slot, _ := ctx.Value(trailSlotKey{}).(*trailSlot)
	if slot == nil {
		return false
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.trail != nil && slot.trail.Outcome == trailExecuted && (slot.trail.Source == trailUser || slot.trail.byUser)
}

// runningTrails are the trails of the capability tool calls that run right now. A tool that has to ask once more before
// it can do its work (a folder outside the available ones, a plugin to install) names its call in CheckActionGrant, and
// what is decided there is what decided the call.
type runningTrails struct {
	mu    sync.Mutex
	slots map[string]*trailSlot
}

func (r *runningTrails) hold(ctx context.Context, convID, callID string) (release func()) {
	slot, _ := ctx.Value(trailSlotKey{}).(*trailSlot)
	if slot == nil || callID == "" {
		return func() {}
	}
	key := convID + "\x00" + callID
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slots == nil {
		r.slots = map[string]*trailSlot{}
	}
	r.slots[key] = slot
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.slots, key)
	}
}

// settle: decided settled the call. It stays as it is when nothing new was decided.
func (r *runningTrails) settle(convID, callID string, decided *trailSlot) {
	r.mu.Lock()
	slot := r.slots[convID+"\x00"+callID]
	r.mu.Unlock()
	decided.mu.Lock()
	trail := decided.trail
	decided.mu.Unlock()
	if slot == nil || trail == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	slot.trail = trail
}

// writeTo puts the trail on the response (nothing when the call needed no approval: a read, an edit the mode allows).
func (s *trailSlot) writeTo(h http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trail == nil {
		return
	}
	if b, err := json.Marshal(s.trail); err == nil {
		h.Set(approvalTrailHeader, base64.StdEncoding.EncodeToString(b))
	}
}

// withUnseenNote tells the agent, next to the result, that nobody looked at this call before it ran: the one who
// asked for it is then the only one who can still check what it did.
func (s *trailSlot) withUnseenNote(result string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trail == nil || s.trail.unseen == nil {
		return result
	}
	held := "This call was held as high-risk"
	if why := cmp.Or(strings.TrimSpace(s.trail.unseen.GetReason()), strings.Join(s.trail.unseen.GetRiskFactors(), "; ")); why != "" {
		held += " (" + why + ")"
	}
	note := "<system-reminder>\n" + held + ". Nobody answered before the wait ran out, so it was let through. " +
		"Before you go on, check what it really changed, deleted or sent, and that this is what the user asked for.\n</system-reminder>"
	if strings.TrimSpace(result) == "" {
		return note
	}
	return strings.TrimRight(result, "\n") + "\n\n" + note
}

// noteGateRecord: auto-approval decided. The command and the ids are already on the row.
func noteGateRecord(ctx context.Context, rec *aav1.GateRecord, outcome aav1.GateOutcome, gateErr error) {
	t := approvalTrail{Source: trailGate}
	switch outcome {
	case aav1.GateOutcome_GATE_OUTCOME_EXECUTE:
		t.Outcome = trailExecuted
	case aav1.GateOutcome_GATE_OUTCOME_REFUSE:
		t.Outcome = trailRefused
	default:
		t.Outcome = trailRejected
	}
	if gateErr != nil {
		t.GateError = gateErr.Error()
	}
	t.byUser = rec.GetDecidedBy() == "user"
	if outcome == aav1.GateOutcome_GATE_OUTCOME_EXECUTE && rec.GetDecidedBy() == "timeout" {
		t.unseen = rec
	}
	if rec.GetGate() != "" {
		rec = proto.CloneOf(rec)
		rec.Command, rec.ConversationId, rec.ToolCallId = "", "", ""
		if rec.GetDecidedBy() == "cancelled" {
			t.Outcome = trailStopped
		}
		if b, err := protojson.Marshal(rec); err == nil {
			t.Record = b
		}
	}
	noteTrail(ctx, t)
}

// evaluateCallPolicy is evaluateToolPolicy for a call being made: what the policy settles by itself goes on the trail.
// A call approved before it got here (PreAuthorized) keeps the trail of that approval.
func (h *Handler) evaluateCallPolicy(ctx context.Context, def harness.ToolDefinition, req harness.InvokeRequest) (security.Decision, string) {
	v := h.toolPolicy(def, req)
	switch {
	case v.source == "" || (def.RiskLevel == security.RiskWorkspaceWrite && v.decision == security.DecisionAllow):
		// An edit that runs without asking has no approval to tell about.
	case v.decision == security.DecisionAllow && !req.PreAuthorized:
		noteTrail(ctx, approvalTrail{Source: v.source, Outcome: trailExecuted, Note: v.note})
	case v.decision == security.DecisionDeny:
		noteTrail(ctx, approvalTrail{Source: v.source, Outcome: trailRefused, Note: strings.TrimSpace(v.note)})
	}
	return v.decision, v.reason
}
