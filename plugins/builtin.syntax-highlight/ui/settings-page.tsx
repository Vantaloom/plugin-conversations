import * as React from "react"
import { CopyPlusIcon, RotateCcwIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { toast } from "@vantaloom/ui/components/sonner"
import { useShellState } from "@vantaloom/workbench-kernel"

import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  type SyntaxThemeId,
  type SyntaxTokenPalette,
  useSyntaxHighlightService,
  useSyntaxHighlightState,
} from "./modules/syntax-highlight/api"
import { NS } from "./i18n"

const SAMPLE_PREVIEW_CODE = `// Vantaloom v3 · zero-allocation cross-process plugin contract
package main

import (
  "context"
  "vantaloom.dev/sdk/go/arena"
)

type NodeMetrics struct {
  Revision  uint64
  NodeID    string
  Ready     bool
}

func BuildSnapshot(ctx context.Context, limit int) (*NodeMetrics, error) {
  table := arena.NewFlatTable[NodeMetrics](limit)
  const defaultNode = "local"
  return &NodeMetrics{
    Revision: 42,
    NodeID:   defaultNode,
    Ready:    table != nil,
  }, nil
}`

const TOKEN_SLOTS: ReadonlyArray<keyof SyntaxTokenPalette> = [
  "keyword",
  "string",
  "function",
  "type",
  "constant",
  "comment",
  "tag",
  "accent",
  "plain",
]

export function SyntaxHighlightSettingsPage() {
  const _t = useT(NS)
  const shell = useShellState()
  const svc = useSyntaxHighlightService()
  const state = useSyntaxHighlightState()

  if (!svc || !state) return null

  const currentMode: "dark" | "light" = shell.theme === "light" ? "light" : "dark"
  const activeCustom = currentMode === "light" ? state.customLight : state.customDark
  const highlightedSample = svc.highlightCode(SAMPLE_PREVIEW_CODE, "sample.go")

  const presetOptions: Array<{ value: SyntaxThemeId; label: string }> = [
    { value: "vantaloom", label: _t("theme.vantaloom") },
    { value: "github", label: _t("theme.github") },
    { value: "catppuccin", label: _t("theme.catppuccin") },
    { value: "nord", label: _t("theme.nord") },
    { value: "solar", label: _t("theme.solar") },
    { value: "custom", label: _t("theme.custom") },
  ]

  return (
    <div className="flex flex-col gap-6">
      <section className="overflow-hidden rounded-xl border border-border">
        <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
          <h3 className="text-body font-semibold text-foreground">{_t("section.theme")}</h3>
          {state.themeId !== "custom" ? (
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={() => {
                void svc
                  .copyPresetToCustom(state.themeId as Exclude<SyntaxThemeId, "custom">)
                  .then(() => {
                    toast.success(_t("toast.copiedCustom"))
                  })
                  .catch(() => {})
              }}
            >
              <CopyPlusIcon />
              {_t("action.forkToCustom")}
            </Button>
          ) : (
            <Button
              type="button"
              size="xs"
              variant="ghost"
              onClick={() => {
                void svc
                  .resetCustom()
                  .then(() => {
                    toast.success(_t("toast.resetCustom"))
                  })
                  .catch(() => {})
              }}
            >
              <RotateCcwIcon />
              {_t("action.resetCustom")}
            </Button>
          )}
        </div>
        <div className="flex min-h-12 items-center justify-between gap-4 px-4 py-2">
          <span className="text-body text-foreground">{_t("row.preset")}</span>
          <OptionSelect
            size="sm"
            className="w-56"
            aria-label={_t("row.preset")}
            value={state.themeId}
            onValueChange={(val) => {
              void svc.setTheme(val as SyntaxThemeId).catch(() => {})
            }}
            options={presetOptions}
          />
        </div>
      </section>

      {state.themeId === "custom" ? (
        <section className="overflow-hidden rounded-xl border border-border">
          <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
            <h3 className="text-body font-semibold text-foreground">
              {_t("section.custom", { mode: currentMode === "dark" ? _t("mode.dark") : _t("mode.light") })}
            </h3>
          </div>
          <div className="grid grid-cols-3 gap-px bg-border">
            {TOKEN_SLOTS.map((slot) => {
              const labelKey = `slot.${slot}` as keyof typeof import("./i18n").MESSAGES.zh
              const hex = activeCustom[slot]
              return (
                <label
                  key={slot}
                  className="flex items-center justify-between gap-2 bg-background px-3.5 py-2.5 text-label"
                >
                  <span className="truncate text-foreground">{_t(labelKey)}</span>
                  <span className="flex shrink-0 items-center gap-1.5 font-mono text-caption text-muted-foreground">
                    <span>{hex.toUpperCase()}</span>
                    <input
                      type="color"
                      aria-label={_t(labelKey)}
                      value={hex}
                      onChange={(e) => {
                        void svc.updateCustomColor(currentMode, slot, e.target.value).catch(() => {})
                      }}
                      className="size-6 cursor-pointer rounded-sm border border-border bg-transparent p-0"
                    />
                  </span>
                </label>
              )
            })}
          </div>
        </section>
      ) : null}

      <section className="overflow-hidden rounded-xl border border-border">
        <div className="flex h-10 items-center justify-between border-b border-border px-4">
          <h3 className="text-body font-semibold text-foreground">{_t("section.preview")}</h3>
          <span className="font-mono text-caption text-muted-foreground">Go · UTF-8</span>
        </div>
        <pre
          className="vtl-file-code overflow-x-auto bg-background p-4 font-mono leading-5 text-foreground select-text"
          style={{ fontSize: "var(--font-size-code, 0.8125rem)" }}
        >
          <code>{highlightedSample}</code>
        </pre>
      </section>
    </div>
  )
}
