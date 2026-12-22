import * as React from "react"
import {
  AlertTriangleIcon,
  CheckCircle2Icon,
  DownloadIcon,
  Loader2Icon,
} from "lucide-react"
import { type DownloadTask, DownloadTaskStatus } from "@vantaloom/contracts"

import { Button } from "@vantaloom/ui/components/button"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { AgentRuntime } from "../../modules/acp/api"
import { NS } from "../i18n"
import type { agentVersionStanding } from "./agent-version"
import type { RuntimeInstallFlow } from "./use-runtime-install"

type VersionStanding = ReturnType<typeof agentVersionStanding>

export function RuntimeInstallStatusText({
  pendingInstall,
  isPendingConfirmation,
  dlTask,
  dlPercent,
  callbackStatus,
  callbackMessage,
  installError,
  installed,
  standing,
}: {
  pendingInstall: boolean
  isPendingConfirmation: boolean
  dlTask: DownloadTask | undefined
  dlPercent: number
  callbackStatus: string
  callbackMessage: string
  installError: string | null
  installed: boolean
  standing: VersionStanding
}) {
  const _t = useT(NS)

  if (pendingInstall) {
    return <span className="text-label text-warning-ink">{_t("install.statusWaitingIdle")}</span>
  }
  if (isPendingConfirmation) {
    return (
      <span className="inline-flex items-center gap-1.5 text-label text-info-ink">
        <Loader2Icon className="size-3.5 animate-spin" />
        {_t("adapter.dlPendingConfirm")}
      </span>
    )
  }
  if (dlTask) {
    if (dlTask.status === DownloadTaskStatus.QUEUED) {
      return (
        <span className="inline-flex items-center gap-1.5 text-label text-info-ink">
          <Loader2Icon className="size-3.5 animate-spin" />
          {_t("adapter.dlQueued")}
        </span>
      )
    }
    if (dlTask.status === DownloadTaskStatus.ACTIVE) {
      return (
        <span className="inline-flex items-center gap-1.5 text-label text-info-ink tabular-nums">
          <Loader2Icon className="size-3.5 animate-spin" />
          {_t("adapter.dlActive", { pct: String(dlPercent) })}
        </span>
      )
    }
    if (dlTask.status === DownloadTaskStatus.PAUSED) {
      return (
        <span className="text-label text-warning-ink tabular-nums">
          {_t("adapter.dlPaused", { pct: String(dlPercent) })}
        </span>
      )
    }
    if (
      dlTask.status === DownloadTaskStatus.COMPLETED &&
      callbackStatus === "failed" &&
      !installError
    ) {
      return (
        <span className="inline-flex max-w-80 items-center gap-1.5 text-label text-destructive">
          <AlertTriangleIcon className="size-3.5 shrink-0" />
          <span className="truncate">
            {_t("adapter.dlInstallFailed", {
              error: callbackMessage || _t("adapter.dlInstallFailedShort"),
            })}
          </span>
        </span>
      )
    }
    if (
      dlTask.status === DownloadTaskStatus.COMPLETED &&
      (callbackStatus === "" || callbackStatus === "pending" || callbackStatus === "processing")
    ) {
      return (
        <span className="inline-flex items-center gap-1.5 text-label text-info-ink">
          <Loader2Icon className="size-3.5 animate-spin" />
          {_t("adapter.dlInstalling")}
        </span>
      )
    }
    if (dlTask.status === DownloadTaskStatus.CANCELLED && !installed && !installError) {
      return <span className="text-label text-muted-foreground">{_t("adapter.dlCancelled")}</span>
    }
    if (dlTask.status === DownloadTaskStatus.FAILED && !installed && !installError) {
      return (
        <span className="text-label text-destructive">
          {_t("adapter.dlFailed", {
            error: dlTask.errorMessage || _t("adapter.dlInstallFailedShort"),
          })}
        </span>
      )
    }
  }
  if (!installed && installError) {
    return (
      <Hint label={installError} side="top">
        <span className="inline-flex max-w-80 items-center gap-1.5 text-label text-destructive">
          <AlertTriangleIcon className="size-3.5 shrink-0" />
          <span className="truncate">{_t("install.failedInline", { error: installError })}</span>
        </span>
      </Hint>
    )
  }
  if (installed) {
    if (standing === "too_old") {
      return (
        <span className="inline-flex items-center gap-1 text-label text-warning-ink">
          <AlertTriangleIcon className="size-3.5" />
          {_t("install.statusTooOld")}
        </span>
      )
    }
    return (
      <span className="inline-flex items-center gap-1 text-label text-success-ink">
        <CheckCircle2Icon className="size-3.5" />
        {_t("runtime.installed")}
      </span>
    )
  }
  return <span className="text-label text-warning-ink">{_t("runtime.notInstalled")}</span>
}

export function RuntimeInstallPrimaryAction({
  canDownload,
  downloading,
  pendingInstall,
  runtime,
  userFixedProgram,
  updateVersion,
  install,
}: {
  canDownload: boolean
  downloading: boolean
  pendingInstall: boolean
  runtime: AgentRuntime | undefined
  userFixedProgram: boolean
  updateVersion: string | undefined
  install: RuntimeInstallFlow
}) {
  const _t = useT(NS)
  if (!canDownload || downloading) return null
  if (pendingInstall) {
    return (
      <Button type="button" variant="outline" size="xs" onClick={() => void install.cancelWait()}>
        {_t("install.actionCancelWait")}
      </Button>
    )
  }
  if (!runtime?.installed) {
    return (
      <Button
        type="button"
        variant="outline"
        size="xs"
        disabled={install.working}
        onClick={() => void install.startInstall()}
      >
        {install.working ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
        {_t("install.actionInstall")}
      </Button>
    )
  }
  if (userFixedProgram) return null
  const updateErrorBadge = install.installError ? (
    <Hint label={_t("install.updateFailed", { error: install.installError })} side="top">
      <span className="inline-flex items-center gap-1 text-label text-destructive">
        <AlertTriangleIcon className="size-3.5 shrink-0" />
        {_t("install.updateFailedShort")}
      </span>
    </Hint>
  ) : null
  if (updateVersion) {
    const updateButton = (
      <Button
        type="button"
        variant="outline"
        size="xs"
        disabled={install.working}
        onClick={() => void install.startInstall()}
      >
        {install.working ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
        {_t("install.actionUpdate", { version: updateVersion })}
      </Button>
    )
    return updateErrorBadge ? (
      <span className="flex items-center gap-1.5">
        {updateErrorBadge}
        {updateButton}
      </span>
    ) : (
      updateButton
    )
  }
  const checkButton = (
    <Button
      type="button"
      variant="ghost"
      size="xs"
      disabled={install.checkingUpdate}
      onClick={() => void install.checkForUpdates(true)}
    >
      {install.checkingUpdate ? _t("install.actionChecking") : _t("install.actionCheck")}
    </Button>
  )
  if (updateErrorBadge) {
    return (
      <span className="flex items-center gap-1.5">
        {updateErrorBadge}
        {checkButton}
      </span>
    )
  }
  if (install.latestError) {
    return (
      <span className="flex items-center gap-1.5">
        <Hint label={_t("install.checkFailed", { error: install.latestError })} side="top">
          <span className="text-label text-destructive">{_t("install.checkFailedShort")}</span>
        </Hint>
        {checkButton}
      </span>
    )
  }
  if (install.latest?.version) {
    return (
      <span className="flex items-center gap-1.5">
        <span className="text-label text-muted-foreground">{_t("install.upToDate")}</span>
        {checkButton}
      </span>
    )
  }
  return checkButton
}
