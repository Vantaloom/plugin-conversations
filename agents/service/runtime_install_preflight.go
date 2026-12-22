package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

// L42 preflight: can an agent's program be installed right now? Nothing here changes anything; the deploy re-checks
// the same things and cleans the leftovers itself.

// minInstallFreeBytes: an agent package unpacked next to the old install (Codex ≈ 500 MB unpacked) plus the archive.
const minInstallFreeBytes int64 = 1 << 30

const (
	blockerInstalling = "installing"
	blockerSessions   = "sessions"
	blockerFileInUse  = "file_in_use"
	blockerDiskSpace  = "disk_space"
	blockerPermission = "permission"
	blockerLeftovers  = "leftovers"
)

// sessionsUsingInstall are the live Vantaloom sessions whose launched command runs something inside Vantaloom's
// install folder of baseRuntimeID (bridges pass the agent's program as an argument).
func (h *Handler) sessionsUsingInstall(baseRuntimeID string) []*managedACPSession {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	var out []*managedACPSession
	for _, sess := range h.sessions {
		for _, part := range sess.launchCommand {
			if filepath.IsAbs(part) && h.isManagedPath(baseRuntimeID, part) {
				out = append(out, sess)
				break
			}
		}
	}
	return out
}

// installLeftovers: staging / backup folders of earlier installs of baseRuntimeID that did not finish.
func (h *Handler) installLeftovers(baseRuntimeID string) []string {
	base := filepath.Base(h.runtimeBinDir(baseRuntimeID))
	var out []string
	for _, pattern := range []string{base + ".staging-*", base + ".old-*"} {
		hits, _ := filepath.Glob(filepath.Join(h.acpBinsDir(), pattern))
		out = append(out, hits...)
	}
	return out
}

// filesHeldInInstall lists the programs / libraries in the install folder another process keeps open (Windows).
func filesHeldInInstall(dir string) []string {
	var held []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".exe" && ext != ".dll" && ext != ".node" {
			return nil
		}
		if fileHeldByAnotherProcess(p) {
			held = append(held, p)
		}
		return nil
	})
	return held
}

// canWriteDir creates and removes a probe file in dir.
func canWriteDir(dir string) error {
	f, err := os.CreateTemp(dir, ".vantaloom-write-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

type installCheck struct {
	blockers []*acphostv1.RuntimeInstallBlocker
	free     int64
}

func (c installCheck) blocking() []*acphostv1.RuntimeInstallBlocker {
	var out []*acphostv1.RuntimeInstallBlocker
	for _, b := range c.blockers {
		if b.GetBlocking() {
			out = append(out, b)
		}
	}
	return out
}

func (c installCheck) has(kind string) bool {
	for _, b := range c.blocking() {
		if b.GetKind() == kind {
			return true
		}
	}
	return false
}

// checkInstall gathers why baseRuntimeID cannot be installed now (and the leftovers a deploy will clean).
func (h *Handler) checkInstall(baseRuntimeID string) installCheck {
	var c installCheck
	if h.installs.isBusy(baseRuntimeID) {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{Kind: blockerInstalling, Detail: "正在安装", Blocking: true})
	}
	if n := len(h.sessionsUsingInstall(baseRuntimeID)); n > 0 {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{
			Kind: blockerSessions, Count: int32(n), Blocking: true,
			Detail: fmt.Sprintf("%d 个会话正在使用", n),
		})
	} else if held := filesHeldInInstall(h.runtimeBinDir(baseRuntimeID)); len(held) > 0 {
		names := make([]string, 0, len(held))
		for _, p := range held {
			names = append(names, filepath.Base(p))
		}
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{
			Kind: blockerFileInUse, Paths: held, Count: int32(len(held)), Blocking: true,
			Detail: "被其他程序占用：" + strings.Join(names, "、"),
		})
	}
	if left := h.installLeftovers(baseRuntimeID); len(left) > 0 {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{
			Kind: blockerLeftovers, Paths: left, Count: int32(len(left)),
			Detail: fmt.Sprintf("上次安装残留 %d 处，安装时清理", len(left)),
		})
	}
	bins := h.acpBinsDir()
	if err := os.MkdirAll(bins, 0o755); err != nil {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{Kind: blockerPermission, Paths: []string{bins}, Blocking: true, Detail: "无法创建安装目录：" + err.Error()})
		return c
	}
	if err := canWriteDir(bins); err != nil {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{Kind: blockerPermission, Paths: []string{bins}, Blocking: true, Detail: "安装目录不可写：" + err.Error()})
	}
	free, err := diskFreeBytes(bins)
	if err != nil {
		c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{Kind: blockerDiskSpace, Paths: []string{bins}, Blocking: true, Detail: "读不到剩余空间：" + err.Error()})
	} else {
		c.free = free
		if free < minInstallFreeBytes {
			c.blockers = append(c.blockers, &acphostv1.RuntimeInstallBlocker{
				Kind: blockerDiskSpace, Paths: []string{bins}, Blocking: true,
				Detail: fmt.Sprintf("磁盘空间不足：可用 %s，需要 %s", diskSize(free), diskSize(minInstallFreeBytes)),
			})
		}
	}
	return c
}

