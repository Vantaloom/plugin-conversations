package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// L42: which package to download for an agent — the user's download preferences (the request, else the ones saved on
// the base adapter, else the adapter's default best plan), through the chosen proxy, answered by the adapter and
// remembered for 10 minutes (GitHub allows 60 unauthenticated lookups an hour; "检查更新" skips the cache).

const downloadResolveTTL = 10 * time.Minute

type cachedDownload struct {
	at  time.Time
	res *acphostv1.AcpAdapterServiceResolveDownloadResponse
}

type downloadPrefs struct {
	source, channel, version, mirror, proxyID string
}

// downloadPrefsFor merges the request's choices over the ones saved on the base adapter's override.
func (h *Handler) downloadPrefsFor(rtID, baseRtID string, req *acphostv1.ResolveRuntimeDownloadRequest) downloadPrefs {
	var p downloadPrefs
	st, _ := h.overridesStore.Get()
	base := st.Overrides[baseRtID]
	p.source = adapterkit.FirstNonEmpty(req.GetSource(), base.InstallSource)
	p.channel = adapterkit.FirstNonEmpty(req.GetChannel(), base.InstallChannel)
	p.version = adapterkit.FirstNonEmpty(req.GetVersion(), base.InstallVersionPin)
	p.mirror = adapterkit.FirstNonEmpty(req.GetMirrorPrefix(), base.InstallMirrorPrefix)
	// The download goes through the proxy chosen for downloads, else the agent's own proxy.
	p.proxyID = adapterkit.FirstNonEmpty(req.GetProxyId(), base.InstallProxyID, st.Overrides[rtID].ProxyID, base.ProxyID)
	return p
}

func (s *runtimeInstalls) cachedResolve(key string) (*acphostv1.AcpAdapterServiceResolveDownloadResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.resolved[key]
	if !ok || time.Since(c.at) > downloadResolveTTL {
		return nil, false
	}
	return c.res.CloneVT(), true
}

func (s *runtimeInstalls) storeResolve(key string, res *acphostv1.AcpAdapterServiceResolveDownloadResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resolved == nil {
		s.resolved = map[string]cachedDownload{}
	}
	s.resolved[key] = cachedDownload{at: time.Now(), res: res.CloneVT()}
}

// ResolveRuntimeDownload resolves the package to download for an agent so builtin.downloads can fetch it (proxy,
// threads, resume, checksum) and call back into InstallDownloadedRuntime; it also says whether it is newer than the
// program in use.
func (h *Handler) ResolveRuntimeDownload(
	ctx context.Context,
	req *connect.Request[acphostv1.ResolveRuntimeDownloadRequest],
) (*connect.Response[acphostv1.ResolveRuntimeDownloadResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	baseRtID := h.resolveBaseRuntimeID(rtID)
	prefs := h.downloadPrefsFor(rtID, baseRtID, req.Msg)
	proxyURL, err := h.resolveOutboundProxyURL(ctx, prefs.proxyID)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}

	desc := h.runtimeDescriptorOf(ctx, baseRtID)
	if !desc.GetDownloadable() {
		return connect.NewResponse(&acphostv1.ResolveRuntimeDownloadResponse{
			RuntimeId: rtID,
			Available: false,
			Notes:     "该智能体暂不提供单二进制直链包，请通过系统包管理器安装或手动指定可执行文件路径。",
		}), nil
	}
	cli := h.activeAdapterClients()[baseRtID]
	if cli == nil {
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("智能体 %s 的适配器不在线", baseRtID))
	}
	key := strings.Join([]string{baseRtID, prefs.source, prefs.channel, prefs.version, prefs.mirror, proxyURL}, "\x00")
	pkg, hit := h.installs.cachedResolve(key)
	if !hit || req.Msg.GetForceRefresh() {
		res, err := cli.ResolveDownload(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceResolveDownloadRequest{
			Goos:         runtime.GOOS,
			Goarch:       runtime.GOARCH,
			ProxyUrl:     proxyURL,
			Source:       prefs.source,
			Channel:      prefs.channel,
			Version:      prefs.version,
			MirrorPrefix: prefs.mirror,
		}))
		if err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New(connectErrorMessage(err)))
		}
		pkg = res.Msg
		h.installs.storeResolve(key, pkg)
	}
	out := &acphostv1.ResolveRuntimeDownloadResponse{
		RuntimeId: rtID,
		Notes:     pkg.GetNotes(),
		Source:    pkg.GetSource(),
		Channel:   pkg.GetChannel(),
		Version:   pkg.GetVersion(),
		ProxyId:   prefs.proxyID,
	}
	if desc.GetInstalled() && desc.GetBinaryOrigin() != adapterkit.OriginAlias {
		out.InstalledVersion = desc.GetInstalledVersion()
		if out.InstalledVersion == "" {
			vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			out.InstalledVersion, _ = h.probeProgramVersion(vctx, baseRtID, desc.GetResolvedPath())
			cancel()
		}
	}
	if strings.TrimSpace(pkg.GetDownloadUrl()) == "" {
		return connect.NewResponse(out), nil
	}
	dlDir := h.runtimeDownloadDir()
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("创建下载目录失败: %w", err))
	}
	archive := strings.TrimSpace(pkg.GetArchiveFormat())
	if archive == "" {
		archive = detectArchiveFormat(pkg.GetSuggestedFilename())
	}
	out.Available = true
	out.DownloadUrl = pkg.GetDownloadUrl()
	out.SuggestedFilename = pkg.GetSuggestedFilename()
	out.ExpectedSha256 = pkg.GetExpectedSha256()
	out.ArchiveFormat = archive
	out.BinarySubpath = pkg.GetBinarySubpath()
	out.DownloadDir = dlDir
	out.UpdateAvailable = out.InstalledVersion != "" && out.Version != "" && adapterkit.CompareVersions(out.Version, out.InstalledVersion) > 0
	return connect.NewResponse(out), nil
}
