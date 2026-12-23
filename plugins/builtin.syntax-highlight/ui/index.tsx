import type { Context } from "@vantaloom/workbench-kernel"
import { CodeXmlIcon } from "lucide-react"

import {
  SETTINGS_DIALOG_IDS,
  SETTINGS_PAGE_GROUPS,
  type SettingsPageEntry,
  settingsPagesList,
} from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  SYNTAX_HIGHLIGHT_SERVICE,
  SYNTAX_HIGHLIGHT_SETTINGS_PAGE,
} from "./modules/syntax-highlight/api"
import { MESSAGES, NS } from "./i18n"
import { SYNTAX_HIGHLIGHT_PLUGIN_ID, SyntaxThemeService } from "./service/syntax-theme-service"
import { SyntaxHighlightSettingsPage } from "./settings-page"

export const inject = ["ui", "backend", "shell", "uiState"]
export const provides = [SYNTAX_HIGHLIGHT_SERVICE]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, SYNTAX_HIGHLIGHT_PLUGIN_ID))
  new SyntaxThemeService(ctx)

  const pageSpec: SettingsPageEntry = {
    id: SYNTAX_HIGHLIGHT_SETTINGS_PAGE,
    group: "extensions",
    order: 15,
    label: () => t(NS, "page.title"),
    icon: CodeXmlIcon,
    description: () => t(NS, "page.desc"),
    mode: "scroll",
    scope: "user",
    render: () => <SyntaxHighlightSettingsPage />,
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.extensions), pageSpec)
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), {
    ...pageSpec,
    id: "appearance.syntax-highlight",
    parent: "appearance",
    group: SETTINGS_PAGE_GROUPS.general,
    order: 31,
  })
}
