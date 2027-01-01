package service

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/llmwire"
	"vantaloom.dev/sdk/go/plugin"
)

type directRelayPolicy struct {
	rpc.DirectPolicyServiceClient
	receipt  *acp.DirectPolicyServiceSettleRequest
	rejected uint32
	input    []byte
	reason   []byte
}

func (p *directRelayPolicy) Plan(_ context.Context, request *connect.Request[acp.DirectPolicyServicePlanRequest]) (*connect.Response[acp.DirectPolicyServicePlanResponse], error) {
	if request.Msg.RejectionStatus != 0 {
		p.rejected = request.Msg.RejectionStatus
		p.reason = bytes.Clone(request.Msg.RejectionJson)
		return connect.NewResponse(&acp.DirectPolicyServicePlanResponse{}), nil
	}
	p.input = bytes.Clone(request.Msg.InputJson)
	return connect.NewResponse(&acp.DirectPolicyServicePlanResponse{
		SegmentId: "new-segment", InputJson: []byte(`{"model":"edited","stream":true}`),
	}), nil
}

func (p *directRelayPolicy) Settle(_ context.Context, request *connect.Request[acp.DirectPolicyServiceSettleRequest]) (*connect.Response[acp.DirectPolicyServiceSettleResponse], error) {
	p.receipt = request.Msg
	return connect.NewResponse(&acp.DirectPolicyServiceSettleResponse{}), nil
}

func TestManagedDirectTimingAroundDelayedCompletion(t *testing.T) {
	const privateText = "private fixture must never appear in timing logs"
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\""+privateText+"\"}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"completed_at\":1798780000.5,\"usage\":{\"input_tokens\":7,\"output_tokens\":3}}}\n\n")
	}))
	defer upstream.Close()
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	h.timings = newTimingLog(filepath.Join(h.dataDir, "timing.txt"))
	t.Cleanup(h.timings.close)
	policy := &directRelayPolicy{}
	b := &directBinding{
		host: h, policy: policy, client: upstream.Client(),
		conversation: "timing-conversation", endpoint: upstream.URL + "/v1",
		localKey: "local-only",
	}
	done := make(chan struct{})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		b.respond(w, r)
	}))
	defer relay.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, relay.URL+"/v1/responses", strings.NewReader(`{"model":"fixture","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer local-only")
	// The first SSE event reaches the client before the upstream sends completion.
	resp, err := relay.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(first, privateText) {
		t.Fatalf("first SSE event: %q, %v", first, err)
	}
	time.Sleep(220 * time.Millisecond)
	close(release)
	remaining, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(remaining), "response.completed") {
		t.Fatalf("completion SSE: %q, %v", remaining, err)
	}
	<-done
	if policy.receipt == nil || !policy.receipt.Completed {
		t.Fatal("completion was not settled")
	}
	h.timings.close()
	captured, err := os.ReadFile(h.timings.path)
	if err != nil {
		t.Fatal(err)
	}
	logs := string(captured)
	if !strings.Contains(logs, "stage=provider_completion reported_ms=1798780000500") {
		t.Fatal("provider completion timestamp missing")
	}
	stages := []string{"request_received", "policy_plan_done", "upstream_headers", "first_text", "output_item_done", "completion_observed", "policy_settle_done", "stream_eof"}
	last := -1
	for _, stage := range stages {
		index := strings.Index(logs, "stage="+stage+" ")
		if index <= last {
			t.Fatalf("missing or unordered timing stage %q in %s", stage, logs)
		}
		last = index
	}
	if strings.Contains(logs, privateText) || strings.Contains(logs, "local-only") || strings.Contains(logs, "timing-conversation") {
		t.Fatalf("timing logs contain request content or raw identifiers: %s", logs)
	}
	for _, key := range []string{"last_text_gap_ms", "read_after_text_ms"} {
		gap := regexp.MustCompile("stage=completion_observed .*" + key + `=(\d+)`).FindStringSubmatch(logs)
		if len(gap) != 2 {
			t.Fatalf("%s missing: %s", key, logs)
		}
		duration, parseErr := strconv.Atoi(gap[1])
		if parseErr != nil || duration < 150 {
			t.Fatalf("delayed completion not measured: %s", logs)
		}
	}
	if !regexp.MustCompile(`stage=completion_observed .*body_bytes=[1-9][0-9]* reads=[2-9][0-9]* max_read_ms=[1-9][0-9]* bytes_after_text=[1-9][0-9]* event_bytes=[1-9][0-9]*`).MatchString(logs) {
		t.Fatalf("missing response size and read pacing: %s", logs)
	}
}

func TestManagedDirectTimingSeparatesBrokenStreamFromRetry(t *testing.T) {
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempts.Add(1) == 1 {
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	h.timings = newTimingLog(filepath.Join(h.dataDir, "timing.txt"))
	t.Cleanup(h.timings.close)
	policy := &directRelayPolicy{}
	b := &directBinding{
		host: h, policy: policy, client: upstream.Client(),
		conversation: "retry-conversation", endpoint: upstream.URL, localKey: "test",
	}
	request := func() (aborted bool) {
		defer func() {
			if failure := recover(); failure != nil {
				if failure != http.ErrAbortHandler {
					panic(failure)
				}
				aborted = true
			}
		}()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"stream":true}`))
		req.Header.Set("Authorization", "Bearer test")
		b.respond(httptest.NewRecorder(), req)
		return false
	}
	if !request() || policy.receipt == nil || policy.receipt.Completed {
		t.Fatal("first request should settle as incomplete")
	}
	interrupted := timingID(policy.receipt.RequestId)
	if request() || !policy.receipt.Completed {
		t.Fatal("retry should settle as completed")
	}
	retry := timingID(policy.receipt.RequestId)
	h.timings.close()
	data, err := os.ReadFile(h.timings.path)
	if err != nil {
		t.Fatal(err)
	}
	if interrupted == retry ||
		!bytes.Contains(data, []byte("request="+interrupted+" stage=stream_aborted")) ||
		!bytes.Contains(data, []byte("request="+retry+" stage=completion_observed")) {
		t.Fatalf("abort and retry aren't distinguished in logs: %s", data)
	}
}

