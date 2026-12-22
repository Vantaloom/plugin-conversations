// Binary `vantaloom-plugin-artifacts` implements `builtin.artifacts` (L68): the cross-agent tool
// `vantaloom_deliver_artifact` (a harness capability, so every agent on every connection mode gets it on its Vantaloom
// MCP mount). It reads the file the agent names, snapshots it into the conversation's artifact ledger through
// `conversations.PutArtifact` (the ledger and the bytes stay with conversations) and returns the marker the agent
// writes in its reply. docs/research/v3-roadmap-2026-12/L68-artifacts-should.md
package artifacts

import (
	"net/http"

	"vantaloom.dev/plugins/conversations/artifacts/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/loomnet/v1/loomnetv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/workspace_files/v1/workspace_filesv1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.artifacts.
func Mount(env plugin.RuntimeEnv, _ *plugin.Scope, mux *http.ServeMux) error {
	capSvc := service.Capability{SelfNodeID: env.EffectiveNodeID()}
	if env.KernelURL != "" {
		convCli := conversationsv1connect.NewConversationsServiceClient(env.CapabilityClient("conversations"), env.KernelURL)
		capSvc.Ledger = convCli
		capSvc.Conversations = convCli
		capSvc.WorkspaceFiles = workspace_filesv1connect.NewWorkspaceFilesServiceClient(env.CapabilityClient("workspaceFiles"), env.KernelURL)
		capSvc.Harness = harnessv1connect.NewHarnessServiceClient(env.CapabilityClient("harness"), env.KernelURL)
		capSvc.LoomNet = loomnetv1connect.NewLoomNetServiceClient(env.CapabilityClient("loomnet"), env.KernelURL)
	}
	path, h := harnessv1connect.NewHarnessCapabilityServiceHandler(capSvc, transport.DefaultHandlerOptions()...)
	mux.Handle(path, h)
	return nil
}
