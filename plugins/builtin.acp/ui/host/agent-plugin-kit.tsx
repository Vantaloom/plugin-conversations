import type * as React from "react"
import type { Context, PluginDescriptor } from "@vantaloom/workbench-kernel"

import {
  SETTINGS_DIALOG_IDS,
  SETTINGS_PAGE_GROUPS,
  settingsPagesList,
  type SettingsPageEntry,
} from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { AcpAdapterSettingsPage } from "./adapter-settings-page"
import { getAcpRuntimeIconComponent } from "./brand-icons"
import { ACP_AGENT_KINDS, type AcpAgentKindEntry } from "../modules/acp/extension-points"
import { MESSAGES, NS } from "./i18n"

export interface AcpAgentPluginInit extends Omit<AcpAgentKindEntry, "id"> {
  id?: string
  description: string
  defaultEnabled?: boolean
  /** 用户还没动过钉住时，设置页默认就在「设置」左栏里。 */
  pinnedByDefault?: boolean
}

// 为独立智能体前端插件（plugins/acp-<name>/index.tsx）提供统一的登记积木：
//   1. 往 ACP_AGENT_KINDS 登记智能体种类元数据、图标与特有策略（停用插件时随 Cordis 作用域自动撤下）；
//   2. 往「定制与扩展」与钉入后的「系统设置 → 智能体」挂载该智能体的专属设置页。
export function registerAcpAgentKindAndSettings(
  ctx: Context,
  { pinnedByDefault, ...entry }: Omit<AcpAgentKindEntry, "id"> & Pick<AcpAgentPluginInit, "id" | "pinnedByDefault">
): void {
  const IconComp: React.ComponentType<{ className?: string }> =
    entry.brandIcon ?? getAcpRuntimeIconComponent(entry.runtimeId)
  ctx.ui.contribute<AcpAgentKindEntry>(ACP_AGENT_KINDS, {
    ...entry,
    id: entry.id ?? entry.runtimeId,
    brandIcon: IconComp,
  })
  const pageId = `acp-${entry.runtimeId}`
  const adapterPageSpec: SettingsPageEntry = {
    id: pageId,
    group: "extensions",
    order: entry.order,
    label: entry.defaultName,
    icon: IconComp,
    description: t(NS, "adapter.summary", { name: entry.defaultName }),
    mode: "scroll",
    render: () => (
      <AcpAdapterSettingsPage
        runtimeId={entry.runtimeId}
        defaultDisplayName={entry.defaultName}
      />
    ),
  }
  ctx.ui.contribute<SettingsPageEntry>(
    settingsPagesList(SETTINGS_DIALOG_IDS.extensions),
    adapterPageSpec
  )
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), {
    ...adapterPageSpec,
    group: SETTINGS_PAGE_GROUPS.agent,
    requiresPin: true,
    pinnedByDefault,
  })
}

export function createAcpAgentPlugin(init: AcpAgentPluginInit): PluginDescriptor {
  const IconComp = init.brandIcon ?? getAcpRuntimeIconComponent(init.runtimeId)
  const zhSummary = MESSAGES.zh["adapter.summary"].replace("{name}", init.defaultName)
  const enSummary = MESSAGES.en["adapter.summary"].replace("{name}", init.defaultName)
  const pluginMessages = {
    zh: {
      "plugin.name": `ACP · ${init.defaultName}`,
      "plugin.summary": zhSummary,
      "page.summary": zhSummary,
    },
    en: {
      "plugin.name": `ACP · ${init.defaultName}`,
      "plugin.summary": enSummary,
      "page.summary": enSummary,
    },
  }
  return {
    id: init.pluginId,
    name: `ACP · ${init.defaultName}`,
    summary: zhSummary,
    icon: IconComp,
    description: init.description,
    category: "builtin",
    defaultEnabled: init.defaultEnabled ?? true,
    inject: ["ui", "agentRuntimes"],
    apply(ctx) {
      ctx.effect(() => registerMessages(`${NS}:${init.pluginId}`, pluginMessages, init.pluginId))
      registerAcpAgentKindAndSettings(ctx, init)
    },
  }
}
