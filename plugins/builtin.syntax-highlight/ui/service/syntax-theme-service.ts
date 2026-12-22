// 服务 ctx.syntaxHighlight：语法高亮引擎与配色。配色存在后端界面状态 builtin.syntax-highlight / theme（ui-state.ts，L73）：
// 开局按缓存（上次从后端拿到的）画、后端的值到了以后端为准；改了先改界面再写后端，失败退回并弹错（界面状态服务统一弹）；
// 别的窗口改了经推送跟着变。

import type * as React from "react"
import { create } from "@bufbuild/protobuf"
import { GetPluginConfigRequestSchema, NodeTargetSchema, SettingsService } from "@vantaloom/contracts"
import { type Context, Service } from "@vantaloom/workbench-kernel"

import type { UiStateHandle } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import {
  SYNTAX_HIGHLIGHT_SERVICE,
  type SyntaxHighlightService,
  type SyntaxHighlightState,
  type SyntaxThemeId,
  type SyntaxTokenPalette,
} from "../modules/syntax-highlight/api"
import { highlightSyntaxCode, subscribeSyntaxParsers } from "../engine"
import { resolveSyntaxLanguage } from "../languages"
import {
  applySyntaxThemeStyle,
  clearSyntaxThemeStyle,
  normalizePalette,
  SYNTAX_THEMES,
} from "../themes"
import { decodeSyntaxState, encodeSyntaxState, isValidThemeId, SYNTAX_THEME_KEY, syntaxUiStateBinding } from "../ui-state"

export const SYNTAX_HIGHLIGHT_PLUGIN_ID = "builtin.syntax-highlight"

export class SyntaxThemeService extends Service implements SyntaxHighlightService {
  static provide = SYNTAX_HIGHLIGHT_SERVICE

  private readonly persisted: UiStateHandle
  private stateRaw: unknown
  private state: SyntaxHighlightState
  private readonly listeners = new Set<() => void>()

  constructor(ctx: Context) {
    super(ctx, SYNTAX_HIGHLIGHT_SERVICE)
    // 旧配置在后端插件配置里：迁移时读一次（只在这个命名空间还没写过时）。
    const readPluginConfig = async () => {
      const res = await ctx.backend.transport.client(SettingsService).getPluginConfig(
        create(GetPluginConfigRequestSchema, {
          target: create(NodeTargetSchema, { nodeId: "local" }),
          pluginId: SYNTAX_HIGHLIGHT_PLUGIN_ID,
        })
      )
      return res.configJson
    }
    this.persisted = ctx.uiState.use(syntaxUiStateBinding(readPluginConfig))
    this.stateRaw = this.persisted.get(SYNTAX_THEME_KEY)
    this.state = decodeSyntaxState(this.stateRaw)
    this.syncCssPalette()

    const unsubParsers = subscribeSyntaxParsers(() => this.emit())
    const unsubPersisted = this.persisted.subscribe(() => this.refresh())

    ctx.effect(
      () => () => {
        unsubParsers()
        unsubPersisted()
        clearSyntaxThemeStyle()
      },
      "syntaxHighlight.lifecycle"
    )
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  getState = (): SyntaxHighlightState => this.state

  private emit(): void {
    for (const fn of [...this.listeners]) fn()
  }

  /** 界面状态里的值变了（自己改的、后端回来的、别的窗口推来的）：重算状态与配色。 */
  private refresh(): void {
    const raw = this.persisted.get(SYNTAX_THEME_KEY)
    if (raw === this.stateRaw) return
    this.stateRaw = raw
    this.state = decodeSyntaxState(raw)
    this.syncCssPalette()
    this.emit()
  }

  private syncCssPalette(): void {
    if (this.state.themeId === "custom") {
      applySyntaxThemeStyle(this.state.customLight, this.state.customDark)
      return
    }
    const preset = SYNTAX_THEMES[this.state.themeId] ?? SYNTAX_THEMES.vantaloom
    applySyntaxThemeStyle(preset.light, preset.dark)
  }

  /** 改配色：先改界面再写后端；失败已由界面状态服务弹错并退回。 */
  private async write(change: (state: SyntaxHighlightState) => SyntaxHighlightState): Promise<void> {
    await this.persisted.update(SYNTAX_THEME_KEY, (raw) => encodeSyntaxState(change(decodeSyntaxState(raw))))
  }

  setTheme = async (themeId: SyntaxThemeId): Promise<void> => {
    if (!isValidThemeId(themeId) || this.state.themeId === themeId) return
    await this.write((s) => ({ ...s, themeId }))
  }

  updateCustomColor = async (
    mode: "dark" | "light",
    slot: keyof SyntaxTokenPalette,
    hex: string
  ): Promise<void> => {
    const def = mode === "dark" ? SYNTAX_THEMES.vantaloom.dark : SYNTAX_THEMES.vantaloom.light
    await this.write((s) => {
      const current = mode === "dark" ? s.customDark : s.customLight
      const updated = normalizePalette({ ...current, [slot]: hex }, def)
      return { ...s, themeId: "custom", ...(mode === "dark" ? { customDark: updated } : { customLight: updated }) }
    })
  }

  copyPresetToCustom = async (presetId: Exclude<SyntaxThemeId, "custom">): Promise<void> => {
    const preset = SYNTAX_THEMES[presetId] ?? SYNTAX_THEMES.vantaloom
    await this.write((s) => ({ ...s, themeId: "custom", customDark: { ...preset.dark }, customLight: { ...preset.light } }))
  }

  resetCustom = async (): Promise<void> => {
    const def = SYNTAX_THEMES.vantaloom
    await this.write((s) => ({ ...s, themeId: "vantaloom", customDark: { ...def.dark }, customLight: { ...def.light } }))
  }

  resolveLanguage = (pathOrLang: string): string => resolveSyntaxLanguage(pathOrLang)

  highlightCode = (code: string, langOrPath: string): React.ReactNode =>
    highlightSyntaxCode(code, langOrPath)
}
