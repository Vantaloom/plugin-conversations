import type { ModelChannel } from "@vantaloom/contracts"

import type { TFunction } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type AcpRuntimeOverride,
  type AgentRuntime,
  getComposerVisibleRuntimePoolModels,
  getEnabledRuntimePoolModels,
} from "../modules/acp/api"
import type { VirtualChannelRow } from "./subagent-model-cell"

export function buildAvailableModelChannelRows(params: {
  t: TFunction
  activePool: "official" | "direct" | "custom"
  agentName: string
  runtimeId: string
  runtime: AgentRuntime | undefined
  override: AcpRuntimeOverride | undefined
  gatewayChannels: readonly ModelChannel[]
  owned: boolean
  ownList: ReadonlySet<string>
}): VirtualChannelRow[] {
  const {
    t,
    activePool,
    agentName,
    runtimeId,
    runtime,
    override,
    gatewayChannels,
    owned,
    ownList,
  } = params

  if (activePool === "official") {
    const stage1 = getEnabledRuntimePoolModels(runtime, "official", override)
    const checked = owned
      ? new Set(stage1.map((m) => m.id).filter((id) => ownList.has(id)))
      : new Set(getComposerVisibleRuntimePoolModels(runtime, "official", override).map((m) => m.id))
    return [
      {
        id: `official:${runtimeId}`,
        name: t("availableDialog.virtualOfficialChannel", { agent: agentName }),
        kind: "official",
        models: stage1.map((m) => ({
          id: m.id,
          label: m.label || m.id,
          rawId: m.id,
        })),
        checkedIds: checked,
      },
    ]
  }

  if (activePool === "direct") {
    const stage1 = getEnabledRuntimePoolModels(runtime, "direct", override)
    const checked = owned
      ? new Set(stage1.map((m) => m.id).filter((id) => ownList.has(id)))
      : new Set(getComposerVisibleRuntimePoolModels(runtime, "direct", override).map((m) => m.id))
    return [
      {
        id: `direct:${runtimeId}`,
        name: t("availableDialog.virtualDirectChannel", { agent: agentName }),
        kind: "direct",
        models: stage1.map((m) => ({
          id: m.id,
          label: m.label || m.id,
          rawId: m.id,
        })),
        checkedIds: checked,
      },
    ]
  }

  return gatewayChannels
    .filter((ch) => ch.enabled)
    .map((ch) => {
      const checked = new Set<string>()
      const models = ch.usableModels.map((um) => {
        const qualId = `${ch.channelId}::${um.modelId}`
        if (owned ? ownList.has(qualId) : (um.composerVisible ?? true)) {
          checked.add(qualId)
        }
        return {
          id: qualId,
          label: um.displayName || um.modelId,
          rawId: um.modelId,
        }
      })
      return {
        id: ch.channelId,
        name: ch.name || ch.channelId,
        kind: "gateway" as const,
        models,
        checkedIds: checked,
      }
    })
}
