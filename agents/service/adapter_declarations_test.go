package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// B1: quota follows the adapters' declarations — an agent without an official subscription has none, and an adapter
// that reads quota itself gets the official-track launch plan (the user's alias / proxy) and answers for its agent.
func TestQuotaFollowsTheAdaptersDeclarations(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	mountBuiltinAdapter(t, h)
	ctx := context.Background()

	res, err := h.QueryRuntimeQuota(ctx, connect.NewRequest(&acphostv1.QueryRuntimeQuotaRequest{RuntimeId: "vantaloom"}))
	if err != nil || res.Msg.GetErrorMessage() != "" || len(res.Msg.GetWindows()) != 0 {
		t.Fatalf("builtin agent: %+v %v", res.Msg, err)
	}

	exe := filepath.Join(t.TempDir(), "agent.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	var gotPlan *acphostv1.AcpLaunchPlan
	mux := http.NewServeMux()
	path, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID:                     "builtin.acp-quota-agent",
		RuntimeID:                    "quota-agent",
		DisplayName:                  "Quota agent",
		SupportsOfficialSubscription: true,
		ResolveExecutable:            func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return exe, true },
		QueryOfficialQuota: func(_ context.Context, _ string, plan *acphostv1.AcpLaunchPlan) (*acphostv1.AcpAdapterServiceQueryOfficialQuotaResponse, error) {
			gotPlan = plan
			return &acphostv1.AcpAdapterServiceQueryOfficialQuotaResponse{
				SubscriptionType: "pro",
				Windows:          []*acphostv1.RuntimeQuotaWindow{{Key: "w", Label: "今日", UsedPercent: 40}},
			}, nil
		},
	}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h.SetDirectAdapter("quota-agent", acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL))

	res, err = h.QueryRuntimeQuota(ctx, connect.NewRequest(&acphostv1.QueryRuntimeQuotaRequest{RuntimeId: "quota-agent", ForceRefresh: true}))
	if err != nil || res.Msg.GetErrorMessage() != "" || res.Msg.GetSubscriptionType() != "pro" || len(res.Msg.GetWindows()) != 1 {
		t.Fatalf("adapter quota: %+v %v", res.Msg, err)
	}
	if gotPlan == nil || gotPlan.GetExecutablePath() != exe {
		t.Fatalf("the adapter gets the official-track launch plan, got %+v", gotPlan)
	}
}

// B1: the release package comes from the agent's adapter (with the platform and the agent's proxy); an agent whose
// adapter offers none is not downloadable, and installing needs the executable's path the adapter named.
func TestDownloadComesFromTheAgentsAdapter(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	ctx := context.Background()

	res, err := h.ResolveRuntimeDownload(ctx, connect.NewRequest(&acphostv1.ResolveRuntimeDownloadRequest{RuntimeId: "claude-code"}))
	if err != nil || res.Msg.GetAvailable() {
		t.Fatalf("no ResolveDownload declared: %+v %v", res.Msg, err)
	}

	var gotOS, gotArch string
	mux := http.NewServeMux()
	path, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID:          "builtin.acp-dl-agent",
		RuntimeID:         "dl-agent",
		DisplayName:       "Download agent",
		ResolveExecutable: func([]string, *acphostv1.RuntimeOverrideConfig) (string, bool) { return "", false },
		InstallSources:    []adapterkit.InstallSource{{ID: adapterkit.SourceOfficial}},
		ResolveDownload: func(_ context.Context, q adapterkit.ResolvedQuery, _ *http.Client) (*acphostv1.AcpAdapterServiceResolveDownloadResponse, error) {
			gotOS, gotArch = q.Goos, q.Goarch
			return &acphostv1.AcpAdapterServiceResolveDownloadResponse{
				DownloadUrl: "https://example.invalid/dl/agent-1.2.tar.gz", SuggestedFilename: "agent-1.2.tar.gz", BinarySubpath: "agent",
				ExpectedSha256: strings.Repeat("ab", 32), Version: "1.2.0",
			}, nil
		},
	}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h.SetDirectAdapter("dl-agent", acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL))

	res, err = h.ResolveRuntimeDownload(ctx, connect.NewRequest(&acphostv1.ResolveRuntimeDownloadRequest{RuntimeId: "dl-agent"}))
	if err != nil || !res.Msg.GetAvailable() || res.Msg.GetArchiveFormat() != "tar.gz" || res.Msg.GetBinarySubpath() != "agent" {
		t.Fatalf("adapter package: %+v %v", res.Msg, err)
	}
	if gotOS != runtime.GOOS || gotArch != runtime.GOARCH {
		t.Fatalf("platform handed over: %s/%s", gotOS, gotArch)
	}

	file := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.InstallDownloadedRuntime(ctx, connect.NewRequest(&acphostv1.InstallDownloadedRuntimeRequest{RuntimeId: "dl-agent", DownloadedFilePath: file})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("install without binary_subpath: %v", err)
	}
}
