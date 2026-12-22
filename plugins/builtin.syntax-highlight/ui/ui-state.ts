// 语法高亮的配色存在后端界面状态 builtin.syntax-highlight / theme（L73），跟着用户走。
// 以前存在后端的插件配置（GetPluginConfig builtin.syntax-highlight，没有推送）并在本机 localStorage 留一份
// （vtl.v3.syntax-highlight.v1）：连上后端时迁一次，先用插件配置里的，没有再用本机的。纯模块。

import { parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import type { SyntaxHighlightState, SyntaxThemeId, SyntaxTokenPalette } from "./modules/syntax-highlight/api"
import { normalizePalette, SYNTAX_THEMES } from "./themes"

export const SYNTAX_THEME_KEY = "theme"
const LEGACY_LOCAL = "vtl.v3.syntax-highlight.v1"

export interface PersistedSyntaxConfig {
  themeId: SyntaxThemeId
  customDark: SyntaxTokenPalette
  customLight: SyntaxTokenPalette
}

export function isValidThemeId(v: unknown): v is SyntaxThemeId {
  return v === "vantaloom" || v === "github" || v === "catppuccin" || v === "nord" || v === "solar" || v === "custom"
}

/** 存的值 → 状态；缺的、坏的颜色按默认主题补。 */
export function decodeSyntaxState(raw: unknown): SyntaxHighlightState {
  const def = SYNTAX_THEMES.vantaloom
  const value = raw && typeof raw === "object" ? (raw as Partial<Record<keyof PersistedSyntaxConfig, unknown>>) : {}
  return {
    enabled: true,
    themeId: isValidThemeId(value.themeId) ? value.themeId : "vantaloom",
    customDark: normalizePalette(value.customDark as Partial<SyntaxTokenPalette> | undefined, def.dark),
    customLight: normalizePalette(value.customLight as Partial<SyntaxTokenPalette> | undefined, def.light),
  }
}

export function encodeSyntaxState(state: SyntaxHighlightState): PersistedSyntaxConfig {
  return { themeId: state.themeId, customDark: state.customDark, customLight: state.customLight }
}

/** readPluginConfig：旧的后端插件配置原文（没设过是 "{}"）。 */
export function syntaxUiStateBinding(readPluginConfig: () => Promise<string>): UiStateBinding {
  return {
    namespace: "builtin.syntax-highlight",
    legacy: {
      keys: [LEGACY_LOCAL],
      read: async (get) => {
        const fromBackend = parseLegacyJson(await readPluginConfig())
        if (fromBackend && typeof fromBackend === "object" && Object.keys(fromBackend).length > 0) {
          return { [SYNTAX_THEME_KEY]: encodeSyntaxState(decodeSyntaxState(fromBackend)) }
        }
        const local = parseLegacyJson(get(LEGACY_LOCAL))
        return local === undefined ? {} : { [SYNTAX_THEME_KEY]: encodeSyntaxState(decodeSyntaxState(local)) }
      },
    },
  }
}
