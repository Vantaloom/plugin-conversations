// Binary `vantaloom-plugin-projects` (`builtin.projects`, L58): projects — records and templates, the index of their
// sessions, the shared folder (a central git repository in the project's folder, one copy per session in its
// scratchpad; git in-process, no git binary), the session roster, the shared-folder tools for sessions in a project
// (harness.capability.projects), the turn context that brings a copy up to date when its agent starts working
// (agent.turn-context.project) and the storage report (storage.usage.projects). Woken at boot and kept awake by a lease:
// rosters follow the sessions in real time.
package projects

import (
	"net/http"

	"vantaloom.dev/plugins/conversations/projects/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/projects/v1/projectsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.projects.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	conv := conversationsv1connect.NewConversationsServiceClient(env.CapabilityClient("conversations"), env.KernelURL)
	files := session_filesv1connect.NewSessionFilesServiceClient(env.CapabilityClient("session.files"), env.KernelURL)
	svc, err := service.New(service.Options{DataDir: env.DataDir, NodeID: env.EffectiveNodeID(), Conversations: conv, SessionFiles: files})
	if err != nil {
		return err
	}
	pub := plugin.NewTopicPublisher(env, service.ListTopic, svc.ListPayload)
	scope.OnDispose(pub.Close)
	svc.SetMarker(pub)
	pub.Mark()
	scope.OnDispose(env.StayAwakeContext(scope.Context(), "projects: rosters follow the sessions"))
	scope.Go("projects.directory", service.NewDirectoryWatch(conv, svc).Run)

	opts := transport.DefaultHandlerOptions()
	path, h := projectsv1connect.NewProjectsServiceHandler(svc, opts...)
	mux.Handle(path, h)
	// Reached through capabilities, not routes: the tools (harness), the turn context (acp-host), storage (settings).
	capPath, capH := harnessv1connect.NewHarnessCapabilityServiceHandler(svc.Capability(), opts...)
	mux.Handle(capPath, capH)
	tcPath, tcH := acp_hostv1connect.NewAgentTurnContextServiceHandler(svc.TurnContext(), opts...)
	mux.Handle(tcPath, tcH)
	suPath, suH := storagev1connect.NewStorageUsageProviderServiceHandler(svc.StorageUsage(), opts...)
	mux.Handle(suPath, suH)
	return nil
}
