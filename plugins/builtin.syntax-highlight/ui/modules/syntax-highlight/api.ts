import * as React from "react"
import { useManagedPlugins, useWorkbench } from "@vantaloom/workbench-kernel"

export const SYNTAX_HIGHLIGHT_SERVICE = "syntaxHighlight"
export const SYNTAX_HIGHLIGHT_SETTINGS_PAGE = "syntax-highlight"

export type SyntaxThemeId = "vantaloom" | "github" | "catppuccin" | "nord" | "solar" | "custom"

export interface SyntaxTokenPalette {
  plain: string
  comment: string
  keyword: string
  string: string
  constant: string
  function: string
  type: string
  tag: string
  accent: string
}

export interface SyntaxThemePair {
  id: Exclude<SyntaxThemeId, "custom">
  dark: SyntaxTokenPalette
  light: SyntaxTokenPalette
}

export interface SyntaxHighlightState {
  enabled: boolean
  themeId: SyntaxThemeId
  customDark: SyntaxTokenPalette
  customLight: SyntaxTokenPalette
}

export interface SyntaxHighlightService {
  subscribe(listener: () => void): () => void
  getState(): SyntaxHighlightState
  setTheme(themeId: SyntaxThemeId): Promise<void>
  updateCustomColor(mode: "dark" | "light", slot: keyof SyntaxTokenPalette, hex: string): Promise<void>
  copyPresetToCustom(presetId: Exclude<SyntaxThemeId, "custom">): Promise<void>
  resetCustom(): Promise<void>
  resolveLanguage(pathOrLang: string): string
  highlightCode(code: string, langOrPath: string): React.ReactNode
}

declare module "cordis" {
  interface Context {
    syntaxHighlight?: SyntaxHighlightService
  }
}

export function useSyntaxHighlightService(): SyntaxHighlightService | undefined {
  const ctx = useWorkbench()
  const plugins = useManagedPlugins()
  return React.useMemo(() => ctx.syntaxHighlight, [ctx, plugins])
}

export function useSyntaxHighlightState(): SyntaxHighlightState | undefined {
  const svc = useSyntaxHighlightService()
  const subscribe = React.useCallback(
    (listener: () => void) => (svc ? svc.subscribe(listener) : () => {}),
    [svc]
  )
  const get = React.useCallback(() => svc?.getState(), [svc])
  return React.useSyncExternalStore(subscribe, get, get)
}
