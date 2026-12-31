package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
)

type handoffPolicy struct {
	rpc.DirectPolicyServiceClient
	settlements int
	receipt     *acp.DirectPolicyServiceSettleRequest
}

func (p *handoffPolicy) Plan(_ context.Context, req *connect.Request[acp.DirectPolicyServicePlanRequest]) (*connect.Response[acp.DirectPolicyServicePlanResponse], error) {
	out := &acp.DirectPolicyServicePlanResponse{InputJson: []byte("start"), SegmentId: "old"}
	if req.Msg.AfterFocus {
		out.InputJson = []byte("body")
		out.SegmentId = "new"
	} else if req.Msg.RejectionStatus != 0 {
		out.FocusJson = []byte("focus")
		out.SegmentId = "new"
	}
	return connect.NewResponse(out), nil
}

func (p *handoffPolicy) Settle(_ context.Context, req *connect.Request[acp.DirectPolicyServiceSettleRequest]) (*connect.Response[acp.DirectPolicyServiceSettleResponse], error) {
	p.receipt = req.Msg
	p.settlements++
	return connect.NewResponse(&acp.DirectPolicyServiceSettleResponse{}), nil
}

func TestDirectFocusAlwaysContinues(t *testing.T) {
	for _, mode := range []string{"empty", "rejected", "timeout", "off-topic"} {
		t.Run(mode, func(t *testing.T) {
			h := newLifecycleHandler(nil)
			h.dataDir = t.TempDir()
			policy := &handoffPolicy{}
			var sent []string
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				raw, _ := io.ReadAll(r.Body)
				sent = append(sent, r.Header.Get("session_id")+"/"+string(raw))
				status := 200
				body := ""
				switch string(raw) {
				case "start":
					status = 400
					body = "{}"
				case "focus":
					switch mode {
					case "rejected":
						status = 422
					case "timeout":
						return nil, context.DeadlineExceeded
					case "off-topic":
						body = "unrelated"
					}
				case "body":
					body = "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":13}}}\n\n"
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
			})}
			b := &directBinding{host: h, client: client, policy: policy, conversation: "parent", endpoint: "https://example.invalid"}
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+b.localKey)
			response := httptest.NewRecorder()
			b.respond(response, req)
			if strings.Join(sent, ",") != "old/start,new/focus,new/body" || strings.Contains(response.Body.String(), "unrelated") || policy.settlements != 1 || !policy.receipt.Completed || policy.receipt.InputTokens != 13 {
				t.Fatal("wrong delivery or settlement", sent, policy.settlements)
			}
		})
	}
}
