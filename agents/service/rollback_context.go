package service

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/acp"
)

// Rolling back the context: the conversation is cut at a round inside `plugins/conversations` (single source of truth).
// If the live ACP agent advertises native `session/rollback` and handles the rollback in-place (preserving live process
// and prompt cache), we keep it alive; otherwise we end the stale process so the next turn rebuilds cleanly from
// `plugins/conversations`. Files are not touched here.

var errRollbackWhileRunning = errors.New("the agent is working in this conversation; stop it before rolling back")

func (h *Handler) convMutationLock(convID string) *sync.Mutex {
	h.convMutationMu.Lock()
	defer h.convMutationMu.Unlock()
	if h.convMutationLocks == nil {
		h.convMutationLocks = make(map[string]*sync.Mutex)
	}
	lk, ok := h.convMutationLocks[convID]
	if !ok {
		lk = &sync.Mutex{}
		h.convMutationLocks[convID] = lk
	}
	return lk
}

func (h *Handler) RollbackContext(
	ctx context.Context,
	req *connect.Request[acphostv1.RollbackContextRequest],
) (*connect.Response[acphostv1.RollbackContextResponse], error) {
	if req.Msg.Action != "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("use ManageRollback"))
	}
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	roundID := strings.TrimSpace(req.Msg.GetRoundId())
	inclusive := req.Msg.GetInclusive()
	if convID == "" || roundID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id and round_id are required"))
	}
	if h.convClient == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("conversations service is unavailable"))
	}

	// Hold the per-conversation mutation lock across busy-check, timeline truncation, and live-session rollback
	// so no concurrent StartTurn can slip in between (closes the TOCTOU window).
	lk := h.convMutationLock(convID)
	lk.Lock()
	defer lk.Unlock()

	if h.conversationBusy(convID) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errRollbackWhileRunning)
	}

	preRoundIDs, err := h.listConversationRoundIDs(ctx, convID)
	if err != nil {
		return nil, err
	}

	truncRes, err := h.convClient.TruncateAfterRound(ctx, connect.NewRequest(&conversationsv1.TruncateAfterRoundRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		RoundId:        roundID,
		Inclusive:      inclusive,
	}))
	if err != nil {
		return nil, err
	}

	keptRoundIDs, remainingRounds, droppedTurns := computeRollbackCounts(preRoundIDs, roundID, inclusive, truncRes)
	if h.rollBackLiveSession(ctx, convID, acp.SessionRollbackParams{
		RoundID:         roundID,
		Inclusive:       inclusive,
		RemainingRounds: remainingRounds,
		DroppedTurns:    droppedTurns,
		KeptRoundIDs:    keptRoundIDs,
	}) {
		return connect.NewResponse(&acphostv1.RollbackContextResponse{SessionClosed: false}), nil
	}

	return connect.NewResponse(&acphostv1.RollbackContextResponse{SessionClosed: h.restartAfterRollback(convID)}), nil
}

// restartAfterRollback ends the agent process whose context holds what was rolled back; the next turn starts one from
// the conversation as it is now.
func (h *Handler) restartAfterRollback(convID string) bool {
	closed := h.dropSessionForRestart(convID, restartForRollback)
	h.forgetContextUsage(convID)
	return closed
}

// rollBackLiveSession has the live agent take the rounds back itself, so its process and its context stay. false: it
// has none, or cannot go back there, and starts over from the conversation.
func (h *Handler) rollBackLiveSession(ctx context.Context, convID string, params acp.SessionRollbackParams) bool {
	h.sessMu.Lock()
	sess := h.sessions[convID]
	h.sessMu.Unlock()
	if sess == nil || sess.peer == nil || !sess.agentCaps.SupportsRollback() {
		return false
	}
	sess.mu.Lock()
	sid := sess.acpSessionID
	sess.mu.Unlock()
	if strings.TrimSpace(sid) == "" {
		return false
	}
	kept := params.KeptRoundIDs
	params = sess.wireRollback(params)
	params.SessionID = sid
	rbCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var res acp.SessionRollbackResult
	if err := sess.peer.Call(rbCtx, acp.MethodSessionRollback, params, &res); err != nil {
		log.Printf("[acp-host] %s: the agent could not roll back by itself, restarting it: %v", convID, err)
		return false
	}
	if !res.Handled {
		return false
	}
	sess.forgetPrompts(kept)
	sess.forgetMeasuredContextUsage()
	return true
}

func (h *Handler) listConversationRoundIDs(ctx context.Context, convID string) ([]string, error) {
	var ids []string
	err := h.eachRoundBackward(ctx, convID, func(rs *conversationsv1.RoundSummary) (bool, error) {
		if id := strings.TrimSpace(rs.GetRoundId()); id != "" {
			ids = append(ids, id)
		}
		return true, nil
	})
	slices.Reverse(ids)
	return ids, err
}

func computeRollbackCounts(
	preRoundIDs []string,
	roundID string,
	inclusive bool,
	truncRes *connect.Response[conversationsv1.TruncateAfterRoundResponse],
) (kept []string, remaining int, dropped int) {
	if len(preRoundIDs) > 0 {
		if idx := slices.Index(preRoundIDs, roundID); idx >= 0 {
			cut := idx
			if !inclusive {
				cut = idx + 1
			}
			kept = slices.Clone(preRoundIDs[:cut])
			remaining = len(kept)
			dropped = len(preRoundIDs) - remaining
			return kept, remaining, dropped
		}
	}
	if truncRes != nil && truncRes.Msg != nil && truncRes.Msg.GetConversation() != nil {
		remaining = int(truncRes.Msg.GetConversation().GetRoundCount())
		if len(preRoundIDs) > remaining {
			dropped = len(preRoundIDs) - remaining
		}
	}
	return kept, remaining, dropped
}

// dropSession ends the conversation's live agent process (its context is stale); reports whether there was one.
func (h *Handler) dropSession(convID string) bool {
	return h.dropSessionForRestart(convID, "")
}

func (h *Handler) dropSessionForRestart(convID, why string) bool {
	h.sessMu.Lock()
	sess := h.sessions[convID]
	if sess != nil {
		sess.superseded.Store(true)
		delete(h.sessions, convID)
	}
	h.sessMu.Unlock()
	if sess == nil {
		return false
	}
	if why == "" {
		go sess.closeNow()
	} else {
		go h.closeForRestart(sess, why)
	}
	return true
}
