package service

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// L42 install tests: a fake adapter (adapterkit, its version probe stubbed) and zip packages written here — nothing is
// downloaded and no real agent runs.

var probeMu sync.Mutex

// stubProgramVersions makes every program answer version v (adapterkit.RunVersionCommand is process-wide).
func stubProgramVersions(t *testing.T, v string) {
	t.Helper()
	probeMu.Lock()
	old := adapterkit.RunVersionCommand
	adapterkit.RunVersionCommand = func(context.Context, string, []string) (string, error) { return v, nil }
	t.Cleanup(func() {
		adapterkit.RunVersionCommand = old
		probeMu.Unlock()
	})
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func mountInstallAgent(t *testing.T, h *Handler) {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := acp_hostv1connect.NewAcpAdapterServiceHandler(adapterkit.NewHandler(adapterkit.Spec{
		PluginID:       "builtin.acp-dl-agent",
		RuntimeID:      "dl-agent",
		DisplayName:    "Download agent",
		CandidateBins:  []string{"vantaloom-l42-dlagent"},
		MinVersion:     "1.0.0",
		InstallSources: []adapterkit.InstallSource{{ID: adapterkit.SourceOfficial}},
		ResolveDownload: func(_ context.Context, q adapterkit.ResolvedQuery, _ *http.Client) (*acphostv1.AcpAdapterServiceResolveDownloadResponse, error) {
			return &acphostv1.AcpAdapterServiceResolveDownloadResponse{
				DownloadUrl: "https://example.invalid/dl/agent.zip", SuggestedFilename: "agent.zip", BinarySubpath: "bin/" + exeName("vantaloom-l42-dlagent"),
				ExpectedSha256: strings.Repeat("ab", 32), Version: "2.0.0", ArchiveFormat: "zip",
			}, nil
		},
	}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	h.SetDirectAdapter("dl-agent", acp_hostv1connect.NewAcpAdapterServiceClient(srv.Client(), srv.URL))
}

// writeAgentZip is a package holding bin/<program> (and a readme next to it).
func writeAgentZip(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agent.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{"bin/" + exeName("vantaloom-l42-dlagent"): body, "README.md": "readme"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func installReq(archive string) *acphostv1.InstallDownloadedRuntimeRequest {
	return &acphostv1.InstallDownloadedRuntimeRequest{
		RuntimeId: "dl-agent", DownloadedFilePath: archive, ArchiveFormat: "zip",
		BinarySubpath: "bin/" + exeName("vantaloom-l42-dlagent"), Version: "2.0.0", Source: "official",
	}
}

// Normal: deploy, record, archive removed, the installed program is the one used (ahead of PATH), update detection.
func TestInstallDeploysRecordsAndRemovesThePackage(t *testing.T) {
	stubProgramVersions(t, "2.0.0")
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	mountInstallAgent(t, h)
	ctx := context.Background()

	leftover := filepath.Join(h.acpBinsDir(), "dl-agent.staging-old")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	check, err := h.CheckRuntimeInstall(ctx, connect.NewRequest(&acphostv1.CheckRuntimeInstallRequest{RuntimeId: "dl-agent"}))
	if err != nil || !check.Msg.GetReady() {
		t.Fatalf("leftovers alone must not block: %+v %v", check.Msg, err)
	}
	sawLeftover := false
	for _, b := range check.Msg.GetBlockers() {
		if b.GetKind() == blockerLeftovers && !b.GetBlocking() {
			sawLeftover = true
		}
	}
	if !sawLeftover {
		t.Fatalf("leftovers not reported: %+v", check.Msg.GetBlockers())
	}

	archive := writeAgentZip(t, "v2")
	res, err := h.InstallDownloadedRuntime(ctx, connect.NewRequest(installReq(archive)))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(h.runtimeBinDir("dl-agent"), "bin", exeName("vantaloom-l42-dlagent"))
	if res.Msg.GetInstalledExecutablePath() != want || res.Msg.GetInstalledVersion() != "2.0.0" || !res.Msg.GetArchiveRemoved() {
		t.Fatalf("install: %+v", res.Msg)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("the deployed package must be removed: %v", err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("the leftover staging folder must be cleaned: %v", err)
	}
	rec, ok := readInstallRecord(h.runtimeBinDir("dl-agent"))
	if !ok || rec.Executable != "bin/"+exeName("vantaloom-l42-dlagent") || rec.Version != "2.0.0" || rec.Source != "official" {
		t.Fatalf("record: %+v %v", rec, ok)
	}
	if dirs := h.extraBinDirsForRuntime("dl-agent"); len(dirs) == 0 || dirs[0] != filepath.Dir(want) {
		t.Fatalf("the recorded folder comes first: %v", dirs)
	}
	desc := h.runtimeDescriptorOf(ctx, "dl-agent")
	if desc.GetResolvedPath() != want || desc.GetBinaryOrigin() != adapterkit.OriginManaged || desc.GetInstalledVersion() != "2.0.0" {
		t.Fatalf("descriptor after install: path %q origin %q version %q", desc.GetResolvedPath(), desc.GetBinaryOrigin(), desc.GetInstalledVersion())
	}
	dl, err := h.ResolveRuntimeDownload(ctx, connect.NewRequest(&acphostv1.ResolveRuntimeDownloadRequest{RuntimeId: "dl-agent"}))
	if err != nil || dl.Msg.GetInstalledVersion() != "2.0.0" || dl.Msg.GetUpdateAvailable() || dl.Msg.GetDownloadDir() != h.runtimeDownloadDir() {
		t.Fatalf("resolve after install: %+v %v", dl.Msg, err)
	}
}

// Failure: a new program older than the tested minimum is not swapped in; the old install and the package stay.
func TestInstallRefusesAProgramBelowTheMinimumAndKeepsTheOldOne(t *testing.T) {
	stubProgramVersions(t, "0.5.0")
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	mountInstallAgent(t, h)
	old := filepath.Join(h.runtimeBinDir("dl-agent"), "keep.txt")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := writeAgentZip(t, "v0")
	_, err := h.InstallDownloadedRuntime(context.Background(), connect.NewRequest(installReq(archive)))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "低于已测试的最低版本") {
		t.Fatalf("too old: %v", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("the old install must stay: %v", err)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("the package must stay for a retry: %v", err)
	}
	if left := h.installLeftovers("dl-agent"); len(left) != 0 {
		t.Fatalf("a failed deploy leaves no staging folder: %v", left)
	}
}

// Concurrency and sessions: a second deploy is refused while one runs; Vantaloom's own sessions on the install block
// it unless the user waits (deferred, then deployed once idle) — cancelling drops the waiting install.
func TestInstallWaitsForSessionsAndRefusesAConcurrentDeploy(t *testing.T) {
	stubProgramVersions(t, "2.0.0")
	oldInterval := pendingInstallPollInterval
	pendingInstallPollInterval = 20 * time.Millisecond
	t.Cleanup(func() { pendingInstallPollInterval = oldInterval })
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	mountInstallAgent(t, h)
	ctx := context.Background()

	if !h.installs.begin("dl-agent") {
		t.Fatal("begin")
	}
	_, err := h.InstallDownloadedRuntime(ctx, connect.NewRequest(installReq(writeAgentZip(t, "a"))))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "正在安装") {
		t.Fatalf("concurrent deploy: %v", err)
	}
	h.installs.end("dl-agent")

	busyExe := filepath.Join(h.runtimeBinDir("dl-agent"), "bin", exeName("vantaloom-l42-dlagent"))
	h.sessMu.Lock()
	h.sessions["conv-l42"] = &managedACPSession{conversationID: "conv-l42", launchCommand: []string{"/adapter", "--bridge", busyExe}}
	h.sessMu.Unlock()

	check, _ := h.CheckRuntimeInstall(ctx, connect.NewRequest(&acphostv1.CheckRuntimeInstallRequest{RuntimeId: "dl-agent"}))
	if check.Msg.GetReady() {
		t.Fatalf("a session on the install must block: %+v", check.Msg)
	}
	archive := writeAgentZip(t, "b")
	if _, err := h.InstallDownloadedRuntime(ctx, connect.NewRequest(installReq(archive))); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "会话正在使用") {
		t.Fatalf("blocked without a choice: %v", err)
	}
	req := installReq(archive)
	req.WhenIdle = true
	res, err := h.InstallDownloadedRuntime(ctx, connect.NewRequest(req))
	if err != nil || !res.Msg.GetDeferred() || !h.hasPendingInstall("dl-agent") {
		t.Fatalf("when idle: %+v %v", res, err)
	}
	time.Sleep(10 * pendingInstallPollInterval)
	if !h.hasPendingInstall("dl-agent") || h.managedExecutable("dl-agent") != "" {
		t.Fatal("installed while a session still used the program")
	}
	h.sessMu.Lock()
	delete(h.sessions, "conv-l42")
	h.sessMu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for h.hasPendingInstall("dl-agent") || h.managedExecutable("dl-agent") == "" || h.installs.isBusy("dl-agent") {
		if time.Now().After(deadline) {
			t.Fatalf("the waiting install never landed: %q", h.installs.lastErrorOf("dl-agent"))
		}
		time.Sleep(pendingInstallPollInterval)
	}
	if h.installs.lastErrorOf("dl-agent") != "" {
		t.Fatalf("waited-for install failed: %q", h.installs.lastErrorOf("dl-agent"))
	}

	// Cancel: a waiting install and its package are dropped.
	archive2 := writeAgentZip(t, "c")
	if err := h.writePendingInstall("dl-agent", pendingInstall{RuntimeID: "dl-agent", Archive: archive2, ArchiveFormat: "zip", BinarySubpath: "x"}); err != nil {
		t.Fatal(err)
	}
	cres, err := h.CancelRuntimeInstall(ctx, connect.NewRequest(&acphostv1.CancelRuntimeInstallRequest{RuntimeId: "dl-agent"}))
	if err != nil || !cres.Msg.GetCancelled() || h.hasPendingInstall("dl-agent") {
		t.Fatalf("cancel: %+v %v", cres, err)
	}
	if _, err := os.Stat(archive2); !os.IsNotExist(err) {
		t.Fatalf("the cancelled package must be removed: %v", err)
	}
}

// L49: an override deleted while an older runtime probe runs must not come back from that probe's answer.
func TestRuntimeCacheIgnoresAProbeOlderThanAnInvalidation(t *testing.T) {
	h, _, _, cleanup := setupTestHost(t)
	defer cleanup()
	h.runtimeCacheMu.Lock()
	gen := h.runtimeCacheGen
	h.runtimeCacheMu.Unlock()
	stale := []*acphostv1.AgentRuntimeDescriptor{{Id: "deleted-agent"}}
	h.invalidateRuntimeCache() // the delete lands while the probe runs
	if h.storeRuntimeProbe(gen, stale, time.Now()) {
		t.Fatal("a probe older than the invalidation refilled the cache")
	}
	h.runtimeCacheMu.Lock()
	gen = h.runtimeCacheGen
	h.runtimeCacheMu.Unlock()
	if !h.storeRuntimeProbe(gen, stale, time.Now()) {
		t.Fatal("a current probe must be cached")
	}
}
