package service

import (
	"context"
	"log"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

// reconcileEvery: the store drops deltas for a consumer that falls behind; a full read now and then repairs the picture.
const reconcileEvery = 10 * time.Minute

// DirectoryWatch follows the conversation store's directory stream (records only, no event stream): every (re)connect
// first reads the whole directory again (Reconcile), then applies the deltas.
type DirectoryWatch struct {
	client conversationsv1connect.ConversationsServiceClient
	s      *Service
}

func NewDirectoryWatch(client conversationsv1connect.ConversationsServiceClient, s *Service) *DirectoryWatch {
	return &DirectoryWatch{client: client, s: s}
}

func (d *DirectoryWatch) Run(ctx context.Context) {
	go d.periodic(ctx)
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		stream, err := d.client.WatchConversations(ctx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{
			Target: &commonv1.NodeTarget{NodeId: "local"}, DirectoryOnly: true,
		}))
		if err == nil {
			// The stream is open (deltas from here on queue up): read everything, then apply what came meanwhile.
			if rerr := d.s.Reconcile(ctx); rerr != nil {
				log.Printf("[projects] read the conversation directory: %v", rerr)
			} else {
				backoff = 500 * time.Millisecond
			}
			for stream.Receive() {
				d.s.OnDirectoryDelta(ctx, stream.Msg())
			}
			err = stream.Err()
			_ = stream.Close()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("[projects] conversation directory stream: %v (reconnecting)", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}

func (d *DirectoryWatch) periodic(ctx context.Context) {
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := d.s.Reconcile(ctx); err != nil {
				log.Printf("[projects] periodic read of the conversation directory: %v", err)
			}
		}
	}
}
