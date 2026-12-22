package service

// Cross-agent fork: what the target agent must be told (docs/research/v3-roadmap-2026-12/B6-skills-memory-mcp.md).
//
// Each agent loads its own family of instruction and memory files (Claude Code: CLAUDE.md + auto memory; Codex:
// AGENTS.md; Antigravity: GEMINI.md / AGENTS.md; the Vantaloom agent: none). History forked onto a different agent
// was produced under the source agent's files, which the target never loads. So the host remembers, per
// conversation, the instruction / memory files its agent reported loading (session start and every 会话设置 → 记忆
// view), and when a conversation forked from another agent's conversation relays its history, one closing note lists
// those files — paths only, the target reads what it needs with its own tools. Skills are not carried: a skill is
// not context until invoked, and an invocation is already in the history as a tool call.
//
// Official subscription: the relayed history goes in untouched (no note) — Vantaloom adds nothing to an official
// agent's context.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
)

const (
	// maxContextSnapshots bounds context-sources.json; the oldest snapshots go first. A snapshot outlives its
	// conversation on purpose: a fork still needs its source's files after the source is deleted.
	maxContextSnapshots = 2000
	// maxCarryoverFiles / maxForkAncestors keep the note short (the safe handoff caps a user line at 1200 runes).
	maxCarryoverFiles = 8
	maxForkAncestors  = 4
	carryoverRoundID  = "context-carryover"
)

type persistedContextSources struct {
	ByConversation map[string]contextSourcesSnapshot `json:"byConversation"`
}

type contextSourcesSnapshot struct {
	// RuntimeID is the agent's base runtime (claude-code, codex, antigravity, vantaloom).
	RuntimeID        string           `json:"runtimeId"`
	Files            []contextFileRef `json:"files"`
	CapturedAtUnixMs int64            `json:"capturedAtUnixMs"`
}

type contextFileRef struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope,omitempty"`
	Path  string `json:"path"`
}

// rememberContextSources records the instruction / memory files a conversation's agent reported loading.
func (h *Handler) rememberContextSources(convID, runtimeID string, items []*acphostv1.AgentContextSource) {
	if h.contextFiles == nil || convID == "" || runtimeID == "" {
		return
	}
	files := make([]contextFileRef, 0, len(items))
	for _, it := range items {
		if p := strings.TrimSpace(it.GetPath()); p != "" {
			files = append(files, contextFileRef{Kind: it.GetKind(), Scope: it.GetScope(), Path: p})
		}
	}
	// Nothing new (or nothing at all for a conversation never recorded): no write.
	cur, _ := h.contextFiles.Get()
	prev, had := cur.ByConversation[convID]
	if (!had && len(files) == 0) || (had && prev.RuntimeID == runtimeID && slices.Equal(prev.Files, files)) {
		return
	}
	snap := contextSourcesSnapshot{RuntimeID: runtimeID, Files: files, CapturedAtUnixMs: time.Now().UnixMilli()}
	_, _, _ = h.contextFiles.Update(0, func(cur persistedContextSources) (persistedContextSources, error) {
		next := make(map[string]contextSourcesSnapshot, len(cur.ByConversation)+1)
		maps.Copy(next, cur.ByConversation)
		if len(files) == 0 {
			delete(next, convID) // its agent loads nothing now: nothing to carry
		} else {
			next[convID] = snap
		}
		for len(next) > maxContextSnapshots {
			oldest := ""
			for id, s := range next {
				if oldest == "" || s.CapturedAtUnixMs < next[oldest].CapturedAtUnixMs {
					oldest = id
				}
			}
			delete(next, oldest)
		}
		return persistedContextSources{ByConversation: next}, nil
	})
}

// captureContextSources asks a freshly started agent what it loaded and remembers it (agents that cannot tell are
// skipped). Runs in the background: it never holds up the turn.
func (h *Handler) captureContextSources(sess *managedACPSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rep, err := sess.inspectAgent(ctx)
	if err != nil || rep.Memory == nil {
		return
	}
	h.rememberContextSources(sess.conversationID, sess.baseRuntimeID, contextListFromReport(rep.Memory).GetItems())
}

// contextCarryoverRound is the closing note for history relayed onto runtimeID: the files that agents of the
// conversation's fork ancestry (a different runtime) had loaded. Nil when there is nothing to say.
func (h *Handler) contextCarryoverRound(ctx context.Context, convID, runtimeID string, track acphostv1.AgentTrackMode) (*acphostv1.CanonicalRound, error) {
	if track == acphostv1.AgentTrackMode_AGENT_TRACK_MODE_OFFICIAL_SUBSCRIPTION || h.contextFiles == nil || h.convClient == nil {
		return nil, nil
	}
	st, _ := h.contextFiles.Get()
	if len(st.ByConversation) == 0 {
		return nil, nil
	}
	var agents []string
	var files []contextFileRef
	seen := map[string]bool{}
	id := convID
	for range maxForkAncestors {
		src, err := h.forkSourceOf(ctx, id)
		if err != nil {
			return nil, err
		}
		if src == "" {
			break
		}
		if snap, ok := st.ByConversation[src]; ok && snap.RuntimeID != runtimeID {
			for _, f := range snap.Files {
				key := strings.ToLower(f.Path)
				if !seen[key] && len(files) < maxCarryoverFiles {
					seen[key] = true
					files = append(files, f)
				}
			}
			if !slices.Contains(agents, snap.RuntimeID) {
				agents = append(agents, snap.RuntimeID)
			}
		}
		id = src
	}
	if len(files) == 0 {
		return nil, nil
	}
	return &acphostv1.CanonicalRound{
		RoundId: carryoverRoundID,
		Items:   []*acphostv1.CanonicalTurnItem{{Kind: "user", Text: renderContextCarryover(agents, files)}},
	}, nil
}

// forkSourceOf is the conversation convID was forked from ("" when it was not forked).
func (h *Handler) forkSourceOf(ctx context.Context, convID string) (string, error) {
	res, err := h.convClient.GetConversation(ctx, connect.NewRequest(&conversationsv1.GetConversationRequest{ConversationId: convID}))
	if err != nil {
		if code := connect.CodeOf(err); code == connect.CodeNotFound || code == connect.CodeUnimplemented {
			return "", nil // same as loadCanonicalRounds: no conversation store, no fork ancestry
		}
		return "", fmt.Errorf("read conversation %s: %w", convID, err)
	}
	raw := strings.TrimSpace(res.Msg.GetConversation().GetForkSpecJson())
	if raw == "" {
		return "", nil
	}
	var spec struct {
		SourceConversationID string `json:"sourceConversationId"`
	}
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return "", fmt.Errorf("parse fork spec of %s: %w", convID, err)
	}
	return strings.TrimSpace(spec.SourceConversationID), nil
}

func renderContextCarryover(agents []string, files []contextFileRef) string {
	slices.SortStableFunc(files, func(a, b contextFileRef) int { return cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)) })
	var b strings.Builder
	b.WriteString("<context_carryover>\n")
	fmt.Fprintf(&b, "Earlier turns were done by another agent (%s) with these instruction / memory files loaded, which are not in your "+
		"context unless you load them; read the ones that matter before relying on rules the history refers to:\n",
		strings.Join(agents, ", "))
	for _, f := range files {
		label := f.Kind
		if f.Scope != "" {
			label += " · " + f.Scope
		}
		fmt.Fprintf(&b, "- [%s] %s\n", label, f.Path)
	}
	b.WriteString("</context_carryover>")
	return b.String()
}

func kindOrder(kind string) int {
	if kind == "instructions" {
		return 0
	}
	return 1
}
