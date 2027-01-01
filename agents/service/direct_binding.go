package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	kernel "vantaloom.dev/proto/gen/vantaloom/kernel/v1"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/sdk/go/llmwire"
	"vantaloom.dev/sdk/go/transport"
)

const policyEnv = "VTL_ACP_DIRECT_POLICY"

// A single launch owns this loopback endpoint. The policy plugin never receives transport headers.
type directBinding struct {
	host                                                       *Handler
	url, localKey, prefix, conversation, endpoint, upstreamKey string
	server                                                     *http.Server
	client                                                     *http.Client
	policy                                                     rpc.DirectPolicyServiceClient
	runtime                                                    string
	active                                                     atomic.Bool
	textOnly, nativeSearch                                     bool
}

func (b *directBinding) close() {
	if b.server != nil {
		_ = b.server.Close()
	}
	if b.client != nil {
		b.client.CloseIdleConnections()
	}
}

func (h *Handler) openDirect(ctx context.Context, b *directBinding, id, provider, base, endpoint, key, proxy string) error {
	if h.kernelClient == nil || id == "" || provider == "" || !strings.HasPrefix(endpoint, "https://") {
		return errors.New("无效的托管直连配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := h.kernelClient.ListPlugins(ctx, connect.NewRequest(&kernel.ListPluginsRequest{}))
	if err != nil {
		return err
	}
	capability := "acp.direct." + provider
	allowed := false
	for _, item := range res.Msg.Plugins {
		if !item.Enabled || item.Problem != "" || len(item.OffNeeds) > 0 || !slices.Contains(item.Provides, capability) {
			continue
		}
		if item.PluginId != provider {
			return errors.New("直连策略提供者冲突")
		}
		for _, entry := range item.Contributions {
			if entry.GetPoint() == "acp.direct."+base && entry.Id == endpoint && entry.Protocol == 1 && slices.Contains(entry.Operations, "responses") {
				allowed = true
				b.textOnly = slices.Contains(entry.Operations, "text-only")
				b.nativeSearch = slices.Contains(entry.Operations, "native-search")
				if slices.Contains(entry.Operations, "batch") {
					// 工具名使用插件的名称部分，路由与会话始终保留完整提供者 ID。
					name := provider[strings.LastIndexByte(provider, '.')+1:]
					if name == "" {
						return errors.New("无效的批量工具名称")
					}
					b.prefix = name
				}
			}
		}
	}
	if !allowed {
		return errors.New("目标机器缺少已启用且兼容的直连策略，或渠道地址已变更")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	b.url = "http://" + ln.Addr().String() + "/v1"
	b.localKey = rand.Text()
	if err := h.registerManaged(id, provider); err != nil {
		ln.Close()
		return err
	}
	b.host, b.conversation, b.endpoint, b.upstreamKey = h, id, endpoint, key
	b.client = llmwire.NewRelayClient(endpoint, proxy)
	b.policy = rpc.NewDirectPolicyServiceClient(h.env.CapabilityClient(capability), h.env.KernelURL, transport.DefaultConnectOptions()...)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/responses", b.respond)
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = b.server.Serve(ln) }()
	return nil
}

func (b *directBinding) plan(ctx context.Context, q *acp.DirectPolicyServicePlanRequest) (*acp.DirectPolicyServicePlanResponse, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q.ActiveChildren = nil
	for _, child := range b.host.managedChildren(q.ConversationId) {
		b.host.subagents.mu.Lock()
		status := child.status
		b.host.subagents.mu.Unlock()
		if !subagentEnded(status) {
			q.ActiveChildren = append(q.ActiveChildren, child.childID+" batch="+child.parentEventID+" "+status)
		}
	}
	if store, err := b.host.managedStore(q.ConversationId, false); err == nil {
		state, _ := store.Get()
		for _, mail := range state.Mail {
			if mail.State == "pending" || mail.State == "unknown" {
				q.ActiveChildren = append(q.ActiveChildren, mail.Target+" "+mail.ID+" "+mail.State)
			}
		}
	}
	reply, err := b.policy.Plan(ctx, connect.NewRequest(q))
	if err != nil {
		b.logDirectTiming(q.RequestId, "policy_plan_failed", started)
		return nil, err
	}
	b.host.markManaged()
	b.logDirectTiming(q.RequestId, "policy_plan_done", started)
	return reply.Msg, nil
}

func (b *directBinding) focus(ctx context.Context, source llmwire.RelaySource, plan *acp.DirectPolicyServicePlanResponse) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := b.send(ctx, source.Derived(), plan.FocusJson, plan.SegmentId)
	if err != nil {
		return "interrupted"
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "interrupted"
	}
	return fmt.Sprint(resp.StatusCode)
}

func (b *directBinding) respond(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.localKey)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if !b.active.CompareAndSwap(false, true) {
		http.Error(w, "session busy", 409)
		return
	}
	defer b.active.Store(false)
	started := time.Now()
	_, raw, err := llmwire.ReadRelayBody(w, r)
	if errors.Is(err, llmwire.ErrRelayEncoding) {
		http.Error(w, "unsupported Responses content encoding", http.StatusUnsupportedMediaType)
		return
	}
	if err != nil || !json.Valid(raw) {
		http.Error(w, "invalid Responses input", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	source := llmwire.CaptureRelaySource(r)
	q := &acp.DirectPolicyServicePlanRequest{ConversationId: b.conversation, RequestId: rand.Text(), RuntimeId: b.runtime, Endpoint: b.endpoint, InputJson: raw}
	_, _, round := b.host.activeTurnInfo(b.conversation)
	b.host.timings.record("conversation=%s round=%s request=%s stage=request_received elapsed_ms=%d",
		timingID(b.conversation), timingID(round), timingID(q.RequestId), time.Since(started).Milliseconds())
	plan, err := b.plan(ctx, q)
	if err != nil {
		b.host.env.ReportError("acp.policy.plan", err)
		http.Error(w, "直连策略拒绝请求："+err.Error(), 422)
		return
	}
	for _, job := range plan.Background {
		b.enqueueBackground(source.Derived(), job)
	}
	receipt := &acp.DirectPolicyServiceSettleRequest{ConversationId: b.conversation, RequestId: q.RequestId, SegmentId: plan.SegmentId}
	settled := false
	defer func() {
		if !settled {
			b.settle(receipt)
		}
	}()
	for {
		networkStarted := time.Now()
		resp, err := b.send(ctx, source, plan.InputJson, plan.SegmentId)
		if err != nil {
			b.host.env.ReportError("acp.upstream.send", err)
			b.logDirectTiming(q.RequestId, "upstream_request_failed", networkStarted)
			http.Error(w, "上游连接中断，提交结果待核实", 502)
			return
		}
		b.host.timings.record("conversation=%s request=%s stage=upstream_headers elapsed_ms=%d status=%d",
			timingID(q.ConversationId), timingID(q.RequestId), time.Since(networkStarted).Milliseconds(), resp.StatusCode)
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			defer resp.Body.Close()
			stream := &directStreamTiming{ReadCloser: resp.Body, started: time.Now()}
			resp.Body = stream
			defer stream.finish(b, receipt)
			llmwire.RelayResponse(&timedRelayWriter{ResponseWriter: w, stream: stream}, resp, func(data []byte) {
				if stream.observe(b, receipt, data) {
					b.settle(receipt)
					settled = true
				}
			})
			stream.returned = true
			return
		case resp.StatusCode < 400 || q.RejectionStatus != 0:
			defer resp.Body.Close()
			llmwire.RelayResponse(w, resp, nil)
			return
		}
		if rejection := llmwire.InspectRelayRejection(resp); rejection != nil {
			q.RejectionStatus = uint32(resp.StatusCode)
			q.RejectionJson = rejection
			plan, err = b.plan(ctx, q)
		}
		if q.RejectionStatus == 0 || err != nil || len(plan.FocusJson) == 0 {
			defer resp.Body.Close()
			llmwire.RelayResponse(w, resp, nil)
			return
		}
		resp.Body.Close()
		receipt.SegmentId = plan.SegmentId
		focusStarted := time.Now()
		receipt.FocusResult = b.focus(ctx, source, plan)
		b.logDirectTiming(q.RequestId, "handoff_focus_returned", focusStarted)
		q.AfterFocus = true
		plan, err = b.plan(ctx, q)
		if err != nil || ctx.Err() != nil || plan.SegmentId != receipt.SegmentId {
			http.Error(w, "交接正文待恢复", 409)
			return
		}
	}
}

func (stream *directStreamTiming) observe(b *directBinding, receipt *acp.DirectPolicyServiceSettleRequest, data []byte) bool {
	if receipt.Completed {
		return false
	}
	var event struct {
		Type     string `json:"type"`
		Response struct {
			CompletedAt json.RawMessage `json:"completed_at"`
			Usage       struct {
				Input  uint64 `json:"input_tokens"`
				Output uint64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &event) != nil {
		return false
	}
	switch event.Type {
	case "response.output_text.delta":
		first := stream.lastText.IsZero()
		stream.lastText = time.Now()
		stream.readAtText = stream.readWait
		stream.writeAtText = stream.writeWait
		stream.bytesAtText = stream.bytesRead
		if first {
			stream.log(b, receipt.RequestId, "first_text", len(data))
		}
	case "response.output_item.done":
		stream.log(b, receipt.RequestId, "output_item_done", len(data))
	case "response.completed":
		receipt.Completed = true
		receipt.InputTokens = event.Response.Usage.Input
		receipt.OutputTokens = event.Response.Usage.Output
		stream.log(b, receipt.RequestId, "completion_observed", len(data))
		// Optional provider clock, in Unix seconds. A missing or incompatible
		// timestamp cannot interfere with the completion receipt.
		var completedAt float64
		if len(event.Response.CompletedAt) > 0 && json.Unmarshal(event.Response.CompletedAt, &completedAt) == nil && completedAt > 0 && completedAt < 1e10 {
			b.host.timings.record("conversation=%s request=%s stage=provider_completion reported_ms=%d",
				timingID(b.conversation), timingID(receipt.RequestId), int64(completedAt*1000))
		}
		return true
	}
	return false
}

func (b *directBinding) settle(receipt *acp.DirectPolicyServiceSettleRequest) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer b.host.markManaged()
	res, err := b.policy.Settle(ctx, connect.NewRequest(receipt))
	if err != nil {
		b.host.env.ReportError("acp.policy.settle", err)
		b.logDirectTiming(receipt.RequestId, "policy_settle_failed", started)
		log.Print("[acp-host] direct response settlement unconfirmed")
		return
	}
	b.host.timings.record("conversation=%s request=%s stage=policy_settle_done elapsed_ms=%d completed=%t",
		timingID(b.conversation), timingID(receipt.RequestId), time.Since(started).Milliseconds(), receipt.Completed)
	if res.Msg.TimelineNotice == "" {
		return
	}
	_, _, round := b.host.activeTurnInfo(b.conversation)
	b.host.appendConvEvent(b.conversation, &conv.ConversationEventItem{
		Id: "handoff-" + receipt.SegmentId, RoundId: round, Kind: "system-note", Status: "done", Title: res.Msg.TimelineNotice, CreatedAtUnixMs: time.Now().UnixMilli(),
	}, res.Msg.TimelineNotice)
}

func (b *directBinding) send(ctx context.Context, source llmwire.RelaySource, body []byte, segment string) (*http.Response, error) {
	target, err := url.JoinPath(b.endpoint, "responses")
	if err != nil {
		return nil, err
	}
	req, err := source.Request(ctx, http.MethodPost, target, body, true)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.upstreamKey)
	req.Header.Set("session_id", segment)
	req.Trailer.Del("session_id")
	return b.client.Do(req)
}
