// 一个会话的启动参数核查（parameter-audit.ts）连同两页要用的动作：把当前参数固化成快照、把智能体最新配置同步进来、
// 保存本会话专属的微调。会话设置里 ACP 的两页（「生效参数与漂移对比」「ACP 插件与身份」）各自调它。

import * as React from "react"
import { useContributions } from "@vantaloom/workbench-kernel"

import { toast } from "@vantaloom/ui/components/sonner"

import { useConversation, useConversationList, useConversations } from "../../../../builtin.conversations/ui/modules/conversation-data/api"
import { normalizeProxyBinding, useNetworkProxySnapshot } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpTrackMode,
  type ConversationLaunchSnapshot,
  conversationRuntimeId,
  parseConversationLaunchSnapshot,
  serializeConversationLaunchSnapshot,
  useAcpRuntimeOverrides,
  useAgentRuntimeList,
  useConversationTrackMode,
} from "../../modules/acp/api"
import { ACP_AGENT_KINDS, type AcpAgentKindEntry } from "../../modules/acp/extension-points"
import { NS } from "./i18n"
import { auditConversationParameters } from "./parameter-audit"

export function useConversationLaunchAudit(conversationId: string) {
  const _t = useT(NS)
  const conversations = useConversations()
  const allConversations = useConversationList()
  const snapshot = useConversation(conversationId)
  const record = allConversations.find((c) => c.id === conversationId) ?? snapshot.record
  const nodeId = record.machine || "local"
  const machineFilter = React.useMemo(
    () => (record.machine ? { id: record.machine } : undefined),
    [record.machine]
  )
  const runtimes = useAgentRuntimeList(machineFilter)
  const overrides = useAcpRuntimeOverrides(nodeId)
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const proxySnap = useNetworkProxySnapshot(nodeId)
  const fallbackTrack = useConversationTrackMode(conversationId, conversationRuntimeId(record), nodeId)

  const resolveProxyLabel = React.useCallback(
    (proxyId: string): string => {
      // 旧的「订阅 id::成员名」绑定现在就是那个订阅（L63）。
      const clean = normalizeProxyBinding(proxyId)
      if (!clean || clean === "default") return _t("params.valDefaultProxy")
      if (clean === "direct") return _t("params.valDirectNoProxy")
      const optHit = proxySnap.options.find((o) => o.proxyId === clean)
      if (optHit?.label) return optHit.label
      const itemHit = proxySnap.items.find((i) => i.id === clean)
      if (itemHit?.name) return itemHit.name
      return clean
    },
    [_t, proxySnap.items, proxySnap.options]
  )

  const formatters = React.useMemo(
    () => ({
      formatTrack: (track: AcpTrackMode) =>
        track === "official"
          ? _t("params.valTrackOfficial")
          : track === "direct"
            ? _t("params.valTrackDirect")
            : _t("params.valTrackGateway"),
      formatAlias: (alias: string) => alias || _t("params.valEmptyAlias"),
      formatExec: (execPath: string, resolvedBinary?: string) =>
        execPath
          ? execPath
          : resolvedBinary
            ? _t("params.valAutoExec", { resolved: resolvedBinary })
            : _t("params.valAutoExecPlain"),
      formatProxy: resolveProxyLabel,
      formatNativePolicy: (track: AcpTrackMode, preserveNative: boolean) => {
        if (track === "official" || track === "direct") {
          return _t("params.valNativeLocked")
        }
        return preserveNative ? _t("params.valNativePreserved") : _t("params.valNativeStripped")
      },
      formatDirectUrl: (url: string) => url || _t("params.valEmptyUrl"),
      formatDirectOptions: (options: NonNullable<ConversationLaunchSnapshot["directOptions"]>) =>
        Object.entries(options).map(([name, value]) => `${name}=${value}`).join(", ") ||
        _t("params.valDefaultOptions"),
      formatModelScope: ({
        activeModel,
        poolKey,
        allowedCount,
      }: {
        activeModel?: string
        poolKey: string
        allowedCount: number
      }) => {
        const modelText = activeModel || _t("params.valModelAuto")
        if (allowedCount > 0) {
          return _t("params.valModelScopeWhitelist", { model: modelText, count: String(allowedCount) })
        }
        return _t("params.valModelScopePool", { model: modelText, pool: poolKey })
      },
    }),
    [_t, resolveProxyLabel]
  )

  const audit = React.useMemo(
    () =>
      auditConversationParameters({
        record,
        runtimes,
        overrides,
        fallbackTrackMode: fallbackTrack,
        adapterCatalog: agentKinds,
        formatters,
      }),
    [agentKinds, fallbackTrack, formatters, overrides, record, runtimes]
  )

  const buildSnapshotFromCurrentAudit = React.useCallback(
    (overridesPatch?: Partial<ConversationLaunchSnapshot>): string => {
      // 新建时定下的权限档跟着会话走：重冻快照时原样留下（老会话没有就不加，L75）。
      const createdMode = parseConversationLaunchSnapshot(record.launchConfigJson)?.permissionModeId
      const nextSnap: ConversationLaunchSnapshot = {
        version: 1,
        capturedAtUnixMs: Date.now(),
        sourceKind: audit.sourceKind,
        runtimeId: audit.runtimeId,
        baseRuntimeId: audit.baseRuntimeId,
        adapterPluginId: audit.adapterPluginId,
        sourceDisplayName: audit.sourceDisplayName,
        trackMode: audit.effectiveTrack,
        executablePath: audit.effectiveExecutablePath,
        launchAlias: audit.effectiveAlias,
        proxyId: audit.effectiveProxyId,
        preserveNativeToolsInGateway: audit.effectivePreserveNative,
        directBaseUrl: "",
        directOptions: audit.effectiveDirectOptions,
        ...(createdMode ? { permissionModeId: createdMode } : {}),
        ...overridesPatch,
      }
      return serializeConversationLaunchSnapshot(nextSnap)
    },
    [audit, record.launchConfigJson]
  )

  const freezeCurrent = React.useCallback(() => {
    const json = buildSnapshotFromCurrentAudit()
    conversations.update(conversationId, { launchConfigJson: json })
    toast.success(_t("params.frozenToast"))
  }, [_t, buildSnapshotFromCurrentAudit, conversationId, conversations])

  const syncLatest = React.useCallback(() => {
    const rt = runtimes.find((r) => r.id === audit.runtimeId)
    const ov = overrides.find((o) => o.runtimeId === audit.runtimeId)
    const latestName = (ov?.displayName || rt?.name || audit.sourceDisplayName).trim()
    const json = buildSnapshotFromCurrentAudit({
      sourceDisplayName: latestName,
      directOptions: audit.latestDirectOptions ?? audit.effectiveDirectOptions,
      executablePath: (ov?.executablePath ?? "").trim(),
      resolvedBinaryPath: rt?.resolvedExecutable?.trim() || undefined,
      launchAlias: (ov?.launchAlias ?? rt?.activeLaunchAlias ?? "").trim(),
      proxyId: ((ov?.proxyId ?? rt?.proxyId ?? "") === "default"
        ? ""
        : (ov?.proxyId ?? rt?.proxyId ?? "")
      ).trim(),
      preserveNativeToolsInGateway:
        ov?.preserveNativeToolsInGateway ?? rt?.preserveNativeToolsInGateway ?? true,
    })
    conversations.update(conversationId, {
      runtimeName: latestName,
      launchConfigJson: json,
    })
    toast.success(_t("params.syncedToast"))
  }, [_t, audit, buildSnapshotFromCurrentAudit, conversationId, conversations, overrides, runtimes])

  const saveOverride = React.useCallback(
    (patch: Partial<ConversationLaunchSnapshot>) => {
      const json = buildSnapshotFromCurrentAudit(patch)
      conversations.update(conversationId, { launchConfigJson: json })
      toast.success(_t("params.savedOverrideToast"))
    },
    [_t, buildSnapshotFromCurrentAudit, conversationId, conversations]
  )

  return {
    audit,
    runtimes,
    proxyEnabled: proxySnap.enabled,
    freezeCurrent,
    syncLatest,
    saveOverride,
  }
}
