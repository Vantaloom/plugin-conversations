import * as React from "react"
import {
  AlertTriangleIcon,
  FolderOpenIcon,
  RefreshCwIcon,
  RotateCcwIcon,
} from "lucide-react"
import { DownloadTaskStatus } from "@vantaloom/contracts"
import { useContributions, useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { toast } from "@vantaloom/ui/components/sonner"
import { Switch } from "@vantaloom/ui/components/switch"
import { cn } from "@vantaloom/ui/lib/utils"

import { useArtifactDownloadState, useOptionalDownloads } from "@vantaloom/plugin-sdk/plugins/downloads/api"
import { useFilePicker } from "@vantaloom/plugin-sdk/shared/file-picker"
import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpRuntimeOverride,
  type AgentRuntime,
  type AgentRuntimesService,
  RuntimeBrandIcon,
} from "../../modules/acp/api"
import {
  ACP_AGENT_KINDS,
  type AcpAgentKindEntry,
  pickAcpAgentKind,
} from "../../modules/acp/extension-points"
import { NS } from "../i18n"
import { AdapterCardShell, AdapterFieldRow } from "./adapter-card"
import { agentVersionStanding } from "./agent-version"
import { RuntimeInstallAdvanced } from "./runtime-install-advanced"
import { RuntimeInstallPrimaryAction, RuntimeInstallStatusText } from "./runtime-install-status"
import { useRuntimeInstall } from "./use-runtime-install"

export { AdapterCardShell, AdapterFieldRow } from "./adapter-card"

const KNOWN_ORIGINS = new Set([
  "managed",
  "custom",
  "alias",
  "path",
  "vendor",
  "npm",
  "pnpm",
  "bun",
  "volta",
  "nvm",
  "fnm",
  "scoop",
  "winget",
  "homebrew",
])

const CHIP_CLASS =
  "shrink-0 rounded-md bg-foreground/[0.06] px-1.5 font-mono text-micro leading-5 text-muted-foreground"

