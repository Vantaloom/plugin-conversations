package service

import (
	"context"
	"encoding/json"
	"sort"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
)

// The approvals waiting for the user, as the conversation events that show them. The workbench's inbox and the
// parent conversation's input card read this list (topic harness.pending-approvals on this machine; the RPC for
// other machines) instead of scanning conversations.

const pendingApprovalsTopic = "harness.pending-approvals"

// pendingInputs lists the approvals that have a conversation event (the ones the user can see and answer).
func (h *Handler) pendingInputs() []*harnessv1.PendingUserInput {
	h.approvalMu.Lock()
	out := make([]*harnessv1.PendingUserInput, 0, len(h.approvals))
	for _, pa := range h.approvals {
		if pa.conversationID == "" || !pa.shown {
			continue
		}
		out = append(out, &harnessv1.PendingUserInput{
			ConversationId:  pa.conversationID,
			EventId:         pa.eventID,
			Kind:            "approval",
			Title:           pa.title,
			Detail:          clampPendingDetail(pa.detail),
			Status:          "pending",
			PayloadJson:     pa.payloadJSON,
			CreatedAtUnixMs: pa.createdAtUnixMs,
		})
	}
	h.approvalMu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetCreatedAtUnixMs() != out[j].GetCreatedAtUnixMs() {
			return out[i].GetCreatedAtUnixMs() < out[j].GetCreatedAtUnixMs()
		}
		return out[i].GetEventId() < out[j].GetEventId()
	})
	return out
}

// maxPendingDetailBytes caps an approval's detail (the raw tool arguments) in the list: the card shows the command or
// the summary; the full arguments stay in the conversation event. Keeps the topic snapshot small.
const maxPendingDetailBytes = 8 << 10

func clampPendingDetail(detail string) string {
	if len(detail) <= maxPendingDetailBytes {
		return detail
	}
	cut := maxPendingDetailBytes
	for cut > 0 && !utf8.RuneStart(detail[cut]) {
		cut--
	}
	return detail[:cut] + "…"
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

func (h *Handler) ListPendingApprovals(
	_ context.Context,
	_ *connect.Request[harnessv1.ListPendingApprovalsRequest],
) (*connect.Response[harnessv1.ListPendingApprovalsResponse], error) {
	return connect.NewResponse(&harnessv1.ListPendingApprovalsResponse{Inputs: h.pendingInputs()}), nil
}
