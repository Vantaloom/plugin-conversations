import * as React from "react"

import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { SettingsRow, SettingsRowLabel } from "@vantaloom/ui/components/settings-card"
import { Switch } from "@vantaloom/ui/components/switch"
import type { ForkHandoffDepth } from "../../../../builtin.conversations/ui/modules/conversation-data/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { type ForkKeepRangePreset, parseForkCustomRounds } from "./fork-options"
import { NS } from "./i18n"

export function ForkDialogRow({
  label,
  meta,
  children,
  className,
}: {
  label: string
  meta?: React.ReactNode
  children: React.ReactNode
  className?: string
}) {
  return (
    <SettingsRow className={className}>
      <div className="flex min-w-0 items-baseline gap-2">
        <SettingsRowLabel className="shrink-0">{label}</SettingsRowLabel>
        {meta ? <span className="truncate text-label text-muted-foreground">{meta}</span> : null}
      </div>
      <div className="flex shrink-0 items-center gap-2">{children}</div>
    </SettingsRow>
  )
}

export function ForkContextAndHandoffRows({
  sourceRoundCount,
  retainContext,
  onRetainContextChange,
  keepRangePreset,
  onKeepRangePresetChange,
  customRounds,
  onCustomRoundsChange,
  showHandoffDepth,
  handoffDepth,
  onHandoffDepthChange,
  disabled,
}: {
  sourceRoundCount: number
  retainContext: boolean
  onRetainContextChange: (next: boolean) => void
  keepRangePreset: ForkKeepRangePreset
  onKeepRangePresetChange: (next: ForkKeepRangePreset) => void
  customRounds: string
  onCustomRoundsChange: (next: string) => void
  showHandoffDepth: boolean
  handoffDepth: ForkHandoffDepth
  onHandoffDepthChange: (next: ForkHandoffDepth) => void
  disabled?: boolean
}) {
  const _t = useT(NS)
  const rangeOptions = React.useMemo(
    () => [
      { value: "all", label: _t("rangeAll") },
      { value: "5", label: _t("rangeLast5") },
      { value: "15", label: _t("rangeLast15") },
      { value: "30", label: _t("rangeLast30") },
      { value: "custom", label: _t("rangeCustom") },
    ],
    [_t]
  )
  const depthOptions = React.useMemo(
    () => [
      { value: "standard", label: _t("depthStandard") },
      { value: "link_only", label: _t("depthLinkOnly") },
      { value: "deep", label: _t("depthDeep") },
    ],
    [_t]
  )
  const activeRetain = sourceRoundCount > 0 && retainContext
  const customInvalid =
    keepRangePreset === "custom" &&
    customRounds.trim().length > 0 &&
    parseForkCustomRounds(customRounds) === null

  return (
    <>
      <ForkDialogRow
        label={_t("retainContextTitle")}
        meta={sourceRoundCount > 0 ? _t("roundsMeta", { rounds: String(sourceRoundCount) }) : undefined}
      >
        <Switch
          checked={activeRetain}
          disabled={disabled || sourceRoundCount === 0}
          onCheckedChange={onRetainContextChange}
        />
      </ForkDialogRow>

      {activeRetain ? (
        <ForkDialogRow label={_t("keepRangeLabel")}>
          <OptionSelect
            size="sm"
            className={keepRangePreset === "custom" ? "w-48" : "w-72"}
            aria-label={_t("keepRangeLabel")}
            disabled={disabled}
            value={keepRangePreset}
            onValueChange={(val) => onKeepRangePresetChange(val as ForkKeepRangePreset)}
            options={rangeOptions}
          />
          {keepRangePreset === "custom" ? (
            <Input
              type="text"
              inputMode="numeric"
              value={customRounds}
              disabled={disabled}
              aria-invalid={customInvalid || undefined}
              aria-label={_t("rangeCustomAria")}
              placeholder={_t("rangeCustomPlaceholder")}
              onChange={(e) => onCustomRoundsChange(e.target.value)}
              className="h-7 w-22 tabular-nums"
            />
          ) : null}
        </ForkDialogRow>
      ) : null}

      {activeRetain && showHandoffDepth ? (
        <ForkDialogRow label={_t("handoffDepthLabel")}>
          <OptionSelect
            size="sm"
            className="w-72"
            aria-label={_t("handoffDepthLabel")}
            disabled={disabled}
            value={handoffDepth}
            onValueChange={(val) => onHandoffDepthChange(val as ForkHandoffDepth)}
            options={depthOptions}
          />
        </ForkDialogRow>
      ) : null}
    </>
  )
}

export function ForkPreviewSummary({
  sourceRuntimeName,
  sourceTrackLabel,
  targetRuntimeName,
  targetTrackLabel,
  sourceRoundCount,
  retainContext,
  effectiveKeptRounds,
  keepLastNRounds,
  showHandoffDepth,
  handoffDepth,
  sameModelPool,
  retainAllowedModels,
  targetPoolLabel,
}: {
  sourceRuntimeName: string
  sourceTrackLabel: string
  targetRuntimeName: string
  targetTrackLabel: string
  sourceRoundCount: number
  retainContext: boolean
  effectiveKeptRounds: number
  keepLastNRounds?: number
  showHandoffDepth: boolean
  handoffDepth: ForkHandoffDepth
  sameModelPool: boolean
  retainAllowedModels: boolean
  targetPoolLabel: string
}) {
  const _t = useT(NS)
  const activeRetain = sourceRoundCount > 0 && retainContext
  const sliced = typeof keepLastNRounds === "number" && effectiveKeptRounds < sourceRoundCount

  return (
    <dl className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 rounded-xl border border-border px-4 py-3 text-label">
      <dt className="text-muted-foreground">{_t("summaryTarget")}</dt>
      <dd className="truncate text-foreground">
        {_t("previewTransition", {
          fromAgent: sourceRuntimeName,
          fromTrack: sourceTrackLabel,
          toAgent: targetRuntimeName,
          toTrack: targetTrackLabel,
        })}
      </dd>

      <dt className="text-muted-foreground">{_t("summaryContext")}</dt>
      <dd className="truncate text-foreground">
        {!activeRetain
          ? _t("previewContextFresh")
          : sliced
            ? _t("previewContextKeepTail", {
                kept: String(effectiveKeptRounds),
                total: String(sourceRoundCount),
              })
            : _t("previewContextKeepAll", { rounds: String(sourceRoundCount) })}
      </dd>

      {activeRetain && showHandoffDepth ? (
        <>
          <dt className="text-muted-foreground">{_t("summaryHandoff")}</dt>
          <dd className="truncate text-foreground">
            {handoffDepth === "link_only"
              ? _t("previewHandoffLinkOnly")
              : handoffDepth === "deep"
                ? _t("previewHandoffDeep")
                : _t("previewHandoffStandard")}
          </dd>
        </>
      ) : null}

      <dt className="text-muted-foreground">{_t("summaryPool")}</dt>
      <dd className="truncate text-foreground">
        {sameModelPool && retainAllowedModels
          ? _t("previewPoolKeep", { pool: targetPoolLabel })
          : _t("previewPoolSwitch", { pool: targetPoolLabel })}
      </dd>

      <dt className="text-muted-foreground">{_t("summaryAsync")}</dt>
      <dd className="text-muted-foreground">{_t("previewAsync")}</dd>
    </dl>
  )
}