func TestManagedDirectPublishesStatusOnRetryBeforeSettlement(t *testing.T) {
	changes := make(chan struct{}, 2)
	kernel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/kernel/publish-topic" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		select {
		case changes <- struct{}{}:
		default:
			t.Error("unexpected publication")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer kernel.Close()
	h := newLifecycleHandler(nil)
	h.dataDir = t.TempDir()
	h.sessionTopic = plugin.NewTopicPublisher(plugin.RuntimeEnv{
		KernelURL: kernel.URL, PluginID: "builtin.acp", InternalToken: "test",
	}, "acp.managed", func() any { return struct{}{} })
	defer h.sessionTopic.Close()
	waitForStatus := func(phase string) {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(2 * time.Second):
			t.Fatalf("no managed status notification after %s", phase)
		}
	}

	b := &directBinding{host: h, policy: &directRelayPolicy{}}
	b.settle(&acp.DirectPolicyServiceSettleRequest{ConversationId: "test", RequestId: "interrupted"})
	waitForStatus("interruption")
	if _, err := b.plan(t.Context(), &acp.DirectPolicyServicePlanRequest{
		ConversationId: "test", RequestId: "retry",
	}); err != nil {
		t.Fatal(err)
	}
	waitForStatus("retry plan")
}

func TestManagedDirectRelaysClientIdentityAndUpstreamResponse(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			type requestSnapshot struct {
				header               http.Header
				query, body, trailer string
			}
			upstreamRequests := make(chan requestSnapshot, 1)
			complete := `data: {"type":"response.completed","response":{"usage":{"input_tokens":7,"output_tokens":3}}}` + "\n\n"
			rejection := `{"error":{"code":"denied","message":"upstream explanation"}}`
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				payload, _ := io.ReadAll(r.Body)
				upstreamRequests <- requestSnapshot{r.Header.Clone(), r.URL.RawQuery, string(payload), r.Trailer.Get("X-Client-Trailer")}
				w.Header().Add("X-Upstream-Trace", "first")
				w.Header().Add("X-Upstream-Trace", "second")
				contentType := "application/json"
				if status == http.StatusOK {
					contentType = "text/event-stream"
				}
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Trailer", "X-Upstream-Finish")
				w.Header().Set("X-Connection-Only", "discard")
				w.Header().Set("Connection", "X-Connection-Only")
				w.WriteHeader(status)
				if status == http.StatusOK {
					_, _ = io.WriteString(w, complete)
				} else {
					_, _ = io.WriteString(w, rejection)
				}
				w.Header().Set("X-Upstream-Finish", "done")
			}))
			defer upstream.Close()

			policy := &directRelayPolicy{}
			h := newLifecycleHandler(nil)
			h.dataDir = t.TempDir()
			b := &directBinding{
				host: h, client: upstream.Client(), policy: policy,
				conversation: "test", endpoint: upstream.URL + "/v1",
				localKey: "local-only", upstreamKey: "upstream-only",
			}
			request := httptest.NewRequest("POST", "/v1/responses?beta=1&beta=2", strings.NewReader(`{"stream":true}`))
			request.Header.Set("Authorization", "Bearer local-only")
			request.Header.Set("User-Agent", "codex_cli_rs/test")
			request.Header.Add("X-Client-Identity", "first")
			request.Header.Add("X-Client-Identity", "second")
			request.Header.Set("Accept-Encoding", "gzip")
			request.Header.Set("Connection", "X-Connection-Only")
			request.Header.Set("X-Connection-Only", "discard")
			request.Header.Set("Trailer", "X-Client-Trailer")
			request.Trailer = http.Header{"X-Client-Trailer": {"suffix"}}
			response := httptest.NewRecorder()
			b.respond(response, request)

			if response.Code != status || response.Body.String() != map[int]string{http.StatusForbidden: rejection, http.StatusOK: complete}[status] {
				t.Fatalf("response lost status/body: %d %q", response.Code, response.Body.String())
			}
			if !reflect.DeepEqual(response.Header().Values("X-Upstream-Trace"), []string{"first", "second"}) ||
				response.Header().Get("X-Connection-Only") != "" ||
				response.Header().Get("X-Upstream-Finish") != "done" {
				t.Fatalf("response headers/trailer changed: %v", response.Header())
			}
			arrived := <-upstreamRequests
			if arrived.header.Get("User-Agent") != "codex_cli_rs/test" ||
				!reflect.DeepEqual(arrived.header.Values("X-Client-Identity"), []string{"first", "second"}) ||
				arrived.header.Get("Authorization") != "Bearer upstream-only" ||
				arrived.header.Get("session_id") != "new-segment" ||
				arrived.header.Get("X-Connection-Only") != "" ||
				arrived.query != "beta=1&beta=2" || arrived.body != `{"model":"edited","stream":true}` || arrived.trailer != "suffix" {
				t.Fatal("request lost identity, query, or trailer")
			}
			if status == http.StatusForbidden && policy.rejected != http.StatusForbidden {
				t.Fatal("policy did not inspect rejection")
			}
			if status == http.StatusOK && (policy.receipt == nil || !policy.receipt.Completed ||
				policy.receipt.InputTokens != 7 || policy.receipt.OutputTokens != 3) {
				t.Fatal("usage receipt missing", policy.receipt)
			}
		})
	}
}

