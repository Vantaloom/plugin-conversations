package service

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"vantaloom.dev/sdk/go/harness"
)

// Which of the agent's calls a tools/call on Vantaloom's mount is. A mount over ACP says so, and so does Claude Code
// over HTTP; pi and Antigravity do not. Without the id nothing about the call can be asked of the agent (a danger
// reflection), and what the user approved is only found by its arguments. It is the call the agent reports with this
// tool and these arguments that has not ended. Of several equal ones each tools/call takes one.

// callReportDelay: the agent sends the call to the mount and reports it to us at the same time, on two connections;
// Antigravity's sub-agents are read from a file.
const callReportDelay = time.Second

func (s *managedACPSession) mountedCallID(ctx context.Context, tool string, args json.RawMessage) string {
	want := canonicalCallArgs(args)
	if want == "" {
		return ""
	}
	for deadline := time.Now().Add(callReportDelay); ; {
		id, running := s.takeReportedCall(tool, want)
		if id != "" || !running {
			return id
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			log.Printf("[acp-host] %s: the agent (%s) called %s, but reported no such call", s.conversationID, s.baseRuntimeID, tool)
			return ""
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// takeReportedCall finds the call, the agent's own ones first. running: the agent is at work, so it may still come.
func (s *managedACPSession) takeReportedCall(tool, args string) (id string, running bool) {
	profile := s.effectiveToolProfile()
	same := func(name, input string) bool {
		return harness.UnwrapToolNameWithProfile(profile, name) == tool && canonicalCallArgs(json.RawMessage(input)) == args
	}
	s.mu.Lock()
	if ts := s.activeTurn; ts != nil {
		running = true
		var first *trackedToolEvent
		for callID, tc := range ts.openTools {
			if !tc.mounted && tc.status == "running" && same(tc.toolName, tc.rawInput) && (first == nil || tc.startedAt.Before(first.startedAt)) {
				id, first = callID, tc
			}
		}
		if first != nil {
			first.mounted = true
		}
	}
	s.mu.Unlock()
	if id != "" {
		return id, true
	}
	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	var first *mirroredTool
	for _, m := range s.mirrors {
		running = running || !m.finished
		for callID, tc := range m.tools {
			if !tc.mounted && !tc.ended && same(tc.toolName, tc.rawInput) && (first == nil || tc.startedAt.Before(first.startedAt)) {
				id, first = callID, tc
			}
		}
	}
	if first != nil {
		first.mounted = true
	}
	return id, running
}
