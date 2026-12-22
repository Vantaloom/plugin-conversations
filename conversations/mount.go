// Binary `vantaloom-plugin-conversations` serves `ConversationsService` out-of-process over stdio Yamux.
package conversations

import (
	"net/http"
	"path/filepath"

	"vantaloom.dev/plugins/conversations/conversations/service"
	"vantaloom.dev/plugins/conversations/conversations/store"
	"vantaloom.dev/proto/gen/vantaloom/plugins/conversations/v1/conversationsv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/session_files/v1/session_filesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/storage/v1/storagev1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

// Mount starts builtin.conversations.
func Mount(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
	rootDir := filepath.Join(env.DataDir, "conversations-plugin")
	opts := store.Options{RootDir: rootDir, NodeID: env.EffectiveNodeID()}
	if env.KernelURL != "" {
		opts.SessionFolders = sessionFolders{client: session_filesv1connect.NewSessionFilesServiceClient(env.CapabilityClient("session.files"), env.KernelURL)}
	}
	svc, err := service.NewHandler(opts)
	if err != nil {
		return err
	}
	scope.OnDispose(func() {
		_ = svc.Close()
	})
	path, h := conversationsv1connect.NewConversationsServiceHandler(svc, transport.DefaultHandlerOptions()...)
	mux.Handle(path, h)
	// Storage usage (L53): reached through the `storage.usage.conversations` capability, not a route.
	usagePath, usageHandler := storagev1connect.NewStorageUsageProviderServiceHandler(service.NewStorageUsage(svc), transport.DefaultHandlerOptions()...)
	mux.Handle(usagePath, usageHandler)
	return nil
}
