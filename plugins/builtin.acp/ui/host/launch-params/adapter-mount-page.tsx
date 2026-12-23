// 会话设置里的「ACP 插件与身份」：这个会话挂的 ACP 适配器插件（启用没有、程序找到没有、工具统辖层级）、启动它的智能体身份、
// 锁定的模型池与启动参数固化状态。经 conversation-settings 的 CONVERSATION_SETTINGS_PAGES 登记（acp/index.tsx）。

import * as React from "react"
import { AlertTriangleIcon, CheckCircle2Icon, LockIcon } from "lucide-react"
import { useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

import { Button } from "@vantaloom/ui/components/button"
import { cn } from "@vantaloom/ui/lib/utils"

import {
  ConversationSettingsCard,
  ConversationSettingsRow,
  formatConversationSettingsTime,
} from "../../../../builtin.conversations/ui/modules/conversation-settings/api"
import { CONVERSATION_SETTINGS_EVENTS } from "../../../../builtin.conversations/ui/modules/conversation-settings/extension-points"
import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"

import { type AgentRuntime, RuntimeBrandIcon } from "../../modules/acp/api"
import { NS } from "./i18n"
import type { ConversationParameterAuditResult } from "./parameter-audit"
import { useConversationLaunchAudit } from "./use-conversation-launch-audit"

export function AdapterMountPage({ conversationId }: { conversationId: string }) {
  const ctx = useWorkbench()
  const managedPlugins = useManagedPlugins()
  const { audit, runtimes, freezeCurrent } = useConversationLaunchAudit(conversationId)
  return (
    <AdapterMountView
      audit={audit}
      runtimes={runtimes}
      managedPlugins={managedPlugins}
      onFreezeCurrent={freezeCurrent}
      onOpenGlobalAdapterSettings={() => {
        const pageId = `acp-${audit.baseRuntimeId}`
        ctx.emit(CONVERSATION_SETTINGS_EVENTS.close)
        ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, pageId)
      }}
    />
  )
}

