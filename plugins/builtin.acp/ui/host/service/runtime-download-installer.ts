import type { Context } from "@vantaloom/workbench-kernel"

import { DOWNLOADS_SERVICE, type DownloadsFrontendService } from "@vantaloom/plugin-sdk/plugins/downloads/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type { RuntimeInstallOptions, RuntimeInstallResult } from "../../modules/acp/api"
import { NS } from "../i18n"

export interface RuntimeDownloadCallbackMeta {
  runtimeId?: string
  archiveFormat?: string
  binarySubpath?: string
  nodeId?: string
  /** L42：下载时解析到的版本与来源；被会话挡住时空闲再装 / 先停掉会话。 */
  version?: string
  source?: string
  whenIdle?: boolean
  stopSessions?: boolean
}

export function bindRuntimeDownloadInstaller(
  ctx: Context,
  installDownloaded: (
    runtimeId: string,
    downloadedFilePath: string,
    archiveFormat?: string,
    binarySubpath?: string,
    nodeId?: string,
    options?: RuntimeInstallOptions
  ) => Promise<RuntimeInstallResult>,
  /** A choice the user made for retrying this task's deploy (sessions were in the way), taken once. */
  takeRetryChoice: (
    taskId: string
  ) => Pick<RuntimeInstallOptions, "whenIdle" | "stopSessions"> | undefined
): () => void {
  let boundService: DownloadsFrontendService | undefined
  let dlUnsub: (() => void) | null = null

  const syncDownloadsBinding = () => {
    const currentDl = ctx.get(DOWNLOADS_SERVICE) as DownloadsFrontendService | undefined
    if (currentDl === boundService) return

    if (dlUnsub) {
      dlUnsub()
      dlUnsub = null
    }
    boundService = currentDl
    if (!currentDl) return

    dlUnsub = currentDl.registerCallbackHandler("builtin.acp", async (task) => {
      const metaRaw = task.origin?.callbackMetaJson?.trim() ?? ""
      let parsed: RuntimeDownloadCallbackMeta = {}
      if (metaRaw) {
        try {
          const obj = JSON.parse(metaRaw) as unknown
          if (!obj || typeof obj !== "object" || Array.isArray(obj)) {
            throw new Error(t(NS, "error.invalidDownloadCallbackMeta"))
          }
          parsed = obj as RuntimeDownloadCallbackMeta
        } catch (err) {
          console.error("[acp] malformed download callbackMetaJson:", err)
          ctx.shell?.record("acp", `malformed download callbackMetaJson for task ${task.id}`)
          throw new Error(t(NS, "error.invalidDownloadCallbackMeta"))
        }
      }

      const rtId = (
        parsed.runtimeId ||
        (task.origin?.artifactKey?.startsWith("acp-runtime:")
          ? task.origin.artifactKey.slice("acp-runtime:".length)
          : "")
      ).trim()

      if (!rtId || !task.destPath?.trim()) {
        ctx.shell?.record("acp", `missing runtimeId or destPath on download task ${task.id}`)
        throw new Error(t(NS, "error.invalidDownloadCallbackMeta"))
      }

      const targetNodeId = (task.nodeId || parsed.nodeId || "local").trim() || "local"
      const result = await installDownloaded(
        rtId,
        task.destPath,
        parsed.archiveFormat,
        parsed.binarySubpath,
        targetNodeId,
        {
          version: parsed.version,
          source: parsed.source,
          whenIdle: parsed.whenIdle,
          stopSessions: parsed.stopSessions,
          ...takeRetryChoice(task.id),
        }
      )
      if (result.deferred) {
        return "deferred"
      }
      if (!result.executablePath?.trim()) {
        throw new Error(t(NS, "error.installEmptyPath"))
      }
      return `installed:${result.executablePath}`
    })
  }

  const unsubPlugins = ctx.plugins.subscribe(syncDownloadsBinding)
  syncDownloadsBinding()

  return () => {
    unsubPlugins()
    if (dlUnsub) {
      dlUnsub()
      dlUnsub = null
    }
    boundService = undefined
  }
}
