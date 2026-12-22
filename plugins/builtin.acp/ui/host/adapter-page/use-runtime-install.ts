// L42：一个适配器的智能体程序怎么装 / 更新——装前检查（会话占用、文件占用、磁盘、权限）、按存好的下载偏好解析下载包、
// 交给下载插件（预填来源、代理、校验值、落到宿主自己的下载目录），以及打开页面时查一次有没有新版本（宿主缓存 10 分钟）。

import * as React from "react"

import { toast } from "@vantaloom/ui/components/sonner"

import type { DownloadsFrontendService } from "@vantaloom/plugin-sdk/plugins/downloads/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type {
  AgentRuntime,
  AgentRuntimesService,
  RuntimeDownloadResolution,
  RuntimeInstallBlocker,
  RuntimeInstallCheck,
} from "../../modules/acp/api"
import { NS } from "../i18n"
import type { RuntimeDownloadCallbackMeta } from "../service/runtime-download-installer"

export interface RuntimeInstallFlow {
  check: RuntimeInstallCheck | null
  latest: RuntimeDownloadResolution | null
  latestError: string | null
  installError: string | null
  checkingUpdate: boolean
  working: boolean
  /** 装前检查挡住的原因（不含会话）。 */
  blockers: readonly RuntimeInstallBlocker[]
  /** 被 Vantaloom 自己的会话挡住，等用户选「停止并安装」或「空闲时安装」。 */
  sessionBlocker: RuntimeInstallBlocker | null
  startInstall: () => Promise<void>
  chooseForSessions: (choice: "stop" | "idle") => Promise<void>
  checkForUpdates: (force: boolean) => Promise<void>
  cancelWait: () => Promise<void>
  refreshCheck: () => Promise<void>
}

const TRANSPORT_PREFIX =
  /^(?:\[[a-z_]+\]\s*|(?:canceled|unknown|invalid_argument|deadline_exceeded|not_found|already_exists|permission_denied|resource_exhausted|failed_precondition|aborted|out_of_range|unimplemented|internal|unavailable|data_loss|unauthenticated):\s+|acp rpc error -?\d+:\s*)/

export function formatInstallError(err: unknown): string {
  const raw =
    err && typeof err === "object" && typeof (err as { rawMessage?: unknown }).rawMessage === "string"
      ? (err as { rawMessage: string }).rawMessage
      : err instanceof Error && err.message
        ? err.message
        : String(err)
  let text = raw.trim()
  for (let next = text.replace(TRANSPORT_PREFIX, ""); next !== text; next = text.replace(TRANSPORT_PREFIX, "")) {
    text = next.trim()
  }
  return text || raw.trim()
}

