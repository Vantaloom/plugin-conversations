// Binary `vantaloom-plugin-orchestration` is core.orchestration: the cross-session orchestration tools every agent
// gets on the "vantaloom" MCP mount (who am I, list sessions, message a session + one-shot notify on its next settle,
// read a session's events, wait; and, each approved by the user, fork / create / rename / archive a session — L55 / L96;
// add a folder to the session's own).
// It calls the conversation store, acp-host, harness and optional loomnet by capability, never by import.
package orchestration

import (
	"net/http"
	"sync"

	"vantaloom.dev/plugins/conversations/orchestration/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts core.orchestration.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	conv := conversationsv1connect.NewConversationsServiceClient(env.CapabilityClient("conversations"), env.KernelURL)
	host := acp_hostv1connect.NewAcpHostServiceClient(env.CapabilityClient("acp-host"), env.KernelURL)
	loom := loomnetv1connect.NewLoomNetServiceClient(env.CapabilityClient("loomnet"), env.KernelURL)

	// Pending settle subscriptions keep the plugin alive (the kernel reaps idle plugins).
	var mu sync.Mutex
	var release func()
	keepAlive := func(on bool) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case on && release == nil:
			release = env.StayAwake("orchestration: waiting to hear back from sessions")
		case !on && release != nil:
			release()
			release = nil
		}
	}
	h, err := service.NewHandler(conv, host, env.DataDir, keepAlive)
	if err != nil {
		return err
	}
	h.Configure(service.Config{
		SelfNodeID:  env.EffectiveNodeID(),
		LoomNet:     loom,
		WatchClient: conv,
		Gate:        harnessv1connect.NewHarnessServiceClient(env.CapabilityClient("harness"), env.KernelURL),
	})
	scope.Effect("orchestration.keep-alive", func() { keepAlive(false) })
	watch := service.NewDirectoryWatch(conv, h.OnDirectoryDelta)
	scope.Go("orchestration.directory", watch.Run)
	scope.Go("orchestration.settle", h.Run)

	path, handler := harnessv1connect.NewHarnessCapabilityServiceHandler(h, transport.DefaultHandlerOptions()...)
	mux.Handle(path, handler)
	return nil
}
