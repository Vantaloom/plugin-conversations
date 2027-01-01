package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	kernel "vantaloom.dev/proto/gen/vantaloom/kernel/v1"
	"vantaloom.dev/proto/gen/vantaloom/kernel/v1/kernelv1connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/llmwire"
)

type directPlugins struct {
	kernelv1connect.KernelTransportServiceClient
	provider *kernel.PluginStateSummary
}

func (d directPlugins) ListPlugins(context.Context, *connect.Request[kernel.ListPluginsRequest]) (*connect.Response[kernel.ListPluginsResponse], error) {
	return connect.NewResponse(&kernel.ListPluginsResponse{Plugins: []*kernel.PluginStateSummary{d.provider}}), nil
}

func TestSelectedDirectProvider(t *testing.T) {
	const endpoint = "https://example.invalid/v1"
	for _, id := range []string{"private.example", "official.example"} {
		t.Run(id, func(t *testing.T) {
			entry := &kernel.PluginContribution{Point: "acp.direct.codex", Id: endpoint, Protocol: 1, Operations: []string{"responses", "batch"}}
			plugin := &kernel.PluginStateSummary{PluginId: id, Enabled: true, Provides: []string{"acp.direct." + id}, Contributions: []*kernel.PluginContribution{entry}}
			h := &Handler{dataDir: t.TempDir(), kernelClient: directPlugins{provider: plugin}}
			open := func(url string) error {
				b := &directBinding{}
				defer b.close()
				err := h.openDirect(t.Context(), b, "session", id, "codex", url, "", "")
				if err == nil && b.prefix != "example" {
					t.Fatalf("unexpected tool prefix %q", b.prefix)
				}
				return err
			}
			if err := open(endpoint); err != nil {
				t.Fatal(err)
			}
			if open(endpoint+"/other") == nil {
				t.Fatal("accepted unregistered address")
			}
			plugin.PluginId = "another.example"
			if open(endpoint) == nil {
				t.Fatal("accepted a different provider")
			}
		})
	}
}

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

type backgroundPolicy struct {
	rpc.DirectPolicyServiceClient
	received chan string
}

func (p *backgroundPolicy) Background(_ context.Context, req *connect.Request[acp.DirectPolicyServiceBackgroundRequest]) (*connect.Response[acp.DirectPolicyServiceBackgroundResponse], error) {
	p.received <- req.Msg.Id
	return connect.NewResponse(&acp.DirectPolicyServiceBackgroundResponse{}), nil
}

func TestBackgroundCancellationAndOverflow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &Handler{batchContext: ctx}
	policy := &backgroundPolicy{received: make(chan string, 32)}
	started := make(chan struct{}, 32)
	b := &directBinding{host: h, policy: policy, conversation: "source", runtime: "one", endpoint: "https://example.invalid"}
	b.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		return nil, context.Canceled
	})}
	for i := range 17 {
		b.enqueueBackground(llmwire.RelaySource{}, &acp.DirectBackgroundJob{Id: fmt.Sprint(i)})
	}
	b.enqueueBackground(llmwire.RelaySource{}, &acp.DirectBackgroundJob{Id: "0"})
	deadline := time.After(5 * time.Second)
	select {
	case <-started:
	case <-deadline:
		t.Fatal("first job never started")
	}
	select {
	case id := <-policy.received:
		if id != "16" {
			t.Fatalf("unexpected overflow or duplicate %s", id)
		}
	case <-deadline:
		t.Fatal("overflow did not return to policy")
	}
	cancel()
	seen := map[string]bool{}
	for len(seen) < 16 {
		select {
		case id := <-policy.received:
			if seen[id] || id == "16" {
				t.Fatal("duplicate receipt", id)
			}
			seen[id] = true
		case <-deadline:
			t.Fatal("missing cancellation receipts", len(seen))
		}
	}
	if len(started) != 0 {
		t.Fatal("sent queued work after shutdown")
	}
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
				if r.UserAgent() != "codex_cli_rs/test" || (r.Header.Get("Idempotency-Key") == "original-operation") != (string(raw) != "focus") {
					t.Error("handoff changed client identity or shared the original operation with the focus request")
				}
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
				contentType := "application/json"
				if status == http.StatusOK {
					contentType = "text/event-stream"
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {contentType}}}, nil
			})}
			b := &directBinding{host: h, client: client, policy: policy, conversation: "parent", endpoint: "https://example.invalid"}
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+b.localKey)
			req.Header.Set("User-Agent", "codex_cli_rs/test")
			req.Header.Set("Idempotency-Key", "original-operation")
			response := httptest.NewRecorder()
			b.respond(response, req)
			if strings.Join(sent, ",") != "old/start,new/focus,new/body" || strings.Contains(response.Body.String(), "unrelated") || policy.settlements != 1 || !policy.receipt.Completed || policy.receipt.InputTokens != 13 {
				t.Fatal("wrong delivery or settlement", sent, policy.settlements)
			}
		})
	}
}