export function RuntimeBinaryCard({
  runtimeId,
  defaultDisplayName,
  runtime,
  override,
  service,
  savePatch,
}: {
  runtimeId: string
  defaultDisplayName: string
  runtime: AgentRuntime | undefined
  override: AcpRuntimeOverride | undefined
  service: AgentRuntimesService | undefined
  savePatch: (patch: AcpRuntimeOverride) => Promise<boolean>
}) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const activeNodeId = service?.nodeId ?? ctx.backend?.nodeId ?? "local"
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const isBuiltinEngine =
    runtime?.kind === "builtin" ||
    Boolean(pickAcpAgentKind(agentKinds, runtimeId, runtime?.baseRuntimeId)?.isBuiltinEngine)
  const downloads = useOptionalDownloads()
  const filePicker = useFilePicker()
  const dlState = useArtifactDownloadState(`acp-runtime:${runtimeId}`)
  const sources = runtime?.installSources ?? []
  const canDownload = !isBuiltinEngine && Boolean(downloads) && sources.length > 0
  const displayName = runtime?.name ?? defaultDisplayName

  const install = useRuntimeInstall({
    runtimeId,
    runtime,
    service,
    downloads,
    callerName: displayName,
    enabled: canDownload,
  })

  const [execPath, setExecPath] = React.useState(override?.executablePath ?? "")
  const [redetecting, setRedetecting] = React.useState(false)
  const [retryingInstall, setRetryingInstall] = React.useState(false)

  React.useEffect(() => {
    setExecPath(override?.executablePath ?? "")
  }, [override?.executablePath])

  const reportError = React.useCallback(
    (err: unknown) => {
      toast.error(
        _t("adapter.toastActionFailed", {
          error: err instanceof Error ? err.message : String(err),
        })
      )
    },
    [_t]
  )

  const { refreshCheck } = install
  const handleRedetect = async () => {
    if (!service || redetecting) return
    setRedetecting(true)
    try {
      await service.refresh(activeNodeId)
      await refreshCheck()
    } catch (err) {
      reportError(err)
    } finally {
      setRedetecting(false)
    }
  }

  const handleBrowseExec = async () => {
    if (!filePicker) return
    try {
      const res = await filePicker.open({
        mode: "file",
        title: _t("adapter.execPathLabel"),
        machine: activeNodeId,
      })
      const picked = res?.paths[0]
      if (picked) {
        const ok = await savePatch({ runtimeId, executablePath: picked })
        if (ok) {
          setExecPath(picked)
        }
      }
    } catch (err) {
      reportError(err)
    }
  }

  const dlTask = dlState.task
  const callbackStatus = dlTask?.origin?.callbackStatus ?? ""
  const callbackMessage = dlTask?.origin?.callbackMessage ?? ""
  const dlCallbackFailed =
    Boolean(dlTask) && dlTask?.status === DownloadTaskStatus.COMPLETED && callbackStatus === "failed"
  const pendingInstall =
    Boolean(install.check?.pendingInstall) ||
    (dlTask?.status === DownloadTaskStatus.COMPLETED &&
      callbackStatus === "succeeded" &&
      callbackMessage === "deferred" &&
      !install.check)

  const dlPhase = `${dlTask?.id ?? ""}:${dlTask?.status ?? ""}:${callbackStatus}`
  React.useEffect(() => {
    if (dlPhase !== "::") void refreshCheck()
  }, [dlPhase, refreshCheck])

  const handleRetryFailedInstall = async () => {
    if (!dlTask || retryingInstall) return
    setRetryingInstall(true)
    try {
      if (downloads?.retryCallback) {
        await downloads.retryCallback(dlTask.id)
      } else {
        await install.startInstall()
      }
    } catch (err) {
      reportError(err)
    } finally {
      setRetryingInstall(false)
    }
  }

  const dlPercent = React.useMemo(() => {
    if (!dlTask || dlTask.totalBytes <= BigInt(0)) return 0
    return Math.min(
      100,
      Math.round((Number(dlTask.downloadedBytes) * 100) / Number(dlTask.totalBytes))
    )
  }, [dlTask])

  const downloading =
    dlState.isPendingConfirmation ||
    (dlTask !== undefined &&
      (dlTask.status === DownloadTaskStatus.ACTIVE ||
        dlTask.status === DownloadTaskStatus.PAUSED ||
        dlTask.status === DownloadTaskStatus.QUEUED))

  const installedVersion = install.check?.installedVersion ?? runtime?.installedVersion
  const standing = agentVersionStanding(installedVersion, runtime?.minVersion, runtime?.maxTestedVersion)
  const origin = runtime?.binaryOrigin
  const userFixedProgram = origin === "custom" || origin === "alias"
  const updateVersion =
    runtime?.installed && install.latest?.updateAvailable ? install.latest.version : undefined

  const blockingRows = install.sessionBlocker
    ? [install.sessionBlocker, ...install.blockers]
    : install.blockers

  const deploySessionBlocker =
    dlCallbackFailed && !install.sessionBlocker
      ? install.check?.blockers.find((b) => b.kind === "sessions" && b.blocking)
      : undefined
  const retryDeployWith = async (choice: "stop" | "idle") => {
    if (!dlTask || !downloads?.retryCallback || retryingInstall) return
    setRetryingInstall(true)
    try {
      service?.setInstallRetryChoice?.(
        dlTask.id,
        choice === "stop" ? { stopSessions: true } : { whenIdle: true }
      )
      await downloads.retryCallback(dlTask.id)
    } catch (err) {
      reportError(err)
    } finally {
      setRetryingInstall(false)
    }
  }
  const chooseForSessions = (choice: "stop" | "idle") =>
    deploySessionBlocker ? void retryDeployWith(choice) : void install.chooseForSessions(choice)
  const sessionRows = deploySessionBlocker ? [deploySessionBlocker, ...blockingRows] : blockingRows

  return (
    <AdapterCardShell
      title={_t("adapter.sectionInstall")}
      action={
        <>
          {dlCallbackFailed ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={retryingInstall}
              onClick={() => void handleRetryFailedInstall()}
            >
              <RotateCcwIcon className={cn(retryingInstall && "animate-spin")} />
              {_t("adapter.dlRetryInstall")}
            </Button>
          ) : null}

          {downloading ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() =>
                ctx.emit(
                  SETTINGS_EVENTS.open,
                  SETTINGS_DIALOG_IDS.extensions,
                  "downloads",
                  activeNodeId
                )
              }
            >
              {_t("adapter.openDownloadsPage")}
            </Button>
          ) : null}

          <RuntimeInstallPrimaryAction
            canDownload={canDownload}
            downloading={downloading}
            pendingInstall={pendingInstall}
            runtime={runtime}
            userFixedProgram={userFixedProgram}
            updateVersion={updateVersion}
            install={install}
          />

          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={redetecting}
            onClick={() => void handleRedetect()}
          >
            <RefreshCwIcon className={cn(redetecting && "animate-spin")} />
            {_t("adapter.redetect")}
          </Button>
        </>
      }
    >
      <AdapterFieldRow>
        <div className="flex min-w-0 items-center gap-2.5">
          <RuntimeBrandIcon
            runtimeId={runtimeId}
            baseRuntimeId={runtime?.baseRuntimeId}
            iconKey={runtime?.iconKey}
            customIconUrl={runtime?.customIconUrl}
            className="size-4 shrink-0"
          />
          <span className="shrink-0 text-body text-foreground">{displayName}</span>
          {installedVersion ? (
            standing === "too_old" && runtime?.minVersion ? (
              <Hint label={_t("install.minVersion", { version: runtime.minVersion })} side="top">
                <span className={cn(CHIP_CLASS, "text-warning-ink")}>{installedVersion}</span>
              </Hint>
            ) : standing === "untested_newer" ? (
              <Hint label={_t("install.newerThanTested")} side="top">
                <span className={CHIP_CLASS}>{installedVersion}</span>
              </Hint>
            ) : (
              <span className={CHIP_CLASS}>{installedVersion}</span>
            )
          ) : null}
          {runtime?.installed && origin && KNOWN_ORIGINS.has(origin) ? (
            <span className={cn(CHIP_CLASS, "font-sans")}>{_t(`install.origin.${origin}`)}</span>
          ) : null}
          {runtime?.resolvedExecutable ? (
            <span className="min-w-0 truncate font-mono text-label text-muted-foreground">
              {runtime.resolvedExecutable}
            </span>
          ) : runtime?.installHint ? (
            <span className="min-w-0 truncate font-mono text-label text-muted-foreground">
              {runtime.installHint}
            </span>
          ) : null}
        </div>
        <div className="shrink-0">
          <RuntimeInstallStatusText
            pendingInstall={pendingInstall}
            isPendingConfirmation={dlState.isPendingConfirmation}
            dlTask={dlTask}
            dlPercent={dlPercent}
            callbackStatus={callbackStatus}
            callbackMessage={callbackMessage}
            installError={install.installError}
            installed={Boolean(runtime?.installed)}
            standing={standing}
          />
        </div>
      </AdapterFieldRow>

      {sessionRows.map((b) => (
        <AdapterFieldRow key={`${b.kind}:${b.detail}`}>
          <span className="inline-flex min-w-0 items-center gap-2 text-body text-foreground">
            <AlertTriangleIcon className="size-4 shrink-0 text-warning-ink" />
            {b.paths.length > 0 ? (
              <Hint label={b.paths.join("\n")} side="top">
                <span className="truncate">{b.detail}</span>
              </Hint>
            ) : (
              <span className="truncate">{b.detail}</span>
            )}
          </span>
          {b.kind === "sessions" && (install.sessionBlocker || deploySessionBlocker) ? (
            <div className="flex shrink-0 items-center gap-1.5">
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={install.working || retryingInstall}
                onClick={() => chooseForSessions("idle")}
              >
                {_t("install.installWhenIdle")}
              </Button>
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={install.working || retryingInstall}
                onClick={() => chooseForSessions("stop")}
              >
                {_t("install.stopAndInstall")}
              </Button>
            </div>
          ) : null}
        </AdapterFieldRow>
      ))}

      {install.check?.lastInstallError ? (
        <AdapterFieldRow>
          <span className="inline-flex min-w-0 items-center gap-2 text-body text-destructive">
            <AlertTriangleIcon className="size-4 shrink-0" />
            <Hint label={install.check.lastInstallError} side="top">
              <span className="truncate">
                {_t("install.lastError", { error: install.check.lastInstallError })}
              </span>
            </Hint>
          </span>
        </AdapterFieldRow>
      ) : null}

      {isBuiltinEngine ? (
        <AdapterFieldRow>
          <span className="shrink-0 text-body text-foreground">
            {_t("adapter.builtinEngineRow")}
          </span>
          <span className="text-right text-label text-muted-foreground">
            {_t("adapter.builtinEngineDesc")}
          </span>
        </AdapterFieldRow>
      ) : (
        <>
          <AdapterFieldRow>
            <span className="shrink-0 text-body text-foreground">
              {_t("adapter.execPathLabel")}
            </span>
            <div className="flex min-w-0 flex-1 items-center justify-end gap-2">
              <Input
                value={execPath}
                onChange={(e) => setExecPath(e.target.value)}
                onBlur={() => {
                  if (execPath.trim() !== (override?.executablePath ?? "")) {
                    void savePatch({ runtimeId, executablePath: execPath.trim() })
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") e.currentTarget.blur()
                }}
                placeholder={_t("adapter.execPathPlaceholder")}
                className="h-8 max-w-80 font-mono text-label"
              />
              {filePicker ? (
                <Hint label={_t("adapter.browseExec")} side="top">
                  <button
                    type="button"
                    aria-label={_t("adapter.browseExec")}
                    onClick={() => void handleBrowseExec()}
                    className="vtl-press grid size-8 shrink-0 place-items-center rounded-lg border border-border bg-background text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                  >
                    <FolderOpenIcon className="size-4" />
                  </button>
                </Hint>
              ) : null}
            </div>
          </AdapterFieldRow>

          <AdapterFieldRow>
            <span className="shrink-0 text-body text-foreground">
              {_t("adapter.syncCapabilitiesLabel")}
            </span>
            <Switch
              checked={!(override?.disableContextSync ?? runtime?.contextSyncDisabled ?? false)}
              onCheckedChange={(checked) => {
                void savePatch({ runtimeId, disableContextSync: !checked })
              }}
              aria-label={_t("adapter.syncCapabilitiesLabel")}
            />
          </AdapterFieldRow>

          {canDownload ? (
            <RuntimeInstallAdvanced
              runtimeId={runtimeId}
              sources={sources}
              override={override}
              installDir={install.check?.installDir}
              savePatch={async (patch) => {
                const ok = await savePatch(patch)
                if (ok && runtime?.installed) void install.checkForUpdates(false)
                return ok
              }}
            />
          ) : null}
        </>
      )}
    </AdapterCardShell>
  )
}
