import { create } from "@bufbuild/protobuf"
import {
  AcpHostService,
  CancelRuntimeInstallRequestSchema,
  CheckRuntimeInstallRequestSchema,
  CommandMetaSchema,
  InstallDownloadedRuntimeRequestSchema,
  NodeTargetSchema,
  ProbeRuntimeModelsRequestSchema,
  QosTier,
  QueryRuntimeQuotaRequestSchema,
  ResolveRuntimeDownloadRequestSchema,
  SetNextTurnSettingsRequestSchema,
  StopRuntimeSessionsRequestSchema,
} from "@vantaloom/contracts"
import type { Context } from "@vantaloom/workbench-kernel"

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type {
  AcpOfficialModel,
  AcpRuntimeQuotaSnapshot,
  AcpTrackMode,
  RuntimeDownloadOptions,
  RuntimeDownloadResolution,
  RuntimeInstallCheck,
  RuntimeInstallOptions,
  RuntimeInstallResult,
} from "../../modules/acp/api"
import { NS } from "../i18n"
import { mapOfficialModel, toProtoTrackMode } from "./runtime-overrides-client"

export function makeAcpCmdMeta(nodeId: string) {
  return create(CommandMetaSchema, {
    commandId: `acp-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`,
    targetNodeId: nodeId,
    qos: QosTier.P0_INTERACTIVE,
  })
}

function acpClientForNode(ctx: Context, cleanNode: string) {
  return ctx.backend.forNode(cleanNode).transport.client(AcpHostService)
}

export async function rpcProbeRuntimeModels(
  ctx: Context,
  cleanNode: string,
  runtimeId: string,
  trackMode: AcpTrackMode
): Promise<{ models: readonly AcpOfficialModel[]; warning?: string }> {
  const res = await acpClientForNode(ctx, cleanNode).probeRuntimeModels(
    create(ProbeRuntimeModelsRequestSchema, {
      meta: makeAcpCmdMeta(cleanNode),
      runtimeId,
      trackMode: toProtoTrackMode(trackMode),
    })
  )
  const rawList = res.models.length > 0 ? res.models : res.officialModels
  return {
    models: Object.freeze(rawList.map(mapOfficialModel)),
    warning: res.warningMessage || undefined,
  }
}

export async function rpcResolveRuntimeDownload(
  ctx: Context,
  cleanNode: string,
  runtimeId: string,
  options?: RuntimeDownloadOptions
): Promise<RuntimeDownloadResolution> {
  const res = await acpClientForNode(ctx, cleanNode).resolveRuntimeDownload(
    create(ResolveRuntimeDownloadRequestSchema, {
      target: create(NodeTargetSchema, { nodeId: cleanNode }),
      runtimeId: runtimeId.trim(),
      proxyId: options?.proxyId ?? "",
      source: options?.source ?? "",
      channel: options?.channel ?? "",
      version: options?.version ?? "",
      mirrorPrefix: options?.mirrorPrefix ?? "",
      forceRefresh: Boolean(options?.forceRefresh),
    })
  )
  return {
    available: res.available,
    downloadUrl: res.downloadUrl,
    suggestedFilename: res.suggestedFilename,
    expectedSha256: res.expectedSha256 || undefined,
    version: res.version || undefined,
    archiveFormat: res.archiveFormat || "raw",
    binarySubpath: res.binarySubpath || "",
    notes: res.notes || undefined,
    source: res.source || undefined,
    channel: res.channel || undefined,
    installedVersion: res.installedVersion || undefined,
    updateAvailable: res.updateAvailable,
    downloadDir: res.downloadDir || undefined,
    proxyId: res.proxyId || undefined,
  }
}

export async function rpcCheckRuntimeInstall(
  ctx: Context,
  cleanNode: string,
  runtimeId: string
): Promise<RuntimeInstallCheck> {
  const res = await acpClientForNode(ctx, cleanNode).checkRuntimeInstall(
    create(CheckRuntimeInstallRequestSchema, {
      target: create(NodeTargetSchema, { nodeId: cleanNode }),
      runtimeId: runtimeId.trim(),
    })
  )
  return {
    ready: res.ready,
    blockers: Object.freeze(
      res.blockers.map((b) => ({
        kind: b.kind,
        detail: b.detail,
        count: b.count,
        paths: Object.freeze([...b.paths]),
        blocking: b.blocking,
      }))
    ),
    installDir: res.installDir,
    pendingInstall: res.pendingInstall,
    lastInstallError: res.lastInstallError || undefined,
    resolvedPath: res.resolvedPath || undefined,
    installedVersion: res.installedVersion || undefined,
    versionError: res.versionError || undefined,
    managed: res.managed,
  }
}

