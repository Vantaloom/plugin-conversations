// Binary `vantaloom-plugin-harness` serves Vantaloom v3's independent Equal-Rights Governed Capability Bus (`core.harness`),
// decoupled from both external ACP adapters and native Vantaloom Agent runtimes.
package harness

import (
	"net/http"

	"vantaloom.dev/plugins/conversations/harness/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts core.harness.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	svc, err := service.NewHandler(env.DataDir, service.Options{
		Env: env,
	})
	if err != nil {
		return err
	}
	svc.StartReactiveWatcher(scope)
	scope.Effect("harness.close", func() { _ = svc.Close() })

	path, handler := harnessv1connect.NewHarnessServiceHandler(svc, transport.DefaultHandlerOptions()...)
	mux.Handle(path, handler)
	return nil
}
