// Binary `vantaloom-plugin-session-files` implements `SessionFilesService` (`builtin.session-files`): one folder
// per conversation — the agent's always-available scratchpad (with artifacts/ and the user's attachments in
// downloads/), persisted composer drafts — forked and deleted with the conversation, plus storage usage.
package sessionfiles

import (
	"context"
	"net/http"

	"vantaloom.dev/plugins/conversations/sessionfiles/service"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/jev/v1/jevv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.session-files.
func Mount(env plugin.RuntimeEnv, _ *plugin.Scope, mux *http.ServeMux) error {
	var conv conversationsv1connect.ConversationsServiceClient
	if env.KernelURL != "" {
		conv = conversationsv1connect.NewConversationsServiceClient(env.CapabilityClient("conversations"), env.KernelURL)
	}
	store, err := service.NewStore(env.DataDir, conv)
	if err != nil {
		return err
	}
	path, h := session_filesv1connect.NewSessionFilesServiceHandler(store, transport.DefaultHandlerOptions()...)
	mux.Handle(path, h)
	// Storage usage (L53): reached through the `storage.usage.session-files` capability, not a route.
	usagePath, usageHandler := storagev1connect.NewStorageUsageProviderServiceHandler(service.NewStorageUsage(store), transport.DefaultHandlerOptions()...)
	mux.Handle(usagePath, usageHandler)
	history, err := service.NewFileHistory(store)
	if err != nil {
		return err
	}
	if env.KernelURL != "" {
		history.BindScorer(jevv1connect.NewJevServiceClient(env.CapabilityClient("jev"), env.KernelURL))
	}
	hpath, hh := session_filesv1connect.NewFileHistoryServiceHandler(history, transport.DefaultHandlerOptions()...)
	mux.Handle(hpath, hh)
	go history.RunGC(context.Background())
	return nil
}