function AdapterMountView({
  audit,
  runtimes,
  managedPlugins,
  onFreezeCurrent,
  onOpenGlobalAdapterSettings,
}: {
  audit: ConversationParameterAuditResult
  runtimes: readonly AgentRuntime[]
  managedPlugins: ReturnType<typeof useManagedPlugins>
  onFreezeCurrent: () => void
  onOpenGlobalAdapterSettings: () => void
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const rt = runtimes.find((r) => r.id === audit.runtimeId)
  const baseRt = runtimes.find((r) => r.id === audit.baseRuntimeId)
  const pluginRecord = managedPlugins.find((p) => p.id === audit.adapterPluginId)
  const pluginEnabled = pluginRecord ? pluginRecord.enabled : true
  const builtin = audit.sourceKind === "builtin_vantaloom"
  const runtimeInstalled = builtin || Boolean((rt ?? baseRt)?.installed)
  const govTier = (rt ?? baseRt)?.governanceTier

  const govLabel =
    builtin
      ? _t("acp.govBuiltin")
      : govTier === "L1"
        ? _t("acp.govL1")
        : govTier === "L3"
          ? _t("acp.govL3")
          : _t("acp.govL2")

  const sourceKindLabel =
    audit.sourceKind === "builtin_vantaloom"
      ? _t("acp.sourceBuiltin")
      : audit.sourceKind === "derived_agent"
        ? _t("acp.sourceDerived")
        : audit.sourceKind === "custom_client"
          ? _t("acp.sourceCustom")
          : _t("acp.sourceGlobal")

  const resolvedBinary = (rt ?? baseRt)?.resolvedExecutable

  return (
    <div className="flex flex-col gap-6">
      <ConversationSettingsCard
        title={_t("acp.cardMountedPlugin")}
        action={
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={onOpenGlobalAdapterSettings}
          >
            {_t("acp.openPluginSettings")}
          </Button>
        }
      >
        <ConversationSettingsRow>
          <div className="flex min-w-0 items-center gap-2.5">
            <RuntimeBrandIcon
              runtimeId={audit.runtimeId}
              baseRuntimeId={audit.baseRuntimeId}
              iconKey={rt?.iconKey}
              customIconUrl={rt?.customIconUrl}
              className="size-4 shrink-0"
            />
            <span className="truncate text-body font-medium text-foreground">
              {pluginRecord ? tl(pluginRecord.name) : `ACP · ${audit.baseRuntimeId}`}
            </span>
          </div>
          {!pluginEnabled ? (
            <span className="inline-flex items-center gap-1.5 text-label text-destructive">
              <AlertTriangleIcon className="size-3.5" />
              {_t("acp.pluginStatusDisabled")}
            </span>
          ) : runtimeInstalled ? (
            <span className="inline-flex items-center gap-1.5 text-label text-success-ink">
              <CheckCircle2Icon className="size-3.5" />
              {_t("acp.pluginStatusEnabled")}
            </span>
          ) : (
            <span className="inline-flex items-center gap-1.5 text-label text-warning-ink">
              <AlertTriangleIcon className="size-3.5" />
              {_t("acp.pluginStatusNotInstalled")}
            </span>
          )}
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("acp.pluginIdLabel")}</span>
          <code className="rounded-md bg-foreground/[0.05] px-2 py-0.5 font-mono text-label text-foreground">
            {audit.adapterPluginId}
          </code>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("acp.governanceLabel")}</span>
          <span className="text-label text-muted-foreground">{govLabel}</span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("acp.binaryLabel")}</span>
          <span className="max-w-md truncate font-mono text-label text-muted-foreground">
            {builtin
              ? _t("acp.binaryBuiltin")
              : resolvedBinary || _t("acp.binaryUnresolved")}
          </span>
        </ConversationSettingsRow>
      </ConversationSettingsCard>

      <ConversationSettingsCard title={_t("acp.cardLaunchIdentity")}>
        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("acp.sourceTypeLabel")}</span>
          <span className="text-label font-medium text-foreground">{sourceKindLabel}</span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="text-body text-foreground">{_t("acp.runtimeIdLabel")}</span>
          <div className="flex items-center gap-2">
            <span className="text-body font-medium text-foreground">
              {audit.sourceDisplayName}
            </span>
            <code className="rounded-md bg-foreground/[0.05] px-1.5 py-0.5 font-mono text-label text-muted-foreground">
              {audit.runtimeId}
            </code>
          </div>
        </ConversationSettingsRow>

        {audit.sourceKind === "derived_agent" ? (
          <ConversationSettingsRow>
            <span className="text-body text-foreground">{_t("acp.baseRuntimeLabel")}</span>
            <code className="rounded-md bg-foreground/[0.05] px-2 py-0.5 font-mono text-label text-muted-foreground">
              {audit.baseRuntimeId}
            </code>
          </ConversationSettingsRow>
        ) : null}

        <ConversationSettingsRow>
          <div className="flex flex-col gap-0.5">
            <span className="text-body text-foreground">{_t("acp.poolKeyLabel")}</span>
            <span className="text-caption text-muted-foreground">
              {_t("acp.poolSwitchHint")}
            </span>
          </div>
          <span className="inline-flex shrink-0 items-center gap-1 rounded-md bg-info/12 px-2 py-0.5 font-mono text-label text-info-ink">
            <LockIcon className="size-3" />
            {audit.connectionPoolKey}
          </span>
        </ConversationSettingsRow>

        <ConversationSettingsRow>
          <span className="shrink-0 text-body text-foreground">
            {_t("acp.snapshotStatusLabel")}
          </span>
          <div className="flex items-center gap-2">
            <span
              className={cn(
                "text-right text-label",
                audit.hasFrozenSnapshot ? "text-success-ink" : "text-warning-ink"
              )}
            >
              {audit.hasFrozenSnapshot
                ? audit.frozenAtUnixMs > 0
                  ? _t("acp.snapshotFrozenAt", {
                      time: formatConversationSettingsTime(audit.frozenAtUnixMs),
                    })
                  : _t("acp.snapshotFrozenNoTime")
                : _t("acp.snapshotUnfrozen")}
            </span>
            {!audit.hasFrozenSnapshot && !builtin ? (
              <Button type="button" variant="outline" size="xs" onClick={onFreezeCurrent}>
                {_t("acp.freezeNowBtn")}
              </Button>
            ) : null}
          </div>
        </ConversationSettingsRow>
      </ConversationSettingsCard>
    </div>
  )
}
