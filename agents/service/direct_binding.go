package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	kernel "vantaloom.dev/proto/gen/vantaloom/kernel/v1"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	rpc "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	conv "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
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
	b.client = newDirectHTTPClient(endpoint, proxy)
	b.policy = rpc.NewDirectPolicyServiceClient(h.env.CapabilityClient(capability), h.env.KernelURL, transport.DefaultConnectOptions()...)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/responses", b.respond)
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = b.server.Serve(ln) }()
	return nil
}

func (b *directBinding) plan(ctx context.Context, q *acp.DirectPolicyServicePlanRequest) (*acp.DirectPolicyServicePlanResponse, error) {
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
		return nil, err
	}
	return reply.Msg, nil
}

func (b *directBinding) focus(ctx context.Context, source directRequestMetadata, plan *acp.DirectPolicyServicePlanResponse) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := b.send(ctx, source.forGeneratedRequest(), plan.FocusJson, plan.SegmentId)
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
	encoded := http.MaxBytesReader(w, r.Body, directRequestLimit)
	defer encoded.Close()
	decoded, err := directDecodedBody(encoded, strings.Join(r.Header.Values("Content-Encoding"), ","))
	if errors.Is(err, errDirectEncoding) {
		http.Error(w, "unsupported Responses content encoding", http.StatusUnsupportedMediaType)
		return
	}
	if err != nil {
		http.Error(w, "invalid Responses input", http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(decoded, directRequestLimit+1))
	decoded.Close()
	if err != nil || len(raw) > directRequestLimit || !json.Valid(raw) {
		http.Error(w, "invalid Responses input", 400)
		return
	}
	// Some decoders reach their end marker before net/http reads the trailers.
	if _, err := io.Copy(io.Discard, encoded); err != nil {
		http.Error(w, "invalid Responses input", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	source := directRequestMetadataFrom(r)
	q := &acp.DirectPolicyServicePlanRequest{ConversationId: b.conversation, RequestId: rand.Text(), RuntimeId: b.runtime, Endpoint: b.endpoint, InputJson: raw}
	plan, err := b.plan(ctx, q)
	if err != nil {
		http.Error(w, "直连策略拒绝请求："+err.Error(), 422)
		return
	}
	for _, job := range plan.Background {
		b.enqueueBackground(source.forGeneratedRequest(), job)
	}
	receipt := &acp.DirectPolicyServiceSettleRequest{ConversationId: b.conversation, RequestId: q.RequestId, SegmentId: plan.SegmentId}
	settled := false
	defer func() {
		if !settled {
			b.settle(receipt)
		}
	}()
	for {
		resp, err := b.send(ctx, source, plan.InputJson, plan.SegmentId)
		if err != nil {
			http.Error(w, "上游连接中断，提交结果待核实", 502)
			return
		}
		body := &directResponseBody{Reader: resp.Body}
		mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			defer resp.Body.Close()
			relayDirectResponse(w, resp, body, func(data []byte) {
				if recordDirectCompletion(receipt, data) {
					b.settle(receipt)
					settled = true
				}
			})
			return
		case resp.StatusCode < 400 || q.RejectionStatus != 0 || resp.ContentLength > directRejectionLimit || mediaType == "text/event-stream":
			defer resp.Body.Close()
			relayDirectResponse(w, resp, body, nil)
			return
		}
		prefix, readErr := io.ReadAll(io.LimitReader(body, directRejectionLimit+1))
		if readErr == nil {
			if rejection, ok := inspectDirectRejection(prefix, directResponseEncoding(resp)); ok {
				q.RejectionStatus = uint32(resp.StatusCode)
				q.RejectionJson = rejection
				plan, err = b.plan(ctx, q)
			}
		}
		if q.RejectionStatus == 0 || err != nil || len(plan.FocusJson) == 0 {
			defer resp.Body.Close()
			relayDirectResponse(w, resp, io.MultiReader(bytes.NewReader(prefix), body), nil)
			return
		}
		resp.Body.Close()
		receipt.SegmentId = plan.SegmentId
		receipt.FocusResult = b.focus(ctx, source, plan)
		q.AfterFocus = true
		plan, err = b.plan(ctx, q)
		if err != nil || ctx.Err() != nil || plan.SegmentId != receipt.SegmentId {
			http.Error(w, "交接正文待恢复", 409)
			return
		}
	}
}

func recordDirectCompletion(receipt *acp.DirectPolicyServiceSettleRequest, data []byte) bool {
	if receipt.Completed {
		return false
	}
	var event struct {
		Type     string `json:"type"`
		Response struct {
			Usage struct {
				Input  uint64 `json:"input_tokens"`
				Output uint64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &event) != nil || event.Type != "response.completed" {
		return false
	}
	receipt.Completed = true
	receipt.InputTokens = event.Response.Usage.Input
	receipt.OutputTokens = event.Response.Usage.Output
	return true
}

func (b *directBinding) settle(receipt *acp.DirectPolicyServiceSettleRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer b.host.markManaged()
	res, err := b.policy.Settle(ctx, connect.NewRequest(receipt))
	if err != nil {
		log.Print("[acp-host] direct response settlement unconfirmed")
		return
	}
	if res.Msg.TimelineNotice == "" {
		return
	}
	_, _, round := b.host.activeTurnInfo(b.conversation)
	b.host.appendConvEvent(b.conversation, &conv.ConversationEventItem{
		Id: "handoff-" + receipt.SegmentId, RoundId: round, Kind: "system-note", Status: "done", Title: res.Msg.TimelineNotice, CreatedAtUnixMs: time.Now().UnixMilli(),
	}, res.Msg.TimelineNotice)
}
