package service

import (
	"context"
	"encoding/json"
	"sort"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
)

// What every live session is waiting on the user for — permission requests (permission_broker.go) and questions
// (elicitation.go) — as the conversation events that show them. The workbench's inbox, the parent conversation's
// input card and the sidebar read this list (topic acp-host.pending-inputs on this machine, the RPC for other
// machines) instead of scanning conversations.

const pendingInputsTopic = "acp-host.pending-inputs"

func (h *Handler) pendingInputs() []*harnessv1.PendingUserInput {
	type route struct {
		approvalID string
		sess       *managedACPSession
	}
	h.approvalMu.RLock()
	routes := make([]route, 0, len(h.approvalIndex))
	for id, s := range h.approvalIndex {
		routes = append(routes, route{id, s})
	}
	h.approvalMu.RUnlock()

	out := make([]*harnessv1.PendingUserInput, 0, len(routes))
	for _, r := range routes {
		r.sess.mu.Lock()
		pa := r.sess.approvals[r.approvalID]
		if pa != nil {
			payload, _ := json.Marshal(pa.payload)
			out = append(out, &harnessv1.PendingUserInput{
				ConversationId:  pa.conversationID,
				EventId:         pa.eventID,
				Kind:            "approval",
				Title:           pa.title,
				Status:          "pending",
				PayloadJson:     string(payload),
				CreatedAtUnixMs: pa.createdAtUnixMs,
			})
		}
		r.sess.mu.Unlock()
	}

	h.elicitations.mu.Lock()
	for _, pe := range h.elicitations.items {
		if !pe.waiting() { // resolved, but the final conversation patch may still be in flight
			continue
		}
		out = append(out, &harnessv1.PendingUserInput{
			ConversationId:  pe.sess.conversationID,
			EventId:         pe.eventID,
			Kind:            "question",
			Title:           pe.title,
			Status:          "running",
			PayloadJson:     pe.payload("pending", nil),
			CreatedAtUnixMs: pe.createdAtUnixMs,
		})
	}
	h.elicitations.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].GetCreatedAtUnixMs() != out[j].GetCreatedAtUnixMs() {
			return out[i].GetCreatedAtUnixMs() < out[j].GetCreatedAtUnixMs()
		}
		return out[i].GetEventId() < out[j].GetEventId()
	})
	return out
}

// pendingInputsSnapshot is the topic payload (protojson of PendingUserInputs).
func (h *Handler) pendingInputsSnapshot() any {
	b, err := protojson.Marshal(&harnessv1.PendingUserInputs{Inputs: h.pendingInputs()})
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(b)
}

func (h *Handler) markPendingChanged() {
	if h.pendingTopic != nil {
		h.pendingTopic.Mark()
	}
}

// awaitsUser: the session still waits on the user for something other than the elicitation exceptID (a permission
// request or another question). Decides the conversation's pending flag when one of them is settled, so answering a
// question does not clear the flag of a permission request still waiting, and the other way round.
func (s *managedACPSession) awaitsUser(exceptElicitationID string) bool {
	s.mu.Lock()
	approvals := len(s.approvals)
	s.mu.Unlock()
	if approvals > 0 {
		return true
	}
	for _, pe := range s.host.elicitations.forSession(s) {
		if pe.id != exceptElicitationID && pe.waiting() {
			return true
		}
	}
	return false
}

func (h *Handler) ListPendingInputs(
	_ context.Context,
	_ *connect.Request[acphostv1.ListPendingInputsRequest],
) (*connect.Response[acphostv1.ListPendingInputsResponse], error) {
	return connect.NewResponse(&acphostv1.ListPendingInputsResponse{Inputs: h.pendingInputs()}), nil
}
