package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/node"
)

const sessionListDescription = "List Vantaloom sessions, most recently active first, one line each: session id, " +
	"title, agent, what it is doing now (working / waiting for its user / idle) and its link. Pass optional `machine` to list " +
	"sessions on an authorized remote machine, or `machine: \"*\"` to fan out across this machine and all `accessible_machines`. " +
	"The session id is the address for the other vantaloom_session_* tools; a session your user dropped into the chat as " +
	"@chat:\"title · id\" is the same id. Filters: `query` (every word must appear in the title, agent or id), " +
	"`status` (working | waiting | idle), `parent_session_id` (the sub-agents of a session), `include_archived`. Pages of " +
	"`limit` lines (default 20, max 100); pass the returned `cursor` for more. Never call this in a loop to see whether a " +
	"session finished: send with notify_on_response: true and end your turn — you will be told. " + untrustedNotice

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

type nodeSessionItem struct {
	nodeID string
	conv   *conversationsv1.ConversationItem
}

func (h *Handler) runSessionList(ctx context.Context, caller string, raw []byte) (string, error) {
	var p struct {
		Machine         string `json:"machine"`
		Query           string `json:"query"`
		Status          string `json:"status"`
		ParentSessionID string `json:"parent_session_id"`
		IncludeArchived bool   `json:"include_archived"`
		Limit           int    `json:"limit"`
		Cursor          string `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	limit = min(limit, maxListLimit)
	offset := 0
	if c := strings.TrimSpace(p.Cursor); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 {
			return "", fmt.Errorf("cursor %q is not one this tool returned", c)
		}
		offset = n
	}
	var want sessionState
	switch strings.ToLower(strings.TrimSpace(p.Status)) {
	case "":
		want = -1
	case "working":
		want = stateWorking
	case "waiting":
		want = stateBlocked
	case "idle":
		want = stateIdle
	default:
		return "", fmt.Errorf("status must be working, waiting or idle, not %q", p.Status)
	}

	selfID := h.selfNodeID()
	machineArg := strings.TrimSpace(p.Machine)
	var gathered []nodeSessionItem
	var offlineNotes []string
	fanOutMulti := false

	if machineArg == "*" {
		me, _, err := lookupSession(ctx, h.store, caller)
		if err != nil {
			return "", fmt.Errorf("read this session: %w", err)
		}
		remotes := h.callerAuthorizedRemoteMachines(me)
		nodes := append([]string{selfID}, remotes...)
		fanOutMulti = len(nodes) > 1

		type nodeRes struct {
			nodeID string
			items  []*conversationsv1.ConversationItem
			err    error
		}
		results := make([]nodeRes, len(nodes))
		var wg sync.WaitGroup
		for idx, nID := range nodes {
			wg.Add(1)
			go func(i int, target string) {
				defer wg.Done()
				lCtx, cancel := context.WithTimeout(ctxForNode(ctx, target, selfID), 4*time.Second)
				defer cancel()
				filterNode := "local"
				if !node.IsLocal(target, selfID) {
					filterNode = ""
				}
				res, lErr := h.store.ListConversations(lCtx, connect.NewRequest(&conversationsv1.ListConversationsRequest{
					Target:          targetForNode(target, selfID),
					FilterNodeId:    filterNode,
					IncludeArchived: p.IncludeArchived,
					Page:            &commonv1.PageRequest{Limit: 2000},
				}))
				if lErr != nil {
					results[i] = nodeRes{nodeID: target, err: lErr}
					return
				}
				results[i] = nodeRes{nodeID: target, items: res.Msg.GetItems()}
			}(idx, nID)
		}
		wg.Wait()

		for _, r := range results {
			if r.err != nil {
				if node.IsLocal(r.nodeID, selfID) {
					return "", fmt.Errorf("list sessions: %w", r.err)
				}
				offlineNotes = append(offlineNotes, fmt.Sprintf("%s (offline or unreachable: %v)", r.nodeID, r.err))
				continue
			}
			for _, it := range r.items {
				gathered = append(gathered, nodeSessionItem{nodeID: r.nodeID, conv: it})
			}
		}
		slices.SortStableFunc(gathered, func(a, b nodeSessionItem) int {
			return cmp.Compare(b.conv.GetUpdatedAtUnixMs(), a.conv.GetUpdatedAtUnixMs())
		})
	} else {
		targetNode := selfID
		if machineArg != "" {
			var authErr error
			targetNode, _, authErr = h.authorizeMachineTarget(ctx, caller, machineArg)
			if authErr != nil {
				return "", authErr
			}
		}
		filterNode := "local"
		if !node.IsLocal(targetNode, selfID) {
			filterNode = ""
		}
		res, err := h.store.ListConversations(ctxForNode(ctx, targetNode, selfID), connect.NewRequest(&conversationsv1.ListConversationsRequest{
			Target:          targetForNode(targetNode, selfID),
			FilterNodeId:    filterNode,
			IncludeArchived: p.IncludeArchived,
			Page:            &commonv1.PageRequest{Limit: 2000},
		}))
		if err != nil {
			return "", fmt.Errorf("list sessions: %w", err)
		}
		for _, it := range res.Msg.GetItems() {
			effNode := targetNode
			if node.IsLocal(targetNode, selfID) && !isLocalNode(it.GetNodeId(), selfID) {
				effNode = node.NormalizeID(it.GetNodeId())
			}
			gathered = append(gathered, nodeSessionItem{nodeID: effNode, conv: it})
		}
	}

	words := strings.Fields(strings.ToLower(p.Query))
	parent := strings.TrimSpace(p.ParentSessionID)
	var matched []nodeSessionItem
	for _, entry := range gathered {
		c := entry.conv
		if parent != "" && c.GetParentConversationId() != parent {
			continue
		}
		if want >= 0 && stateOf(c) != want {
			continue
		}
		hay := strings.ToLower(titleOf(c) + " " + agentName(c) + " " + c.GetId() + " " + entry.nodeID)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, entry)
		}
	}
	offlineLine := ""
	if len(offlineNotes) > 0 {
		offlineLine = "Note: skipped unreachable machines: " + strings.Join(offlineNotes, "; ") + ".\n"
	}
	if len(matched) == 0 {
		if offlineLine != "" {
			return offlineLine + "No session matches.", nil
		}
		return "No session matches.", nil
	}
	if offset >= len(matched) {
		return fmt.Sprintf("No more sessions: %d match in total.", len(matched)), nil
	}
	end := min(offset+limit, len(matched))
	now := h.now()
	var b strings.Builder
	fmt.Fprintf(&b, "%d sessions match (showing %d–%d):\n", len(matched), offset+1, end)
	for _, entry := range matched[offset:end] {
		b.WriteString(sessionLineOnNode(entry.conv, entry.nodeID, selfID, caller, now, fanOutMulti))
		b.WriteByte('\n')
	}
	if end < len(matched) {
		fmt.Fprintf(&b, "More: pass cursor %q.\n", strconv.Itoa(end))
	}
	if offlineLine != "" {
		b.WriteString(offlineLine)
	}
	b.WriteString(linkHint)
	return b.String(), nil
}
