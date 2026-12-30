// 会话设置里的「生效参数与漂移对比」：逐项列出这个会话正在用的启动参数、每一项来自哪里（会话固化 / 独立智能体 / 全局插件 /
// 模型池）、与智能体最新配置差在哪；可以固化、同步最新、为本会话单独微调。经 CONVERSATION_SETTINGS_PAGES 登记（acp/index.tsx）。

import * as React from "react"
import {
  AlertTriangleIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  LayersIcon,
  Link2Icon,
  LockIcon,
  MinusIcon,
  RefreshCwIcon,
} from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { Switch } from "@vantaloom/ui/components/switch"
import { cn } from "@vantaloom/ui/lib/utils"

import { ConversationSettingsCard, ConversationSettingsRow } from "../../../../builtin.conversations/ui/modules/conversation-settings/api"
import { NetworkProxySelect } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { ConversationLaunchSnapshot } from "../../modules/acp/api"
import { NS } from "./i18n"
import type { AuditedParameterRow, ConversationParameterAuditResult } from "./parameter-audit"
import { useConversationLaunchAudit } from "./use-conversation-launch-audit"

export function EffectiveParamsPage({ conversationId }: { conversationId: string }) {
  const { audit, proxyEnabled, freezeCurrent, syncLatest, saveOverride } = useConversationLaunchAudit(conversationId)
  return (
    <EffectiveParamsView
      conversationId={conversationId}
      audit={audit}
      proxyEnabled={proxyEnabled}
      onFreezeCurrent={freezeCurrent}
      onSyncLatest={syncLatest}
      onSaveCustomOverride={saveOverride}
    />
  )
}

