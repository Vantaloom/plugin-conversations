package service

import (
	"context"
	"log"
	"time"

	"connectrpc.com/connect"

	conversationsv1 "vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
)

// DirectoryWatch follows the conversation store's directory stream (headers and inboxes only, no event stream):
// conversation records feed the settle subscriptions, inbox updates end waits. It reconnects on its own; the
// subscriptions' periodic check covers whatever a broken stream missed.
type DirectoryWatch struct {
	client  conversationsv1connect.ConversationsServiceClient
	onDelta func(*conversationsv1.WatchConversationsResponse)
}

func NewDirectoryWatch(client conversationsv1connect.ConversationsServiceClient, onDelta func(*conversationsv1.WatchConversationsResponse)) *DirectoryWatch {
	return &DirectoryWatch{client: client, onDelta: onDelta}
}

func (d *DirectoryWatch) Run(ctx context.Context) {
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		stream, err := d.client.WatchConversations(ctx, connect.NewRequest(&conversationsv1.WatchConversationsRequest{
			Target: localTarget(), DirectoryOnly: true,
		}))
		if err == nil {
			backoff = 500 * time.Millisecond
			for stream.Receive() {
				d.onDelta(stream.Msg())
			}
			err = stream.Err()
			_ = stream.Close()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("[orchestration] conversation directory stream: %v (reconnecting)", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}
