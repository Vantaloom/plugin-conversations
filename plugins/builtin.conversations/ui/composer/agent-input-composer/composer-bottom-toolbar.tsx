import {
  CornerDownLeftIcon,
  InfoIcon,
  Link2Icon,
  Loader2Icon,
  PlusIcon,
  SquareIcon,
} from "lucide-react"
import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { AgentInputContextUsageButton } from "./context-usage-button"
import { AgentInputEffortControl } from "./effort-slider"
import { optionFullText, optionText } from "./helpers"
import { AgentInputOptionMenu } from "./option-menu"
import { PendingMark } from "./pending-mark"
import type {
  AgentInputComposerLabels,
  AgentInputComposerProps,
  AgentInputContextUsage,
  AgentInputOption,
  AgentInputPendingSettings,
} from "./types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

export function ComposerInlineActions({
  running,
  stopPending,
  hasPrompt,
  canSubmit,
  modelMissing = false,
  uploadsBlocking,
  uploadsFailed,
  sendKeyHint,
  labels,
  onStop,
  onSubmit,
}: {
  running: boolean
  stopPending: boolean
  hasPrompt: boolean
  canSubmit: boolean
  modelMissing?: boolean
  uploadsBlocking: boolean
  uploadsFailed: boolean
  sendKeyHint: string
  labels: Required<AgentInputComposerLabels>
  onStop?: () => void
  onSubmit: () => void
}) {
  const _t = useT(NS)
  // 智能体在干活时也能发：发出去的是插话（不打断它，读到前可撤回）。
  const showInterject = running && hasPrompt

  return (
    <div className="flex shrink-0 items-center gap-0.5 self-end">
      {running ? (
        <Hint label={stopPending ? _t("toolbar.stopping") : labels.stop} side="top">
          <button
            type="button"
            aria-label={labels.stop}
            data-slot="composer-action"
            className={cn(
              "grid size-7 place-items-center rounded-lg transition-colors",
              "text-foreground hover:bg-muted active:bg-muted"
            )}
            onClick={onStop}
          >
            {stopPending ? (
              <Loader2Icon className="size-3.5 animate-spin" />
            ) : (
              <SquareIcon className="size-3 fill-current" />
            )}
          </button>
        </Hint>
      ) : null}
      {!running || showInterject ? (
        <Hint
          label={
            uploadsFailed
              ? _t("toolbar.uploadFailed")
              : uploadsBlocking
                ? _t("toolbar.uploading")
                : !canSubmit && modelMissing
                  ? _t("toolbar.selectModelFirst")
                  : running
                    ? labels.interject
                    : labels.send
          }
          shortcut={uploadsBlocking || (!canSubmit && modelMissing) ? undefined : sendKeyHint}
          side="top"
        >
          <span className="inline-flex" data-slot="composer-action-wrap">
            <button
              type="button"
              aria-label={running ? labels.interject : labels.send}
              disabled={!canSubmit}
              data-slot="composer-action"
              className={cn(
                "grid size-7 place-items-center rounded-lg text-muted-foreground/70 transition-colors",
                canSubmit
                  ? "text-foreground hover:bg-muted active:bg-muted"
                  : "cursor-default opacity-50"
              )}
              onClick={onSubmit}
            >
              <CornerDownLeftIcon className="size-4 stroke-[1.75]" />
            </button>
          </span>
        </Hint>
      ) : null}
    </div>
  )
}

