package conversations

import (
	"context"
	"time"

	"connectrpc.com/connect"
	loomnetv1 "vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/node"
)

// Keep stored targets intact if this optional provider isn't ready yet.
func workspaceHubRoutes(scopeCtx context.Context, loom loomnetv1connect.LoomNetServiceClient, selfID string) func() map[string]string {
	return func() map[string]string {
		ctx, cancel := context.WithTimeout(scopeCtx, 500*time.Millisecond)
		defer cancel()
		res, err := loom.GetFleetSnapshot(ctx, connect.NewRequest(&loomnetv1.GetFleetSnapshotRequest{}))
		if err != nil {
			return nil
		}
		return node.FleetHubRoutes(res.Msg.GetSnapshot(), selfID)
	}
}
