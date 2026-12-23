package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	aav1 "vantaloom.dev/proto/gen/vantaloom/plugins/auto_approval/v1"
	"vantaloom.dev/sdk/go/harness"
)

// How each command got through (or did not) is written on its row, so that the trace can say it under the command
// whatever way it went. Two places know it: harness for Vantaloom's own tools (it comes back with the call, in a
// response header), and the permission broker here for the tools the agent runs itself. A command nobody was asked about
// is told by the turn's permission mode.

// approvalTrailHeader is harness's header (harness/service/approval_trail.go): base64 JSON of approvalTrail.
const approvalTrailHeader = "X-Vantaloom-Approval-Trail"

const (
	trailUnrestricted = "unrestricted"
	trailAllowlist    = "allowlist"
	trailGranted      = "granted"
	trailGate         = "gate"
	trailUser         = "user"
	trailTimeout      = "timeout"
	trailAgentAuto    = "agentAuto"  // the agent's own auto mode guards its calls
	trailAgentSelf    = "agentSelf"  // the agent ran it without asking
	trailUnreadable   = "unreadable" // harness's header could not be read (note: the error)

	trailExecuted = "executed"
	trailRejected = "rejected"
	trailRefused  = "refused"
	trailStopped  = "stopped"
)

type approvalTrail struct {
	Source    string          `json:"source"`
	Outcome   string          `json:"outcome"`
	Note      string          `json:"note,omitempty"`
	GateError string          `json:"gateError,omitempty"`
	Record    json.RawMessage `json:"record,omitempty"`
}

// trailOfCall is the trail harness sent back with a call, answered or failed.
func trailOfCall[T any](res *connect.Response[T], err error) *approvalTrail {
	if err != nil {
		var cErr *connect.Error
		if errors.As(err, &cErr) {
			return trailFromHeader(cErr.Meta())
		}
		return nil
	}
	return trailFromHeader(res.Header())
}

// trailFromHeader reads harness's trail; nil when the call needed none.
func trailFromHeader(h http.Header) *approvalTrail {
	raw := h.Get(approvalTrailHeader)
	if raw == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	out := &approvalTrail{}
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		return &approvalTrail{Source: trailUnreadable, Note: err.Error()}
	}
	return out
}

// gateTrail is what auto-approval decided. The command and the ids are already on the row.
func gateTrail(rec *aav1.GateRecord, outcome aav1.GateOutcome) *approvalTrail {
	t := &approvalTrail{Source: trailGate, Outcome: trailRejected}
	switch outcome {
	case aav1.GateOutcome_GATE_OUTCOME_EXECUTE:
		t.Outcome = trailExecuted
	case aav1.GateOutcome_GATE_OUTCOME_REFUSE:
		t.Outcome = trailRefused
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
	return t
}

// approvalTrails holds the trails until the row of their call is written next.
type approvalTrails struct {
	mu      sync.Mutex
	entries []trailEntry
}

type trailEntry struct {
	conversationID string
	callID         string // the agent's id for the call ("" when its mount does not carry it)
	tool, args     string // the mounted tool's name and canonical arguments ("" for the agent's own tools)
	trail          *approvalTrail
	at             time.Time
}

const (
	maxWaitingTrails = 512
	// trailByArgsTTL: a trail matched by its arguments alone belongs to a call that is just finishing.
	trailByArgsTTL = time.Minute
)

func (a *approvalTrails) put(e trailEntry) {
	if e.trail == nil || (e.callID == "" && e.tool == "") {
		return
	}
	e.at = time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.entries) >= maxWaitingTrails {
		a.entries = append(a.entries[:0], a.entries[1:]...)
	}
	a.entries = append(a.entries, e)
}

// take returns the latest trail of a call and drops what was waiting for it. A trail without the agent's call id
// belongs to the first call of the same tool with the same arguments.
func (a *approvalTrails) take(conversationID, callID, tool string, args ...string) *approvalTrail {
	a.mu.Lock()
	defer a.mu.Unlock()
	var found *approvalTrail
	byArgs := false
	kept := a.entries[:0]
	for _, e := range a.entries {
		if e.conversationID == conversationID {
			if e.callID != "" && e.callID == callID {
				found = e.trail
				continue
			}
			if e.callID == "" && time.Since(e.at) > trailByArgsTTL {
				continue
			}
			if e.callID == "" && e.tool == tool && !byArgs && containsArgs(args, e.args) {
				found, byArgs = e.trail, true
				continue
			}
		}
		kept = append(kept, e)
	}
	a.entries = kept
	return found
}

func containsArgs(candidates []string, args string) bool {
	for _, c := range candidates {
		if args != "" && c == args {
			return true
		}
	}
	return false
}

func (a *approvalTrails) clearConversation(conversationID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.entries[:0]
	for _, e := range a.entries {
		if e.conversationID != conversationID {
			kept = append(kept, e)
		}
	}
	a.entries = kept
}

// noteBrokerTrail records how one permission request was answered.
func (s *managedACPSession) noteBrokerTrail(callID string, t *approvalTrail) {
	s.host.approvalTrails.put(trailEntry{conversationID: s.conversationID, callID: strings.TrimSpace(callID), trail: t})
}

// rowTrail is the trail a tool row shows after this update; prev is what it showed before.
func (s *managedACPSession) rowTrail(prev *approvalTrail, callID, toolName, rawInput, mode string, ev harness.AssimilatedToolEvent, final bool) *approvalTrail {
	profile := s.effectiveToolProfile()
	tool := harness.UnwrapToolNameWithProfile(profile, toolName)
	mounted := profile.IsHostMountedTool(toolName) || strings.HasPrefix(tool, "vantaloom_")
	t := s.host.approvalTrails.take(s.conversationID, callID, tool,
		canonicalCallArgs(json.RawMessage(rawInput)), canonicalCallArgs(json.RawMessage(ev.CanonicalArgsJSON)))
	switch {
	case t != nil && t.Source == trailGranted && prev != nil && prev.Source == trailUser:
		return prev // 「始终允许」 on this very call: the user's answer says more than the grant it left
	case t != nil:
		return t
	case prev != nil || mounted || !runsCommand(ev):
		return prev
	case isBypassPermissionMode(mode):
		return &approvalTrail{Source: trailUnrestricted, Outcome: trailExecuted}
	case s.usesNativeAutoMode(mode):
		return &approvalTrail{Source: trailAgentAuto, Outcome: trailExecuted}
	case final:
		return &approvalTrail{Source: trailAgentSelf, Outcome: trailExecuted}
	default:
		return nil // it may still ask
	}
}

// runsCommand: the row is a command, or input typed into a running one.
func runsCommand(ev harness.AssimilatedToolEvent) bool {
	if ev.ShellMeta == nil {
		return false
	}
	switch ev.ShellMeta.ProcessAction {
	case "", "open":
		return strings.TrimSpace(ev.ShellMeta.Command) != ""
	case "input":
		return true
	default:
		return false
	}
}

// withApprovalTrail adds the trail to a row's payload (a JSON object with fields, from BuildPayloadJSON). The payload is
// written whole on every update, so the trail is added every time.
func withApprovalTrail(payloadJSON string, t *approvalTrail) string {
	if t == nil {
		return payloadJSON
	}
	b, err := json.Marshal(t)
	if err != nil {
		return payloadJSON
	}
	return strings.TrimSuffix(payloadJSON, "}") + `,"approvalTrail":` + string(b) + "}"
}