export async function rpcStopRuntimeSessions(
  ctx: Context,
  cleanNode: string,
  runtimeId: string
): Promise<number> {
  const res = await acpClientForNode(ctx, cleanNode).stopRuntimeSessions(
    create(StopRuntimeSessionsRequestSchema, {
      meta: makeAcpCmdMeta(cleanNode),
      runtimeId: runtimeId.trim(),
    })
  )
  return res.stopped
}

export async function rpcCancelRuntimeInstall(
  ctx: Context,
  cleanNode: string,
  runtimeId: string
): Promise<void> {
  await acpClientForNode(ctx, cleanNode).cancelRuntimeInstall(
    create(CancelRuntimeInstallRequestSchema, {
      meta: makeAcpCmdMeta(cleanNode),
      runtimeId: runtimeId.trim(),
    })
  )
}

export async function rpcInstallDownloadedRuntime(
  ctx: Context,
  cleanNode: string,
  runtimeId: string,
  downloadedFilePath: string,
  archiveFormat: string | undefined,
  binarySubpath: string | undefined,
  options: RuntimeInstallOptions | undefined,
  onInstalledRefresh: () => Promise<void>,
  onDeferredEmit: () => void
): Promise<RuntimeInstallResult> {
  const res = await acpClientForNode(ctx, cleanNode).installDownloadedRuntime(
    create(InstallDownloadedRuntimeRequestSchema, {
      meta: makeAcpCmdMeta(cleanNode),
      runtimeId: runtimeId.trim(),
      downloadedFilePath,
      archiveFormat: archiveFormat ?? "",
      binarySubpath: binarySubpath ?? "",
      whenIdle: Boolean(options?.whenIdle),
      stopSessions: Boolean(options?.stopSessions),
      version: options?.version ?? "",
      source: options?.source ?? "",
    })
  )
  if (res.deferred) {
    onDeferredEmit()
    return { deferred: true }
  }
  if (!res.installedExecutablePath?.trim()) {
    throw new Error(t(NS, "error.installEmptyPath"))
  }
  await onInstalledRefresh()
  return {
    deferred: false,
    executablePath: res.installedExecutablePath,
    version: res.installedVersion || undefined,
  }
}

export async function rpcSetNextTurnSettings(
  ctx: Context,
  cleanNode: string,
  conversationId: string,
  settings: { modelId: string; modeId: string; effort: string }
): Promise<void> {
  await acpClientForNode(ctx, cleanNode).setNextTurnSettings(
    create(SetNextTurnSettingsRequestSchema, {
      meta: makeAcpCmdMeta(cleanNode),
      conversationId,
      modelId: settings.modelId,
      modeId: settings.modeId,
      effort: settings.effort,
    })
  )
}

export async function rpcQueryRuntimeQuota(
  ctx: Context,
  cleanNode: string,
  runtimeId: string,
  options?: {
    conversationId?: string
    launchConfigJson?: string
    forceRefresh?: boolean
  }
): Promise<AcpRuntimeQuotaSnapshot> {
  const res = await acpClientForNode(ctx, cleanNode).queryRuntimeQuota(
    create(QueryRuntimeQuotaRequestSchema, {
      target: create(NodeTargetSchema, { nodeId: cleanNode }),
      runtimeId: runtimeId.trim(),
      conversationId: options?.conversationId ?? "",
      forceRefresh: Boolean(options?.forceRefresh),
      launchConfigJson: options?.launchConfigJson ?? "",
    })
  )
  return {
    runtimeId: res.runtimeId || runtimeId.trim(),
    subscriptionType: res.subscriptionType || undefined,
    windows: Object.freeze(
      res.windows.map((w) => ({
        key: w.key,
        label: w.label,
        usedPercent: w.usedPercent,
        resetsAtUnixMs: w.resetsAtUnixMs !== 0n ? Number(w.resetsAtUnixMs) : undefined,
        windowDurationMins: w.windowDurationMins || undefined,
        status: w.status || undefined,
      }))
    ),
    fetchedAtUnixMs: res.fetchedAtUnixMs !== 0n ? Number(res.fetchedAtUnixMs) : Date.now(),
    errorMessage: res.errorMessage || undefined,
  }
}