func TestManagedDirectHTTPRoundTrip(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			input := []byte(`{"stream":true,"model":"original"}`)
			payload := []byte(`{"error":{"code":"denied","message":"upstream explanation"}}`)
			contentType := "application/json"
			if status == http.StatusOK {
				payload = []byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":7,\"output_tokens\":3}}}\n\n")
				contentType = "text/event-stream"
			}
			compressed := gzipDirectFixture(t, payload)
			observed := make(chan *http.Request, 1)
			finish := make(chan struct{})
			var once sync.Once
			finishStream := func() { once.Do(func() { close(finish) }) }
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reader, err := gzip.NewReader(r.Body)
				if err != nil {
					t.Error("upstream did not receive a gzip request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				body, err := io.ReadAll(reader)
				reader.Close()
				if err != nil || string(body) != `{"model":"edited","stream":true}` {
					t.Error("upstream did not receive the edited body")
				}
				observed <- r.Clone(r.Context())
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Trailer", "X-Upstream-Finish")
				w.Header()["X-Upstream-Trace"] = []string{"first", "second"}
				w.Header()["Set-Cookie"] = []string{"theme=light", "locale=zh"}
				w.WriteHeader(status)
				middle := len(compressed) / 2
				_, _ = w.Write(compressed[:middle])
				_ = http.NewResponseController(w).Flush()
				if status == http.StatusOK {
					select {
					case <-finish:
					case <-r.Context().Done():
						return
					}
				}
				_, _ = w.Write(compressed[middle:])
				w.Header()["X-Upstream-Finish"] = []string{"first", "second"}
			}))
			defer upstream.Close()
			defer finishStream()

			policy := &directRelayPolicy{}
			h := newLifecycleHandler(nil)
			h.dataDir = t.TempDir()
			b := &directBinding{
				host: h, client: llmwire.NewRelayClient(upstream.URL, "direct"), policy: policy,
				conversation: "test", endpoint: upstream.URL + "/v1?configured=%2B", localKey: "local-only",
			}
			defer b.client.CloseIdleConnections()
			done := make(chan struct{})
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				b.respond(w, r)
			}))
			defer relay.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, "POST", relay.URL+"/v1/responses?beta=%2f&beta=2", bytes.NewReader(gzipDirectFixture(t, input)))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+b.localKey)
			request.Header.Set("User-Agent", "codex_cli_rs/test")
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Content-Encoding", "gzip")
			request.Header.Set("Accept-Encoding", "gzip")
			request.Header.Set("Expect", "100-continue")
			request.Header["X-Client-Identity"] = []string{"first", "second"}
			request.Trailer = http.Header{"X-Client-Trailer": {"prefix", "suffix"}}
			request.ContentLength = -1
			client := llmwire.NewRelayClient(relay.URL, "direct")
			defer client.CloseIdleConnections()
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			first := make([]byte, len(compressed)/2)
			_, err = io.ReadFull(response.Body, first)
			finishStream()
			if err != nil || !bytes.Equal(first, compressed[:len(first)]) {
				t.Fatalf("first bytes were changed or held until upstream completion: %v", err)
			}
			rest, err := io.ReadAll(response.Body)
			if err != nil || !bytes.Equal(append(first, rest...), compressed) {
				t.Fatalf("compressed response changed: %v", err)
			}
			if response.StatusCode != status || response.Header.Get("Content-Encoding") != "gzip" ||
				!reflect.DeepEqual(response.Header.Values("X-Upstream-Trace"), []string{"first", "second"}) ||
				!reflect.DeepEqual(response.Header.Values("Set-Cookie"), []string{"theme=light", "locale=zh"}) ||
				!reflect.DeepEqual(response.Trailer.Values("X-Upstream-Finish"), []string{"first", "second"}) {
				t.Fatal("response lost a status, header or trailer value")
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case r := <-observed:
				if r.URL.Path != "/v1/responses" || r.URL.RawQuery != "configured=%2B&beta=%2f&beta=2" ||
					r.UserAgent() != "codex_cli_rs/test" || r.Header.Get("session_id") != "new-segment" ||
					r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Accept-Encoding") != "gzip" ||
					r.Header.Get("Expect") != "100-continue" ||
					!reflect.DeepEqual(r.Header.Values("X-Client-Identity"), []string{"first", "second"}) ||
					!reflect.DeepEqual(r.Trailer.Values("X-Client-Trailer"), []string{"prefix", "suffix"}) {
					t.Fatal("upstream request lost a query, header or trailer value")
				}
			default:
				t.Fatal("no upstream request received")
			}
			if !bytes.Equal(policy.input, input) {
				t.Fatal("policy did not inspect decoded client request")
			}
			if status == http.StatusForbidden && (policy.rejected != uint32(status) || !bytes.Equal(policy.reason, payload)) {
				t.Fatal("policy did not inspect intact rejection")
			}
			if status == http.StatusOK && (policy.receipt == nil || !policy.receipt.Completed || policy.receipt.InputTokens != 7 || policy.receipt.OutputTokens != 3) {
				t.Fatal("compressed stream did not settle usage")
			}
		})
	}
}

