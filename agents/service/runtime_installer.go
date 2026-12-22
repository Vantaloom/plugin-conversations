package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/acp/adapterkit"
)

func (h *Handler) runtimeBinDir(baseRuntimeID string) string {
	return filepath.Join(h.acpBinsDir(), sanitizePathToken(baseRuntimeID))
}

// extraBinDirsForRuntime: Vantaloom's own install of the runtime first (adapterkit searches these before PATH, L42),
// then the host's configured extra bin dirs.
func (h *Handler) extraBinDirsForRuntime(baseRuntimeID string) []string {
	out := make([]string, 0, len(h.extraBinDirs)+3)
	out = append(out, h.managedBinDirs(baseRuntimeID)...)
	out = append(out, h.extraBinDirs...)
	return out
}

// InstallDownloadedRuntime deploys a package downloaded by builtin.downloads into <dataDir>/acp-bins/<runtime>/
// (L42): blocked by Vantaloom's own sessions it waits for them (when_idle) or stops them first (stop_sessions), else
// it refuses and says so; the deploy itself is deployRuntime.
func (h *Handler) InstallDownloadedRuntime(
	ctx context.Context,
	req *connect.Request[acphostv1.InstallDownloadedRuntimeRequest],
) (*connect.Response[acphostv1.InstallDownloadedRuntimeResponse], error) {
	rtID := strings.TrimSpace(req.Msg.GetRuntimeId())
	srcFile := strings.TrimSpace(req.Msg.GetDownloadedFilePath())
	canonicalBin := strings.TrimSpace(req.Msg.GetBinarySubpath())
	if rtID == "" || srcFile == "" || canonicalBin == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("runtime_id, downloaded_file_path and binary_subpath are required"))
	}
	if st, err := os.Stat(srcFile); err != nil || st.IsDir() {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("downloaded file %q not found", srcFile))
	}
	baseRtID := h.resolveBaseRuntimeID(rtID)
	archiveFmt := strings.TrimSpace(req.Msg.GetArchiveFormat())
	if archiveFmt == "" {
		archiveFmt = detectArchiveFormat(srcFile)
	}
	dr := deployRequest{
		runtimeID: rtID, baseRtID: baseRtID, archive: srcFile, archiveFormat: archiveFmt, binarySubpath: canonicalBin,
		version: strings.TrimSpace(req.Msg.GetVersion()), source: strings.TrimSpace(req.Msg.GetSource()),
	}

	if n := len(h.sessionsUsingInstall(baseRtID)); n > 0 {
		switch {
		case req.Msg.GetStopSessions():
			h.stopSessionsUsingInstall(baseRtID)
		case req.Msg.GetWhenIdle():
			if err := h.writePendingInstall(baseRtID, pendingInstall{
				RuntimeID: rtID, Archive: srcFile, ArchiveFormat: archiveFmt, BinarySubpath: canonicalBin,
				Version: dr.version, Source: dr.source, RequestedAtUnixMs: time.Now().UnixMilli(),
			}); err != nil {
				return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("记下等空闲的安装失败: %w", err))
			}
			h.installs.setLastError(baseRtID, "")
			h.ensurePendingInstallPoller()
			return connect.NewResponse(&acphostv1.InstallDownloadedRuntimeResponse{RuntimeId: rtID, Deferred: true}), nil
		default:
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%d 个会话正在使用这个智能体程序：停止这些会话再安装，或选择空闲时安装", n))
		}
	}
	res, err := h.deployRuntime(ctx, dr)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

type deployRequest struct {
	runtimeID     string
	baseRtID      string
	archive       string
	archiveFormat string
	binarySubpath string
	version       string
	source        string
}

// deployRuntime unpacks into a sibling staging folder, runs the new program once (it must answer --version and not be
// older than the adapter's tested minimum), records it, then swaps it in for the old folder with a rollback; the
// downloaded package is removed afterwards (kept when anything fails, for a retry).
func (h *Handler) deployRuntime(ctx context.Context, dr deployRequest) (*acphostv1.InstallDownloadedRuntimeResponse, error) {
	if !h.installs.begin(dr.baseRtID) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("这个智能体正在安装，等它结束"))
	}
	defer h.installs.end(dr.baseRtID)

	check := h.checkInstall(dr.baseRtID)
	for _, b := range check.blocking() {
		if b.GetKind() != blockerInstalling {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(b.GetDetail()))
		}
	}
	for _, left := range h.installLeftovers(dr.baseRtID) {
		if err := os.RemoveAll(left); err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("清不掉上次安装的残留 %s（可能被占用）: %w", left, err))
		}
	}

	destDir := h.runtimeBinDir(dr.baseRtID)
	stagingDir, err := os.MkdirTemp(h.acpBinsDir(), filepath.Base(destDir)+".staging-*")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	swapped := false
	defer func() {
		if !swapped {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	stagedExe, err := unpackRuntimeArtifact(dr.archive, stagingDir, dr.archiveFormat, dr.binarySubpath)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("解压失败: %w", err))
	}
	_ = os.Chmod(stagedExe, 0o755)
	relExe, err := filepath.Rel(stagingDir, stagedExe)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	vctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	version, min, err := h.probeProgram(vctx, dr.baseRtID, stagedExe)
	cancel()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("新程序跑不起来，没有替换旧版: %w", err))
	}
	if min != "" && adapterkit.CompareVersions(version, min) < 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("下载到的版本 %s 低于已测试的最低版本 %s，没有安装", version, min))
	}
	if err := writeInstallRecord(stagingDir, runtimeInstallRecord{
		Executable: filepath.ToSlash(relExe), Version: version, Source: dr.source, InstalledAtUnixMs: time.Now().UnixMilli(),
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	backupDir := ""
	if _, statErr := os.Stat(destDir); statErr == nil {
		backupDir = fmt.Sprintf("%s.old-%d", destDir, time.Now().UnixNano())
		if err := renameWithRetry(destDir, backupDir); err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("旧版目录换不下来（还有程序在用它）: %w", err))
		}
	}
	if err := renameWithRetry(stagingDir, destDir); err != nil {
		if backupDir != "" {
			if rbErr := renameWithRetry(backupDir, destDir); rbErr != nil {
				log.Printf("acp-host: roll back %s failed: %v", destDir, rbErr)
			}
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("切换到新版目录失败，已回到旧版: %w", err))
	}
	swapped = true
	if backupDir != "" {
		if err := os.RemoveAll(backupDir); err != nil {
			log.Printf("acp-host: old install %s stays for the next install to clean: %v", backupDir, err)
		}
	}
	archiveRemoved := false
	if err := os.Remove(dr.archive); err == nil {
		archiveRemoved = true
	} else {
		log.Printf("acp-host: remove the deployed package %s: %v", dr.archive, err)
	}
	installedExe := filepath.Join(destDir, relExe)

	h.invalidateRuntimeCache()
	var matched *acphostv1.AgentRuntimeDescriptor
	for _, r := range h.probeRuntimesFromAdapters(ctx) {
		if r.GetId() == dr.runtimeID {
			matched = r
			break
		}
	}
	return &acphostv1.InstallDownloadedRuntimeResponse{
		RuntimeId:               dr.runtimeID,
		InstalledExecutablePath: installedExe,
		Runtime:                 matched,
		InstalledVersion:        version,
		ArchiveRemoved:          archiveRemoved,
	}, nil
}

// renameWithRetry: on Windows a just-stopped program, or an antivirus scan of a new one, holds a file for a moment.
func renameWithRetry(from, to string) error {
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return err
}
