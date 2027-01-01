package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	acp "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/llmwire"
)

// Background requests are serialized per runtime and never enter the user's
// conversation, workspace, approval flow or tool executor.
type backgroundWork struct {
	binding *directBinding
	source  directRequestMetadata
	job     *acp.DirectBackgroundJob
}

type backgroundLane struct {
	slots  chan struct{}
	tail   atomic.Pointer[chan struct{}]
	active sync.Map
}

func (b *directBinding) enqueueBackground(source directRequestMetadata, job *acp.DirectBackgroundJob) {
	ctx := b.host.batchContext
	if job == nil || job.Id == "" || ctx == nil || ctx.Err() != nil {
		return
	}
	actual, _ := b.host.directWorkers.LoadOrStore(b.runtime, &backgroundLane{slots: make(chan struct{}, 16)})
	lane := actual.(*backgroundLane)
	key := [2]string{b.conversation, job.Id}
	if _, duplicate := lane.active.LoadOrStore(key, struct{}{}); duplicate {
		return
	}
	work := backgroundWork{binding: b, source: source, job: job}
	select {
	case lane.slots <- struct{}{}:
	default:
		// Return the job to its policy immediately instead of leaving it pending.
		go func() {
			defer lane.active.Delete(key)
			work.report(0, nil)
		}()
		return
	}
	done := make(chan struct{})
	previous := lane.tail.Swap(&done)
	go func() {
		defer lane.active.Delete(key)
		defer func() {
			<-lane.slots
			close(done)
			lane.tail.CompareAndSwap(&done, nil)
		}()
		if previous != nil {
			select {
			case <-*previous:
			case <-ctx.Done():
			}
		}
		work.process(ctx)
	}()
}

// Keep receipts independent from the upstream deadline, including cancellation
// of queued work during shutdown. A missing receipt never resends a request.
func (w backgroundWork) report(status uint32, raw []byte) *acp.DirectBackgroundJob {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := w.binding.policy.Background(ctx, connect.NewRequest(&acp.DirectPolicyServiceBackgroundRequest{
		ConversationId: w.binding.conversation, Id: w.job.Id, Status: status, ResponseJson: raw,
	}))
	if err != nil || res == nil || res.Msg == nil {
		log.Print("[acp-host] background result unconfirmed")
		return nil
	}
	return res.Msg.Retry
}

func (w backgroundWork) process(parent context.Context) {
	for attempt := 0; ; attempt++ {
		if parent.Err() != nil || attempt > 1 {
			w.report(0, nil)
			return
		}
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		status, raw := w.binding.backgroundResponse(ctx, w.source, w.job)
		cancel()
		retry := w.report(status, raw)
		if retry == nil || retry.Id == "" || retry.Id == w.job.Id {
			return
		}
		w.job = retry
	}
}

func (b *directBinding) backgroundResponse(ctx context.Context, source directRequestMetadata, job *acp.DirectBackgroundJob) (uint32, []byte) {
	resp, err := b.send(ctx, source, job.InputJson, job.SegmentId)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	decoded, err := directDecodedBody(resp.Body, directResponseEncoding(resp))
	if err != nil {
		return uint32(resp.StatusCode), nil
	}
	defer decoded.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(decoded, 65536))
		return uint32(resp.StatusCode), raw
	}
	var complete []byte
	err = llmwire.ReadSSEStream(io.LimitReader(decoded, 4<<20), 1<<20, func(_ string, data []byte) error {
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
