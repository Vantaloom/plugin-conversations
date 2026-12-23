package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"vantaloom.dev/sdk/go/acp"
	"vantaloom.dev/sdk/go/harness"
)

// An external agent asks the user before it calls one of Vantaloom's tools on its mount; the call then reaches harness,
// which would ask about the same call again. The user's one-time approval is remembered for that call only: the agent's
// id for the call when the mount carries it, or the same tool with the same arguments. It is used up by that call.
//
// Nothing else leaves a one-time approval that a later call could use: confirming a plan has no call behind it, and the
// agent runs its own tools itself. 「始终允许」 is the grant ledger's, as before.

const approvedCallTTL = 30 * time.Second

type approvedCall struct {
	conversationID string
	callID         string
	tool           string // the name the tool has on the mount (vantaloom_exec, github__create_issue)
	args           string // canonical JSON
	expiresAt      time.Time
}

type approvedCalls struct {
	mu    sync.Mutex
	calls []approvedCall
}

func (a *approvedCalls) add(c approvedCall) {
	c.expiresAt = time.Now().Add(approvedCallTTL)
	a.mu.Lock()
	a.calls = append(a.calls, c)
	a.mu.Unlock()
}

// use reports whether this call was approved, and spends the approval.
func (a *approvedCalls) use(conversationID, callID, tool string, args json.RawMessage) bool {
	now := time.Now()
	canonical := canonicalCallArgs(args)
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.calls[:0]
	used := false
	for _, c := range a.calls {
		if now.After(c.expiresAt) {
			continue
		}
		if !used && c.conversationID == conversationID && c.tool == tool &&
			((callID != "" && callID == c.callID) || (canonical != "" && canonical == c.args)) {
			used = true
			continue
		}
		kept = append(kept, c)
	}
	a.calls = kept
	return used
}

func (a *approvedCalls) clearConversation(conversationID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.calls[:0]
	for _, c := range a.calls {
		if c.conversationID != conversationID {
			kept = append(kept, c)
		}
	}
	a.calls = kept
}

// canonicalCallArgs makes the arguments comparable whatever order their keys came in ("" when they are not an object).
// toolAction / toolSummary are captions one agent adds to every call; they say nothing about what it does.
func canonicalCallArgs(args json.RawMessage) string {
	raw := bytes.TrimSpace(args)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "{}"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if dec.Decode(&obj) != nil || obj == nil {
		return ""
	}
	delete(obj, "toolAction")
	delete(obj, "toolSummary")
	b, err := json.Marshal(obj)
	if err != nil {
		return ""
	}
	return string(b)
}

// mountedCallOf is the call on Vantaloom's mount a permission request is about; ok = false for the agent's own tools.
func (s *managedACPSession) mountedCallOf(tc acp.PermissionToolCall) (approvedCall, bool) {
	profile := s.effectiveToolProfile()
	name, input := strings.TrimSpace(permissionToolName(tc)), strings.TrimSpace(string(tc.RawInput))
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil {
		if open := ts.openTools[tc.ToolCallID]; open != nil {
			name = firstNonBlank(name, open.toolName)
			if input == "" || input == "null" {
				input = open.rawInput
			}
		}
	}
	s.mu.Unlock()
	name = firstNonBlank(name, harness.ToolNameFromTitle(tc.Title), tc.Title)
	if !profile.IsHostMountedTool(name) {
		return approvedCall{}, false
	}
	return approvedCall{
		conversationID: s.conversationID, callID: strings.TrimSpace(tc.ToolCallID),
		tool: harness.UnwrapToolNameWithProfile(profile, name), args: canonicalCallArgs(json.RawMessage(input)),
	}, true
}