func gzipDirectFixture(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err := writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestManagedDirectRelaysRejectionsOutsideInspectionLimit(t *testing.T) {
	for _, tc := range []struct {
		name, encoding string
		payload        []byte
	}{
		{"large chunked response", "", bytes.Repeat([]byte("data"), 64<<10)},
		{"unsupported encoding", "br", []byte("opaque representation")},
		{"invalid gzip", "gzip", []byte("invalid compressed frame")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := &directRelayPolicy{}
			h := newLifecycleHandler(nil)
			h.dataDir = t.TempDir()
			b := &directBinding{host: h, policy: policy, endpoint: "https://example.invalid"}
			b.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusForbidden, ContentLength: -1,
					Header: http.Header{"Content-Encoding": {tc.encoding}},
					Body:   io.NopCloser(bytes.NewReader(tc.payload)),
				}, nil
			})}
			request := httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{}"))
			request.Header.Set("Authorization", "Bearer "+b.localKey)
			response := httptest.NewRecorder()
			b.respond(response, request)
			if response.Code != http.StatusForbidden || policy.rejected != 0 ||
				response.Header().Get("Content-Encoding") != tc.encoding || !bytes.Equal(response.Body.Bytes(), tc.payload) {
				t.Fatal("uninspectable upstream rejection was modified")
			}
		})
	}
}
