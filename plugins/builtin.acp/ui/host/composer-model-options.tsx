import * as React from "react"
import { toast } from "@vantaloom/ui/components/sonner"

import type { AgentInputComposerProps, AgentInputOption } from "../../../builtin.conversations/ui/modules/composer/api"
import type { FlatGatewayUsableModel } from "@vantaloom/plugin-sdk/plugins/model-gateway/api"
import type { TFunction } from "@vantaloom/plugin-sdk/shared/i18n"
import { isModelIconRecognized, type ModelIconComponent, RecognizedModelIcon } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

import type { AcpRuntimeOverride, AgentRuntime } from "../modules/acp/api"
import type { AcpAgentKindEntry } from "../modules/acp/extension-points"
import {
  type ModelCommandChoice,
  parseModelCommand,
  resolveModelRef,
} from "./model-command"
import { type GatedComposerOptionResult, resolveAcpPoolEffortSpec } from "./model-gating"

export function buildMergedComposerModels(params: {
  t: TFunction
  baseOptions: readonly AgentInputOption[] | undefined
  gatewayFlatModels: readonly FlatGatewayUsableModel[]
  gatedOptions: readonly GatedComposerOptionResult[]
  defaultModelIcon?: ModelIconComponent
}): AgentInputOption[] {
  const { t, baseOptions, gatewayFlatModels, gatedOptions, defaultModelIcon } = params
  const baseMap = new Map((baseOptions ?? []).map((m) => [m.id, m]))
  const gwMap = new Map(gatewayFlatModels.map((m) => [m.qualifiedId, m]))
  return gatedOptions.map((item) => {
    const gwHit = gwMap.get(item.id)
    const hasIcon = isModelIconRecognized(item.id, {
      vendor: gwHit?.vendor,
      defaultModelIcon,
    })
    const modelIcon = hasIcon ? (
      <RecognizedModelIcon
        modelId={item.id}
        vendor={gwHit?.vendor}
        defaultModelIcon={defaultModelIcon}
        className="size-3.5"
      />
    ) : undefined

    if (item.source === "custom") {
      const orig = baseMap.get(item.id)
      const desc = orig?.description ?? item.description
      const prefix = typeof desc === "string" && desc ? desc : undefined
      return orig
        ? { ...orig, icon: orig.icon ?? modelIcon, disabled: item.disabled, prefix }
        : { ...item, icon: modelIcon, prefix }
    }
    const badgeLabel =
      item.source === "official" ? t("composer.officialBadge") : t("composer.directBadge")
    return {
      id: item.id,
      label: item.label,
      description: item.description,
      disabled: item.disabled,
      icon: modelIcon,
      badge: (
        <span className="rounded-sm bg-info/12 px-1 py-0.5 text-caption font-medium leading-none text-info-ink">
          {badgeLabel}
        </span>
      ),
    }
  })
}

export function trySwitchComposerModelByCommand(params: {
  payload: { value: string; attachments?: readonly unknown[] }
  choices: readonly ModelCommandChoice[]
  mergedModels: readonly AgentInputOption[]
  onModelChange: AgentInputComposerProps["onModelChange"]
  t: TFunction
}): boolean | null {
  const { payload, choices, mergedModels, onModelChange, t } = params
  const cmd = parseModelCommand(payload.value)
  if (!cmd) return null
  if (cmd.kind === "usage") {
    toast.error(t("composer.modelUsageToast"))
    return false
  }
  if (cmd.kind === "notAlone" || (payload.attachments?.length ?? 0) > 0) {
    toast.error(t("composer.modelAloneToast"))
    return false
  }
  const hit = resolveModelRef(cmd.ref, choices)
  const option = hit ? mergedModels.find((m) => m.id === hit.id) : undefined
  if (!hit || !option || !onModelChange) {
    toast.error(t("composer.modelNotFoundToast", { model: cmd.ref }))
    return false
  }
  onModelChange(hit.id, option)
  toast.success(t("composer.modelSwitchedToast", { model: hit.name }))
  return true
}

export function formatAcpEffortTierLabel(tier: string, t: TFunction): string {
  switch (tier.trim().toLowerCase()) {
    case "none":
      return t("effort.none")
    case "minimal":
      return t("effort.minimal")
    case "low":
      return t("effort.low")
    case "medium":
      return t("effort.medium")
    case "high":
      return t("effort.high")
    case "xhigh":
      return t("effort.xhigh")
    case "max":
      return t("effort.max")
    default:
      return tier
  }
}

export function resolveComposerEffortOptions(params: {
  effectiveModelId: string | undefined
  activePool: "official" | "direct" | "custom"
  fallbackEffortOptions: AgentInputOption[] | undefined
  gatewayFlatModels: readonly FlatGatewayUsableModel[]
  runtime: AgentRuntime | undefined
  override: AcpRuntimeOverride | undefined
  runtimeId: string
  baseRuntimeId: string | undefined
  agentKinds: readonly AcpAgentKindEntry[]
  formatLabel: (tier: string) => string
}): { options: AgentInputOption[] | undefined; defaultLevel?: string } {
  const {
    effectiveModelId,
    activePool,
    fallbackEffortOptions,
    gatewayFlatModels,
    runtime,
    override,
    runtimeId,
    baseRuntimeId,
    agentKinds,
    formatLabel,
  } = params
  if (!effectiveModelId) {
    return { options: fallbackEffortOptions }
  }
  if (activePool === "custom") {
    const hit = gatewayFlatModels.find(
      (m) => m.qualifiedId === effectiveModelId || m.modelId === effectiveModelId
    )
    if (!hit) return { options: fallbackEffortOptions }
    if (hit.reasoningMode === "disabled" || hit.reasoningMode === "fixed") {
      return { options: [] }
    }
    if (hit.reasoningEffortLevels.length > 0) {
      return {
        options: hit.reasoningEffortLevels.map((lvl) => ({
          id: lvl,
          label: formatLabel(lvl),
        })),
        defaultLevel: hit.defaultReasoningEffort || undefined,
      }
    }
    return { options: fallbackEffortOptions }
  }

  const poolList =
    activePool === "official"
      ? (runtime?.officialModels ?? [])
      : (override?.directModels ?? runtime?.directModels ?? [])
  const poolModel = poolList.find((m) => m.id === effectiveModelId)
  const spec = resolveAcpPoolEffortSpec(
    runtimeId,
    baseRuntimeId,
    effectiveModelId,
    poolModel,
    agentKinds
  )
  if (!spec) {
    return { options: fallbackEffortOptions }
  }
  return {
    options: spec.levels.map((lvl) => ({
      id: lvl,
      label: formatLabel(lvl),
    })),
    defaultLevel: spec.defaultLevel,
  }
}