export function ComposerBottomToolbar({
  toolbarClassName,
  toolbarExtras,
  hideComposerOptions,
  hidePermissionMode,
  permissionModeNotice,
  visiblePermissionModes,
  currentPermissionMode,
  onPermissionModeSelect,
  onAttach,
  disabled,
  labels,
  actions,
  statusIndicator,
  noSelectableModel,
  modelMenuFooter,
  onModelMenuEmptyClick,
  models,
  currentModel,
  onModelSelect,
  onModelOptionContextMenu,
  effortOptions,
  selectedEffort,
  onEffortChange,
  onEffortSelect,
  fastModeEnabled,
  onFastModeChange,
  pendingSettings,
  contextUsage,
  footer,
}: {
  toolbarClassName?: string
  toolbarExtras?: React.ReactNode
  hideComposerOptions: boolean
  hidePermissionMode: boolean
  permissionModeNotice?: AgentInputComposerProps["permissionModeNotice"]
  visiblePermissionModes: AgentInputOption[]
  currentPermissionMode?: AgentInputOption
  onPermissionModeSelect: (option: AgentInputOption) => void
  onAttach?: () => void
  disabled: boolean
  labels: Required<AgentInputComposerLabels>
  actions?: React.ReactNode
  statusIndicator?: React.ReactNode
  noSelectableModel: boolean
  modelMenuFooter?: React.ReactNode
  onModelMenuEmptyClick?: () => void
  models: AgentInputOption[]
  currentModel?: AgentInputOption
  onModelSelect: (option: AgentInputOption) => void
  onModelOptionContextMenu?: AgentInputComposerProps["onModelOptionContextMenu"]
  effortOptions?: AgentInputOption[]
  selectedEffort?: string
  onEffortChange?: AgentInputComposerProps["onEffortChange"]
  onEffortSelect: (option: AgentInputOption) => void
  fastModeEnabled?: boolean
  onFastModeChange?: (enabled: boolean) => void
  pendingSettings?: AgentInputPendingSettings
  contextUsage?: AgentInputContextUsage
  footer?: React.ReactNode
}) {
  const _t = useT(NS)
  return (
    <>
      <div
        data-slot="agent-input-composer-toolbar"
        className={cn(
          "flex items-center justify-between gap-2 px-1.5",
          toolbarClassName
        )}
      >
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          {toolbarExtras}
          {!hideComposerOptions &&
          !hidePermissionMode &&
          permissionModeNotice?.locked ? (
            <Hint label={permissionModeNotice.title} side="top">
              <span
                data-slot="agent-input-permission-locked"
                className="inline-flex h-6 min-w-0 max-w-fit grow basis-0 items-center gap-1 rounded-md px-1 text-body text-muted-foreground"
              >
                <Link2Icon aria-hidden className="size-3.5 shrink-0" />
                <span className="truncate">{permissionModeNotice.text}</span>
              </span>
            </Hint>
          ) : null}
          {!hideComposerOptions &&
            !hidePermissionMode &&
            !permissionModeNotice?.locked && (
              <AgentInputOptionMenu
                label={_t("mode.label")}
                options={visiblePermissionModes}
                value={currentPermissionMode?.id}
                trigger={
                  <PendingMark pending={pendingSettings?.permissionMode} className="truncate">
                    {optionText(currentPermissionMode)}
                  </PendingMark>
                }
                triggerClassName={cn(
                  "h-6 rounded-md bg-transparent px-1 text-body font-normal hover:bg-muted/60",
                  currentPermissionMode?.tone === "danger"
                    ? "font-medium text-destructive hover:text-destructive/80 aria-expanded:text-destructive"
                    : currentPermissionMode?.tone === "warning"
                      ? "text-warning-ink hover:text-warning-ink/80 aria-expanded:text-warning-ink"
                      : "text-muted-foreground hover:text-foreground aria-expanded:text-foreground"
                )}
                onSelect={onPermissionModeSelect}
                showIndexShortcut
              />
            )}
          {!hideComposerOptions &&
          !hidePermissionMode &&
          permissionModeNotice &&
          !permissionModeNotice.locked ? (
            <Hint label={permissionModeNotice.title} side="top">
              <span
                data-slot="agent-input-permission-notice"
                className="inline-flex h-5 min-w-0 max-w-fit grow basis-0 items-center gap-1 rounded-full border border-info/40 bg-info/10 px-1.5 text-caption text-info-ink"
              >
                <InfoIcon aria-hidden className="size-3 shrink-0" />
                <span className="truncate">{permissionModeNotice.text}</span>
              </span>
            </Hint>
          ) : null}

          {onAttach && (
            <Hint label={labels.attach} side="top">
              <button
                type="button"
                className="grid size-6 place-items-center rounded-md text-muted-foreground transition-colors hover:text-foreground"
                aria-label={labels.attach}
                onClick={onAttach}
                disabled={disabled}
              >
                <PlusIcon className="size-4 stroke-[1.75]" />
              </button>
            </Hint>
          )}

          {actions}
        </div>

        <div className="flex items-center gap-2">
          {statusIndicator}
          {!hideComposerOptions &&
            (noSelectableModel && !modelMenuFooter ? (
              onModelMenuEmptyClick ? (
                <button
                  type="button"
                  data-slot="agent-input-composer-model"
                  className="flex h-6 max-w-40 items-center gap-1 rounded-md px-1 text-body font-normal text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
                  onClick={onModelMenuEmptyClick}
                >
                  <span className="truncate">{_t("model.unselected")}</span>
                </button>
              ) : (
                <span
                  data-slot="agent-input-composer-model"
                  className="flex h-6 max-w-40 items-center gap-1 rounded-md px-1 text-body font-normal text-muted-foreground"
                >
                  <span className="truncate">{_t("model.unselected")}</span>
                </span>
              )
            ) : (
              <AgentInputOptionMenu
                label={_t("model.label")}
                options={models}
                value={currentModel?.id}
                triggerHint={currentModel?.prefix ? optionFullText(currentModel) : undefined}
                trigger={
                  <span className="inline-flex min-w-0 items-center gap-1.5">
                    {currentModel?.icon ? (
                      <span className="flex shrink-0 items-center">{currentModel.icon}</span>
                    ) : null}
                    <PendingMark pending={pendingSettings?.model} className="truncate">
                      {currentModel
                        ? optionText(currentModel)
                        : _t("model.unselected")}
                    </PendingMark>
                  </span>
                }
                triggerClassName="h-6 rounded-md bg-transparent px-1 text-body font-normal text-muted-foreground hover:bg-muted/60 hover:text-foreground aria-expanded:text-foreground"
                triggerDataSlot="agent-input-composer-model"
                onSelect={onModelSelect}
                footer={modelMenuFooter}
                onOptionContextMenu={onModelOptionContextMenu}
              />
            ))}

          {!hideComposerOptions &&
            effortOptions &&
            effortOptions.length > 0 &&
            onEffortChange && (
              <AgentInputEffortControl
                options={effortOptions}
                value={selectedEffort}
                pending={pendingSettings?.effort}
                onSelect={onEffortSelect}
                fastMode={
                  onFastModeChange
                    ? {
                        enabled: fastModeEnabled === true,
                        onChange: onFastModeChange,
                      }
                    : undefined
                }
              />
            )}

          {contextUsage && (
            <AgentInputContextUsageButton
              usage={contextUsage}
              labels={labels}
            />
          )}
        </div>
      </div>

      {footer && (
        <div
          data-slot="agent-input-composer-footer"
          className="flex min-w-0 items-center gap-2 px-1.5 text-xs text-muted-foreground"
        >
          {footer}
        </div>
      )}
    </>
  )
}