export function useRuntimeInstall({
  runtimeId,
  runtime,
  service,
  downloads,
  callerName,
  enabled,
}: {
  runtimeId: string
  runtime: AgentRuntime | undefined
  service: AgentRuntimesService | undefined
  downloads: DownloadsFrontendService | undefined
  callerName: string
  /** 这个适配器能经下载插件安装（有下载来源、不是内置引擎、下载插件在）。 */
  enabled: boolean
}): RuntimeInstallFlow {
  const _t = useT(NS)
  const activeNodeId = service?.nodeId ?? "local"
  const [check, setCheck] = React.useState<RuntimeInstallCheck | null>(null)
  const [latest, setLatest] = React.useState<RuntimeDownloadResolution | null>(null)
  const [latestError, setLatestError] = React.useState<string | null>(null)
  const [installError, setInstallError] = React.useState<string | null>(null)
  const [checkingUpdate, setCheckingUpdate] = React.useState(false)
  const [working, setWorking] = React.useState(false)
  const [blockers, setBlockers] = React.useState<readonly RuntimeInstallBlocker[]>([])
  const [sessionBlocker, setSessionBlocker] = React.useState<RuntimeInstallBlocker | null>(null)
  const workingRef = React.useRef(false)

  const reportError = React.useCallback(
    (err: unknown) => {
      toast.error(_t("adapter.toastActionFailed", { error: formatInstallError(err) }))
    },
    [_t]
  )

  const refreshCheck = React.useCallback(async () => {
    if (!enabled || !service?.checkInstall) return
    try {
      setCheck(await service.checkInstall(runtimeId, activeNodeId))
    } catch (err) {
      reportError(err)
    }
  }, [activeNodeId, enabled, reportError, runtimeId, service])

  const checkForUpdates = React.useCallback(
    async (force: boolean) => {
      if (!enabled || !service) return
      setCheckingUpdate(true)
      if (force) setInstallError(null)
      try {
        setLatest(await service.resolveDownload(runtimeId, { forceRefresh: force }, activeNodeId))
        setLatestError(null)
      } catch (err) {
        setLatestError(formatInstallError(err))
      } finally {
        setCheckingUpdate(false)
      }
    },
    [activeNodeId, enabled, runtimeId, service]
  )

  const installed = Boolean(runtime?.installed)
  const installedVersion = runtime?.installedVersion
  const resolvedPath = runtime?.resolvedExecutable
  const wasInstalled = React.useRef(installed)
  const prevVersion = React.useRef(installedVersion)
  const prevRuntimeId = React.useRef(runtimeId)
  React.useEffect(() => {
    if (prevRuntimeId.current !== runtimeId) {
      prevRuntimeId.current = runtimeId
      wasInstalled.current = installed
      prevVersion.current = installedVersion
      setInstallError(null)
      return
    }
    if ((!wasInstalled.current && installed) || (installed && installedVersion !== prevVersion.current)) {
      setInstallError(null)
    }
    wasInstalled.current = installed
    prevVersion.current = installedVersion
  }, [installed, installedVersion, runtimeId])

  React.useEffect(() => {
    void refreshCheck()
    if (installed) void checkForUpdates(false)
  }, [checkForUpdates, installed, refreshCheck, resolvedPath])

  // A waiting install lands when the sessions end (the host polls): look every 5 s while one waits, and re-read the
  // agent list once it has landed.
  const pending = Boolean(check?.pendingInstall)
  const wasPending = React.useRef(false)
  React.useEffect(() => {
    if (wasPending.current && !pending && service) {
      void service.refresh(activeNodeId).catch(reportError)
    }
    wasPending.current = pending
    if (!pending) return
    const timer = setInterval(() => void refreshCheck(), 5000)
    return () => clearInterval(timer)
  }, [activeNodeId, pending, refreshCheck, reportError, service])

  const requestDownload = React.useCallback(
    async (choice: { whenIdle?: boolean; stopSessions?: boolean }) => {
      if (!service || !downloads) return
      const info = await service.resolveDownload(runtimeId, undefined, activeNodeId)
      setLatest(info)
      if (!info.available || !info.downloadUrl) {
        const notes = info.notes ?? runtimeId
        setInstallError(notes)
        toast.info(_t("install.toastUnavailable", { notes }))
        return
      }
      const meta: RuntimeDownloadCallbackMeta = {
        runtimeId,
        nodeId: activeNodeId,
        archiveFormat: info.archiveFormat,
        binarySubpath: info.binarySubpath,
        version: info.version,
        source: info.source,
        whenIdle: choice.whenIdle,
        stopSessions: choice.stopSessions,
      }
      downloads.requestPluginDownload({
        callerPluginId: "builtin.acp",
        callerPluginName: callerName,
        artifactKey: `acp-runtime:${runtimeId}`,
        url: info.downloadUrl,
        suggestedFilename: info.suggestedFilename,
        expectedSha256: info.expectedSha256,
        destDir: info.downloadDir,
        proxyId: info.proxyId,
        nodeId: activeNodeId,
        callbackMetaJson: JSON.stringify(meta),
      })
      setInstallError(null)
    },
    [_t, activeNodeId, callerName, downloads, runtimeId, service]
  )

  const startInstall = React.useCallback(async () => {
    if (!service?.checkInstall || workingRef.current) return
    workingRef.current = true
    setWorking(true)
    setInstallError(null)
    setBlockers([])
    setSessionBlocker(null)
    try {
      const c = await service.checkInstall(runtimeId, activeNodeId)
      setCheck(c)
      const blocking = c.blockers.filter((b) => b.blocking)
      const others = blocking.filter((b) => b.kind !== "sessions")
      if (others.length > 0) {
        setBlockers(others)
        return
      }
      const sessions = blocking.find((b) => b.kind === "sessions")
      if (sessions) {
        setSessionBlocker(sessions)
        return
      }
      await requestDownload({})
    } catch (err) {
      setInstallError(formatInstallError(err))
      reportError(err)
    } finally {
      workingRef.current = false
      setWorking(false)
    }
  }, [reportError, requestDownload, runtimeId, service])

  const chooseForSessions = React.useCallback(
    async (choice: "stop" | "idle") => {
      if (workingRef.current) return
      workingRef.current = true
      setWorking(true)
      setInstallError(null)
      setSessionBlocker(null)
      try {
        await requestDownload(choice === "stop" ? { stopSessions: true } : { whenIdle: true })
      } catch (err) {
        setInstallError(formatInstallError(err))
        reportError(err)
      } finally {
        workingRef.current = false
        setWorking(false)
      }
    },
    [reportError, requestDownload]
  )

  const cancelWait = React.useCallback(async () => {
    if (!service?.cancelPendingInstall) return
    try {
      await service.cancelPendingInstall(runtimeId, activeNodeId)
    } catch (err) {
      reportError(err)
    }
    await refreshCheck()
  }, [activeNodeId, refreshCheck, reportError, runtimeId, service])

  return {
    check,
    latest,
    latestError,
    installError,
    checkingUpdate,
    working,
    blockers,
    sessionBlocker,
    startInstall,
    chooseForSessions,
    checkForUpdates,
    cancelWait,
    refreshCheck,
  }
}
