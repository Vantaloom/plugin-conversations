package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/config"
)

// The permission mode / model / thinking effort a turn runs with are handed to the agent when the turn starts
// (runTurn); changing them in the composer while a turn runs only takes effect at the next turn.
//
//   - recordTurnSettings writes what a starting turn uses onto the conversation record (active_mode_id /
//     active_model_id / active_effort): the workbench shows a composer pick that differs from it, while the turn
//     runs, as "picked, takes effect next turn".
//   - SetNextTurnSettings holds the composer's latest picks so a turn the host starts by itself (the inbox handing
//     over interjections after a turn, a condition-triggered message) uses them too; a turn the user starts carries
//     its own picks. Any turn start spends them.

type turnSettings struct {
	modelID string
	modeID  string
	effort  string
}

// persistedNextTurn is next-turn-settings.json in acp-host's data dir: the picks survive acp-host restarting while
// the page stays open (R10 — the page does not push them again, nothing changed on its side).
type persistedNextTurn struct {
	ByConversation map[string]persistedTurnSettings `json:"byConversation"`
}

type persistedTurnSettings struct {
	ModelID string `json:"modelId,omitempty"`
	ModeID  string `json:"modeId,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

type nextTurnSettings struct {
	store *config.Store[persistedNextTurn]
}

func openNextTurnSettings(path string) (nextTurnSettings, error) {
	st, err := config.OpenStore(path, persistedNextTurn{ByConversation: map[string]persistedTurnSettings{}})
	if err != nil {
		return nextTurnSettings{}, err
	}
	return nextTurnSettings{store: st}, nil
}

func (n nextTurnSettings) set(convID string, s turnSettings) error {
	if n.store == nil {
		return errors.New("next-turn settings are not open")
	}
	_, _, err := n.store.Update(0, func(cur persistedNextTurn) (persistedNextTurn, error) {
		next := maps.Clone(cur.ByConversation)
		if next == nil {
			next = map[string]persistedTurnSettings{}
		}
		next[convID] = persistedTurnSettings{ModelID: s.modelID, ModeID: s.modeID, Effort: s.effort}
		return persistedNextTurn{ByConversation: next}, nil
	})
	return err
}

func (n nextTurnSettings) peek(convID string) (turnSettings, bool) {
	if n.store == nil {
		return turnSettings{}, false
	}
	cur, _ := n.store.Get()
	p, ok := cur.ByConversation[convID]
	return turnSettings{modelID: p.ModelID, modeID: p.ModeID, effort: p.Effort}, ok
}

// clear spends the picks (a turn started) or drops them (the conversation is being deleted). Nothing stored = no write.
func (n nextTurnSettings) clear(convID string) error {
	if _, ok := n.peek(convID); !ok {
		return nil
	}
	_, _, err := n.store.Update(0, func(cur persistedNextTurn) (persistedNextTurn, error) {
		next := maps.Clone(cur.ByConversation)
		delete(next, convID)
		return persistedNextTurn{ByConversation: next}, nil
	})
	return err
}

func (h *Handler) SetNextTurnSettings(
	_ context.Context,
	req *connect.Request[acphostv1.SetNextTurnSettingsRequest],
) (*connect.Response[acphostv1.SetNextTurnSettingsResponse], error) {
	convID := strings.TrimSpace(req.Msg.GetConversationId())
	if convID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("conversation_id is required"))
	}
	if err := h.nextTurn.set(convID, turnSettings{
		modelID: strings.TrimSpace(req.Msg.GetModelId()),
		modeID:  strings.TrimSpace(req.Msg.GetModeId()),
		effort:  strings.TrimSpace(req.Msg.GetEffort()),
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("keep the next turn's settings: %w", err))
	}
	return connect.NewResponse(&acphostv1.SetNextTurnSettingsResponse{}), nil
}

// withNextTurnSettings: the request a host-started turn copies, with the composer's latest picks laid over it.
func (h *Handler) withNextTurnSettings(convID string, req *acphostv1.StartTurnRequest) *acphostv1.StartTurnRequest {
	s, ok := h.nextTurn.peek(convID)
	if !ok || req == nil {
		return req
	}
	out := req.CloneVT()
	out.ModelId = s.modelID
	out.ModeId = s.modeID
	out.Effort = s.effort
	return out
}

// recordTurnSettings writes the settings a turn starts with onto the conversation record.
func (h *Handler) recordTurnSettings(convID string, req *acphostv1.StartTurnRequest) {
	if h.convClient == nil || strings.TrimSpace(convID) == "" {
		return
	}
	model := strings.TrimSpace(req.GetModelId())
	mode := strings.TrimSpace(req.GetModeId())
	effort := strings.TrimSpace(req.GetEffort())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := h.convClient.UpdateConversation(ctx, connect.NewRequest(&conversationsv1.UpdateConversationRequest{
		Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
		ConversationId: convID,
		ActiveModelId:  &model,
		ActiveModeId:   &mode,
		ActiveEffort:   &effort,
	})); err != nil {
		log.Printf("acp-host: record turn settings of %s: %v", convID, err)
	}
}
