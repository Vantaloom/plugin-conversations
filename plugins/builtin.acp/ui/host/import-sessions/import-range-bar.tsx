import * as React from "react"
import { SquareArrowOutUpRightIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { cn } from "@vantaloom/ui/lib/utils"
import { SearchField } from "@vantaloom/plugin-sdk/shared/gallery"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MenuCheckBox } from "@vantaloom/plugin-sdk/shared/menu"

import { NS } from "./i18n"
import {
  type ExternalSessionRow,
  formatSessionTime,
  formatSize,
  type ImportRangePreset,
  parseCustomRoundsInput,
} from "./session-groups"

export function ImportSessionsToolbar({
  query,
  onQueryChange,
  rangePreset,
  onRangePresetChange,
  customRounds,
  onCustomRoundsChange,
  disabled,
}: {
  query: string
  onQueryChange: (next: string) => void
  rangePreset: ImportRangePreset
  onRangePresetChange: (next: ImportRangePreset) => void
  customRounds: string
  onCustomRoundsChange: (next: string) => void
  disabled?: boolean
}) {
  const _t = useT(NS)
  const options = React.useMemo(
    () => [
      { value: "all", label: _t("dialog.rangeAll") },
      { value: "10", label: _t("dialog.rangeLast10") },
      { value: "30", label: _t("dialog.rangeLast30") },
      { value: "100", label: _t("dialog.rangeLast100") },
      { value: "custom", label: _t("dialog.rangeCustom") },
    ],
    [_t]
  )
  const customInvalid =
    rangePreset === "custom" && customRounds.trim().length > 0 && parseCustomRoundsInput(customRounds) === null

  return (
    <div className="flex shrink-0 items-center gap-2 border-b border-border px-5 py-2.5">
      <SearchField
        value={query}
        onChange={onQueryChange}
        autoFocus
        placeholder={_t("dialog.search")}
        className="min-w-0 flex-1"
      />
      <OptionSelect
        value={rangePreset}
        onValueChange={(next) => onRangePresetChange(next as ImportRangePreset)}
        options={options}
        disabled={disabled}
        aria-label={_t("dialog.rangeLabel")}
        className="w-36 shrink-0"
      />
      {rangePreset === "custom" ? (
        <Input
          type="text"
          inputMode="numeric"
          value={customRounds}
          disabled={disabled}
          aria-invalid={customInvalid || undefined}
          aria-label={_t("dialog.rangeCustomAria")}
          placeholder={_t("dialog.rangeCustomPlaceholder")}
          onChange={(event) => onCustomRoundsChange(event.target.value)}
          className="w-20 shrink-0 tabular-nums"
        />
      ) : null}
    </div>
  )
}

export function ImportSessionListRow({
  row,
  rowKey,
  selectable,
  checked,
  importing,
  now,
  todayLabel,
  onToggle,
  onOpenConversation,
}: {
  row: ExternalSessionRow
  rowKey: string
  selectable: boolean
  checked: boolean
  importing: boolean
  now: Date
  todayLabel: (time: string) => string
  onToggle: (row: ExternalSessionRow) => void
  onOpenConversation: (conversationId: string) => void
}) {
  const _t = useT(NS)
  const hasImported = Boolean(row.importedConversationId)
  const importedLabel =
    row.partialImport && row.importedRounds
      ? row.totalSourceRounds
        ? _t("dialog.importedPartial", {
            imported: String(row.importedRounds),
            total: String(row.totalSourceRounds),
          })
        : _t("dialog.importedPartialCount", { imported: String(row.importedRounds) })
      : _t("dialog.imported")

  return (
    <div
      key={`r:${rowKey}`}
      role="option"
      aria-selected={checked}
      aria-disabled={!selectable || importing}
      tabIndex={0}
      onClick={() => onToggle(row)}
      onKeyDown={(event) => {
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault()
          onToggle(row)
        }
      }}
      className={cn(
        "flex h-8 w-full cursor-default items-center gap-2.5 rounded-lg px-2.5 text-body select-none outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/40",
        !selectable ? "text-muted-foreground" : "hover:bg-muted/60"
      )}
    >
      <span className={cn("flex size-5 shrink-0 items-center justify-center", !selectable && "opacity-35")}>
        <MenuCheckBox checked={checked} />
      </span>
      <Hint
        label={[
          row.title,
          _t("dialog.sessionId", { id: row.sessionId }),
          hasImported && row.partialImport && !selectable ? _t("dialog.expandHint") : "",
        ]
          .filter(Boolean)
          .join("\n")}
        side="top"
      >
        <span className={cn("min-w-0 flex-1 truncate contain-inline-size", selectable && "text-foreground")}>
          {row.title || row.sessionId}
        </span>
      </Hint>
      {hasImported ? (
        <>
          <span className="shrink-0 rounded-sm bg-foreground/[0.06] px-1.5 text-caption leading-5 tabular-nums">
            {importedLabel}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={importing}
            onClick={(event) => {
              event.stopPropagation()
              if (row.importedConversationId) onOpenConversation(row.importedConversationId)
            }}
          >
            <SquareArrowOutUpRightIcon />
            {_t("dialog.open")}
          </Button>
        </>
      ) : null}
      <span className="w-24 shrink-0 text-right text-label text-muted-foreground tabular-nums">
        {formatSessionTime(row.updatedAtMs, now, todayLabel)}
      </span>
      <span className="w-16 shrink-0 text-right text-label text-muted-foreground tabular-nums">
        {formatSize(row.sizeBytes)}
      </span>
    </div>
  )
}
