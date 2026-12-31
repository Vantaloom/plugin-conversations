package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"time"

	"connectrpc.com/connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/llmwire"
)

// Background requests are serialized per runtime and never enter the user's
// conversation, workspace, approval flow or tool executor.
type backgroundWork struct {
	binding *directBinding
	job     *acp.DirectBackgroundJob
}

func (b *directBinding) enqueueBackground(job *acp.DirectBackgroundJob) {
	if job == nil || job.Id == "" || b.host.batchContext == nil {
		return
	}
	queue := make(chan backgroundWork, 16)
	actual, loaded := b.host.directWorkers.LoadOrStore(b.runtime, queue)
	if loaded {
		queue = actual.(chan backgroundWork)
	} else {
		go runBackground(b.host.batchContext, queue)
	}
	select {
	case queue <- backgroundWork{b, job}:
	default:
		log.Print("[acp-host] background queue full")
	}
}

func runBackground(ctx context.Context, queue <-chan backgroundWork) {
	for {
		select {
		case <-ctx.Done():
			return
		case work := <-queue:
			work.process(ctx)
		}
	}
}

func (w backgroundWork) process(parent context.Context) {
	b := w.binding
	for range 2 {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		status, raw := b.backgroundResponse(ctx, w.job)
		cancel()
		ctx, cancel = context.WithTimeout(parent, 5*time.Second)
		res, err := b.policy.Background(ctx, connect.NewRequest(&acp.DirectPolicyServiceBackgroundRequest{
			ConversationId: b.conversation, Id: w.job.Id, Status: status, ResponseJson: raw,
		}))
		cancel()
		if err != nil {
			log.Print("[acp-host] background result unconfirmed")
			return
		}
		if res.Msg.Retry == nil {
			return
		}
		w.job = res.Msg.Retry
	}
}

func (b *directBinding) backgroundResponse(ctx context.Context, job *acp.DirectBackgroundJob) (uint32, []byte) {
	resp, err := b.send(ctx, job.InputJson, job.SegmentId)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
		return uint32(resp.StatusCode), raw
	}
	var complete []byte
	err = llmwire.ReadSSEStream(io.LimitReader(resp.Body, 4<<20), 1<<20, func(_ string, data []byte) error {
		var event struct {
			Type     string
			Response json.RawMessage
		}
		if json.Unmarshal(data, &event) == nil && event.Type == "response.completed" {
			complete = event.Response
			return io.EOF
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) || len(complete) == 0 {
		return 0, nil
	}
	return 200, complete
}
