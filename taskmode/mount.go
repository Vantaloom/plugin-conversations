// Binary `vantaloom-plugin-task-mode` (`builtin.task-mode`, L82): Vantaloom's Task Mode — lightweight two-part plan
// (overall framework + joint decisions & notes), hierarchical archivable `should` verification table, per-turn &
// post-compaction stable-prefix re-injection (`agent.turn-context.task-mode`), Vantaloom MCP tools
// (`harness.capability.task-mode`), end-of-turn fork continuation reflection, and storage usage reporting
// (`storage.usage.task-mode`).
package taskmode

import (
	"net/http"

	"vantaloom.dev/plugins/conversations/taskmode/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/task_mode/v1/task_modev1connect"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.task-mode.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	conv := conversationsv1connect.NewConversationsServiceClient(env.CapabilityClient("conversations"), env.KernelURL, transport.DefaultConnectOptions()...)
	acpHost := acp_hostv1connect.NewAcpHostServiceClient(env.CapabilityClient("acp-host"), env.KernelURL, transport.DefaultConnectOptions()...)
	svc, err := service.New(service.Options{
		DataDir:       env.DataDir,
		NodeID:        env.EffectiveNodeID(),
		Conversations: conv,
		Agents:        acpHost,
		PublishTopic:  env.PublishTopic,
	})
	if err != nil {
		return err
	}
	scope.OnDispose(env.StayAwakeContext(scope.Context(), "task-mode: follow conversation deletions"))
	scope.Go("task-mode.directory", service.NewDirectoryWatch(conv, svc).Run)

	opts := transport.DefaultHandlerOptions()
	path, h := task_modev1connect.NewTaskModeServiceHandler(svc, opts...)
	mux.Handle(path, h)
	capPath, capH := harnessv1connect.NewHarnessCapabilityServiceHandler(svc.Capability(), opts...)
	mux.Handle(capPath, capH)
	tcPath, tcH := acp_hostv1connect.NewAgentTurnContextServiceHandler(svc.TurnContext(), opts...)
	mux.Handle(tcPath, tcH)
	suPath, suH := storagev1connect.NewStorageUsageProviderServiceHandler(svc.StorageUsage(), opts...)
	mux.Handle(suPath, suH)
	return nil
}
