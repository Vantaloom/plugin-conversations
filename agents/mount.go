// Binary `vantaloom-plugin-acp-host` (`builtin.acp`) serves Vantaloom's pure vendor-agnostic
// ACP v1/v2 session engine (`AcpHostService`), dynamically discovering `acp.adapter.*` client plugins
// and delegating capability tools & security policy to `core.harness`.
package agents

import (
	"context"
	"log"
	"net/http"
	"time"

	"vantaloom.dev/plugins/conversations/agents/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/resources/v1/resourcesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.acp.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	svc, err := service.NewHandler(env.DataDir, service.Options{
		Env: env,
	})
	if err != nil {
		return err
	}
	scope.OnDispose(func() {
		_ = svc.Close()
	})
	svc.StartReactiveWatcher(scope)
	// Sub-agents a restart cut off end as stopped (their runs did not survive it).
	scope.Go("acp-host.subagents-after-restart", func(ctx context.Context) {
		for attempt := 1; ctx.Err() == nil && attempt <= 20; attempt++ {
			if err := svc.StopSubagentsCutByRestart(ctx); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
	})

	// Scheduled sends: their timers did not survive the restart; re-arm them (inbox_scheduler.go).
	scope.Go("acp-host.inbox-after-restart", func(ctx context.Context) {
		for attempt := 1; ctx.Err() == nil && attempt <= 20; attempt++ {
			err := svc.RearmInboxAfterRestart(ctx)
			if err == nil {
				return
			}
			log.Printf("[acp-host] re-arm scheduled sends (attempt %d): %v", attempt, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
	})

	path, h := acp_hostv1connect.NewAcpHostServiceHandler(svc, transport.DefaultHandlerOptions()...)
	mux.Handle(path, h)
	// Cross-machine sub-agent delegation for 3rd-party ACP agents (`vantaloom_remote_subagent`).
	capPath, capHandler := harnessv1connect.NewHarnessCapabilityServiceHandler(service.NewCapabilityHandler(svc), transport.DefaultHandlerOptions()...)
	mux.Handle(capPath, capHandler)
	// Storage usage (L53): reached through the `storage.usage.acp-host` capability, not a route.
	usagePath, usageHandler := storagev1connect.NewStorageUsageProviderServiceHandler(service.NewStorageUsage(svc), transport.DefaultHandlerOptions()...)
	mux.Handle(usagePath, usageHandler)
	// Process ownership (L50 / L51): reached through the `resources.processes.acp-host` capability.
	ownerPath, ownerHandler := resourcesv1connect.NewProcessOwnerServiceHandler(service.NewProcessOwner(svc), transport.DefaultHandlerOptions()...)
	mux.Handle(ownerPath, ownerHandler)
	return nil
}