function EffectiveParamsView({
  conversationId,
  audit,
  proxyEnabled,
  onFreezeCurrent,
  onSyncLatest,
  onSaveCustomOverride,
}: {
  conversationId: string
  audit: ConversationParameterAuditResult
  proxyEnabled: boolean
  onFreezeCurrent: () => void
  onSyncLatest: () => void
  onSaveCustomOverride: (patch: Partial<ConversationLaunchSnapshot>) => void
}) {
  const _t = useT(NS)
  const [expandedRows, setExpandedRows] = React.useState<Record<string, boolean>>({})
  const [aliasDraft, setAliasDraft] = React.useState(audit.effectiveAlias)
  const [execDraft, setExecDraft] = React.useState(audit.effectiveExecutablePath)
  const [proxyDraft, setProxyDraft] = React.useState(audit.effectiveProxyId || "default")
  const [preserveDraft, setPreserveDraft] = React.useState(audit.effectivePreserveNative)

  React.useEffect(() => {
    setExpandedRows({})
    setAliasDraft(audit.effectiveAlias)
    setExecDraft(audit.effectiveExecutablePath)
    setProxyDraft(audit.effectiveProxyId || "default")
    setPreserveDraft(audit.effectivePreserveNative)
  }, [
    conversationId,
    audit.effectiveAlias,
    audit.effectiveExecutablePath,
    audit.effectiveProxyId,
    audit.effectivePreserveNative,
  ])

  const toggleRowExpanded = (rowId: string) => {
    setExpandedRows((prev) => ({ ...prev, [rowId]: !prev[rowId] }))
  }

  const rowTitle = (id: AuditedParameterRow["id"]): string => {
    switch (id) {
      case "identity":
        return _t("params.rowIdentity")
      case "track":
        return _t("params.rowTrack")
      case "launchAlias":
        return _t("params.rowAlias")
      case "executablePath":
        return _t("params.rowExec")
      case "proxyId":
        return _t("params.rowProxy")
      case "nativeTools":
        return _t("params.rowNativeTools")
      case "directBaseUrl":
        return _t("params.rowDirectUrl")
      case "directOptions":
        return _t("params.rowDirectOptions")
      case "modelScope":
        return _t("params.rowModelScope")
    }
  }

  const getProvenanceText = (row: AuditedParameterRow): string => {
    switch (row.provenance) {
      case "frozen_derived":
        return _t("params.provFrozenDerived", { name: row.sourceName })
      case "frozen_global":
        return _t("params.provFrozenGlobal", { name: row.sourceName })
      case "frozen_session":
        return _t("params.provFrozenSession")
      case "live_derived":
        return _t("params.provLiveDerived", { name: row.sourceName })
      case "live_global":
        return _t("params.provLiveGlobal", { name: row.sourceName })
      case "live_pool":
        return _t("params.provLivePool")
      case "locked_pool":
        return _t("params.provLockedPool")
      case "builtin":
        return _t("params.provBuiltin")
    }
  }

  const getDriftText = (row: AuditedParameterRow): string => {
    switch (row.drift) {
      case "match":
        return _t("params.driftMatch")
      case "mismatch_derived":
        return _t("params.driftMismatchDerived", {
          name: row.sourceName,
          latest: row.latestValue ?? "—",
          current: row.effectiveValue,
        })
      case "mismatch_global":
        return _t("params.driftMismatchGlobal", {
          name: row.sourceName,
          latest: row.latestValue ?? "—",
          current: row.effectiveValue,
        })
      case "profile_deleted":
        return _t("params.driftProfileDeleted", { name: row.sourceName })
      case "live_follows":
        return _t("params.driftLiveFollows")
      case "not_applicable":
        return _t("params.driftNotApplicable")
    }
  }

  const renderProvenanceIcon = (row: AuditedParameterRow) => {
    switch (row.provenance) {
      case "frozen_derived":
      case "frozen_session":
        return <LockIcon className="size-3.5 text-info-ink" />
      case "frozen_global":
      case "locked_pool":
        return <LockIcon className="size-3.5 text-foreground/75" />
      case "live_derived":
      case "live_global":
        return <Link2Icon className="size-3.5 text-warning-ink" />
      case "live_pool":
      case "builtin":
        return <LayersIcon className="size-3.5 text-muted-foreground" />
    }
  }

  const renderDriftIcon = (row: AuditedParameterRow) => {
    switch (row.drift) {
      case "match":
        return <CheckCircle2Icon className="size-3.5 text-success-ink" />
      case "mismatch_derived":
      case "mismatch_global":
      case "profile_deleted":
      case "live_follows":
        return <AlertTriangleIcon className="size-3.5 text-warning-ink" />
      case "not_applicable":
        return <MinusIcon className="size-3.5 text-muted-foreground/45" />
    }
  }

  const canFreeze = !audit.hasFrozenSnapshot || audit.rows.some(
    (row) => row.id === "directOptions" && row.drift === "live_follows"
  )
  const hasUnsavedOverrideChanges =
    aliasDraft.trim() !== audit.effectiveAlias ||
    execDraft.trim() !== audit.effectiveExecutablePath ||
    (proxyDraft === "default" ? "" : proxyDraft) !== audit.effectiveProxyId ||
    preserveDraft !== audit.effectivePreserveNative ||
    !audit.hasFrozenSnapshot

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-foreground/[0.02] px-4 py-2.5">
        <div className="flex flex-col gap-0.5">
          <span className="text-label font-medium text-foreground">
            {_t("params.bannerSummary", {
              total: String(audit.rows.length),
              frozen: String(audit.frozenCount),
              drift: String(audit.driftCount),
            })}
          </span>
          <span className="text-caption text-muted-foreground">
            {_t("params.bannerHint")}
          </span>
        </div>
        <div className="flex items-center gap-2">
          {canFreeze && audit.sourceKind !== "builtin_vantaloom" ? (
            <Button type="button" variant="outline" size="xs" onClick={onFreezeCurrent}>
              <LockIcon className="size-3.5" />
              {_t("acp.freezeNowBtn")}
            </Button>
          ) : null}
          {audit.driftCount > 0 && audit.latestProfileExists && audit.sourceKind !== "builtin_vantaloom" ? (
            <Button type="button" variant="outline" size="xs" onClick={onSyncLatest}>
              <RefreshCwIcon className="size-3.5" />
              {_t("params.syncLatestBtn")}
            </Button>
          ) : null}
        </div>
      </div>

      <section className="overflow-hidden rounded-xl border border-border bg-background">
        <div className="flex flex-col">
          {audit.rows.map((row) => {
            const isExpanded = Boolean(expandedRows[row.id])
            const provText = getProvenanceText(row)
            const driftText = getDriftText(row)
            const hasDriftAlert =
              row.drift === "mismatch_derived" ||
              row.drift === "mismatch_global" ||
              row.drift === "profile_deleted" ||
              row.drift === "live_follows"
            return (
              <div
                key={row.id}
                className="flex flex-col border-b border-border last:border-b-0"
              >
                <div className="flex min-h-12 items-center gap-3 px-3.5 py-2 transition-colors hover:bg-muted/40">
                  <button
                    type="button"
                    aria-expanded={isExpanded}
                    onClick={() => toggleRowExpanded(row.id)}
                    className="flex min-w-0 flex-1 items-center justify-between gap-4 text-left outline-none"
                  >
                    <div className="flex shrink-0 items-center gap-2">
                      <ChevronRightIcon
                        className="vtl-disclosure size-3.5 shrink-0 text-muted-foreground"
                        data-open={isExpanded}
                      />
                      <span className="text-body font-medium text-foreground">
                        {rowTitle(row.id)}
                      </span>
                    </div>
                    <span className="min-w-0 flex-1 truncate text-right font-mono text-label text-foreground/85">
                      {row.effectiveValue}
                    </span>
                  </button>

                  <div className="flex shrink-0 items-center gap-1 pl-1">
                    <Hint label={provText} side="top">
                      <button
                        type="button"
                        aria-label={provText}
                        onClick={() => toggleRowExpanded(row.id)}
                        className="grid size-7 place-items-center rounded-md border border-transparent transition-colors hover:border-border hover:bg-muted"
                      >
                        {renderProvenanceIcon(row)}
                      </button>
                    </Hint>
                    <Hint label={driftText} side="top">
                      <button
                        type="button"
                        aria-label={driftText}
                        onClick={() => toggleRowExpanded(row.id)}
                        className={cn(
                          "grid size-7 place-items-center rounded-md border border-transparent transition-colors hover:border-border hover:bg-muted",
                          hasDriftAlert && "bg-warning/10"
                        )}
                      >
                        {renderDriftIcon(row)}
                      </button>
                    </Hint>
                  </div>
                </div>

                {isExpanded ? (
                  <div className="flex flex-col gap-2 border-t border-border/60 bg-foreground/[0.02] px-9 py-3 text-label">
                    <div className="flex flex-wrap items-baseline justify-between gap-2">
                      <span className="shrink-0 text-caption text-muted-foreground">
                        {_t("params.detailProvenanceLabel")}
                      </span>
                      <span className="text-foreground">{provText}</span>
                    </div>
                    <div className="flex flex-wrap items-baseline justify-between gap-2">
                      <span className="shrink-0 text-caption text-muted-foreground">
                        {_t("params.detailEffectiveLabel")}
                      </span>
                      <span className="break-all font-mono text-foreground">
                        {row.effectiveValue}
                      </span>
                    </div>
                    {row.latestValue !== undefined ? (
                      <div className="flex flex-wrap items-baseline justify-between gap-2">
                        <span className="shrink-0 text-caption text-muted-foreground">
                          {_t("params.detailLatestLabel")}
                        </span>
                        <span
                          className={cn(
                            "break-all font-mono",
                            hasDriftAlert ? "text-warning-ink" : "text-muted-foreground"
                          )}
                        >
                          {row.latestValue}
                        </span>
                      </div>
                    ) : null}
                    <div className="pt-0.5 text-caption text-muted-foreground">
                      {driftText}
                    </div>
                  </div>
                ) : null}
              </div>
            )
          })}
        </div>
      </section>

      {!audit.isBuiltinEngine ? (
        <ConversationSettingsCard title={_t("params.cardSessionOverride")}>
          <ConversationSettingsRow>
            <span className="text-body text-foreground">{_t("params.overrideAliasLabel")}</span>
            <Input
              value={aliasDraft}
              onChange={(e) => setAliasDraft(e.target.value)}
              placeholder={_t("params.overrideAliasPlaceholder")}
              className="h-8 w-80 font-mono text-label"
            />
          </ConversationSettingsRow>

          <ConversationSettingsRow>
            <span className="text-body text-foreground">{_t("params.overrideExecLabel")}</span>
            <Input
              value={execDraft}
              onChange={(e) => setExecDraft(e.target.value)}
              placeholder={_t("params.overrideExecPlaceholder")}
              className="h-8 w-80 font-mono text-label"
            />
          </ConversationSettingsRow>

          {proxyEnabled ? (
            <ConversationSettingsRow>
              <span className="text-body text-foreground">{_t("params.overrideProxyLabel")}</span>
              <NetworkProxySelect
                value={proxyDraft}
                ariaLabel={_t("params.overrideProxyLabel")}
                onChange={setProxyDraft}
                className="w-64"
              />
            </ConversationSettingsRow>
          ) : null}

          {audit.effectiveTrack === "custom" && !audit.nativeToolsLocked ? (
            <ConversationSettingsRow>
              <span className="text-body text-foreground">
                {_t("params.overrideNativeLabel")}
              </span>
              <Switch checked={preserveDraft} onCheckedChange={setPreserveDraft} />
            </ConversationSettingsRow>
          ) : null}

          <ConversationSettingsRow className="justify-end bg-foreground/[0.015]">
            <Button
              type="button"
              size="sm"
              disabled={!hasUnsavedOverrideChanges}
              onClick={() =>
                onSaveCustomOverride({
                  launchAlias: aliasDraft.trim(),
                  executablePath: execDraft.trim(),
                  proxyId: proxyDraft === "default" ? "" : proxyDraft,
                  preserveNativeToolsInGateway: preserveDraft,
                })
              }
            >
              {_t("params.saveOverrideBtn")}
            </Button>
          </ConversationSettingsRow>
        </ConversationSettingsCard>
      ) : null}
    </div>
  )
}