// diskSize is a free-space figure in GB.
func diskSize(n int64) string {
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

// CheckRuntimeInstall (L42) answers whether the agent's program can be installed now, why not, and what is in use.
func (h *Handler) CheckRuntimeInstall(ctx context.Context, req *connect.Request[acphostv1.CheckRuntimeInstallRequest]) (*connect.Response[acphostv1.CheckRuntimeInstallResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	if rtID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id is required"))
	}
	baseRtID := h.resolveBaseRuntimeID(rtID)
	c := h.checkInstall(baseRtID)
	res := &acphostv1.CheckRuntimeInstallResponse{
		RuntimeId:        rtID,
		Ready:            len(c.blocking()) == 0,
		Blockers:         c.blockers,
		InstallDir:       h.runtimeBinDir(baseRtID),
		FreeBytes:        c.free,
		RequiredBytes:    minInstallFreeBytes,
		PendingInstall:   h.hasPendingInstall(baseRtID),
		LastInstallError: h.installs.lastErrorOf(baseRtID),
	}
	// An alias may wrap another command (wsl codex): its program's --version says nothing about the agent.
	if desc := h.runtimeDescriptorOf(ctx, baseRtID); desc != nil && desc.GetInstalled() && desc.GetBinaryOrigin() != adapterkit.OriginAlias {
		res.ResolvedPath = desc.GetResolvedPath()
		res.Managed = h.isManagedPath(baseRtID, res.ResolvedPath)
		vctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		v, err := h.probeProgramVersion(vctx, baseRtID, res.ResolvedPath)
		cancel()
		if err != nil {
			res.VersionError = err.Error()
		}
		res.InstalledVersion = v
	}
	return connect.NewResponse(res), nil
}

// probeProgramVersion asks the agent's adapter for a program's version (its own way, cached per program).
func (h *Handler) probeProgramVersion(ctx context.Context, baseRtID, path string) (string, error) {
	v, _, err := h.probeProgram(ctx, baseRtID, path)
	return v, err
}

// probeProgram: a program's version and the tested minimum that applies to it ("" for a third-party wrapper).
func (h *Handler) probeProgram(ctx context.Context, baseRtID, path string) (version, minVersion string, err error) {
	cli := h.activeAdapterClients()[baseRtID]
	if cli == nil {
		return "", "", fmt.Errorf("智能体 %s 的适配器不在线", baseRtID)
	}
	res, err := cli.ProbeBinaryVersion(ctx, connect.NewRequest(&acphostv1.AcpAdapterServiceProbeBinaryVersionRequest{ExecutablePath: path}))
	if err != nil {
		return "", "", errors.New(connectErrorMessage(err))
	}
	return res.Msg.GetVersion(), res.Msg.GetMinVersion(), nil
}
