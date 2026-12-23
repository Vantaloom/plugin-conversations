import * as React from "react"

import {
  COMPOSER_SEND_KEY_HINTS,
  type ComposerSendKeyMode,
  isComposerSubmitKey,
} from "./agent-input-composer/send-key"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { cn } from "@vantaloom/ui/lib/utils"
import { AgentInputCommandMenu } from "./agent-input-composer/command-menu"
import {
  ComposerBottomToolbar,
  ComposerInlineActions,
} from "./agent-input-composer/composer-bottom-toolbar"
import { ComposerSurfaceDropOverlay } from "./agent-input-composer/composer-drop-overlay"
import {
  ComposerAttachmentRow,
  ComposerTopBars,
  LargePasteConfirmDialog,
  usePromptHistory,
} from "./agent-input-composer/composer-top-bars"
import { defaultLabels } from "./agent-input-composer/defaults"
import {
  attachmentBlocksSend,
  attachmentsFromFiles,
  nextAttachmentLabel,
} from "./agent-input-composer/helpers"
import { ComposerMenuProvider } from "./agent-input-composer/menu-group"
import { evaluateComposerSubmitGate } from "./agent-input-composer/model-submit-gate"
import {
  TokenEditor,
  type TokenEditorHandle,
} from "./agent-input-composer/token-editor"
import type {
  AgentInputAttachment,
  AgentInputAttachmentUpload,
  AgentInputChip,
  AgentInputComposerLabels,
  AgentInputComposerProps,
  AgentInputComposerSubmitPayload,
  AgentInputContextSegment,
  AgentInputContextUsage,
  AgentInputOption,
  AgentInputPendingSettings,
  AgentInputQuota,
  PromptCommandItem,
  PromptCommandProviders,
} from "./agent-input-composer/types"
import { useAttachmentIngestion } from "./agent-input-composer/use-attachment-ingestion"
import { useComposerMenus } from "./agent-input-composer/use-composer-menus"
import { COMPOSER_DROP_ATTR } from "../modules/composer/extension-points"
import { NS } from "./i18n"

function AgentInputComposer(props: AgentInputComposerProps) {
  const _t = useT(NS)
  const {
    value, defaultValue, onValueChange,
    permissionModes = [], permissionModeId, defaultPermissionModeId, onPermissionModeChange,
    models = [], hideComposerOptions = false, hidePermissionMode = false, permissionModeNotice,
    modelId, defaultModelId, onModelChange, modelMenuFooter, onModelOptionContextMenu, onModelMenuEmptyClick,
    statusIndicator, effortOptions, selectedEffort, onEffortChange, fastModeEnabled, onFastModeChange, pendingSettings,
    onSchedule, contextUsage, chips = [],
    contextBar, cornerSlot, toolbarExtras, attachments = [], onAttachmentsChange, uploadsEnabled = false,
    onRetryAttachment, onAttachmentRemoved, onCardDrop, commandProviders, actions, footer,
    running = false, stopPending = false, disabled = false, submitOnEnter = true,
    sendKeyMode: sendKeyModeProp,
    promptHistory, minRows = 2, maxRows = 7, onSubmit, allowSubmitWithoutModel, onStop, onAttach,
    labels: labelsProp, composerDropId, className, textareaClassName, toolbarClassName,
  } = props

  const labels = { ...defaultLabels, ...labelsProp }
  // 键位来自后端的通用设置（调用方按 prop 传，输入框 的 SettingsAwareComposer）；没传按默认 Enter 发送。
  const sendKeyMode: ComposerSendKeyMode = sendKeyModeProp ?? (!submitOnEnter ? "mod-enter" : "enter")
  const sendKeyHint = _t(COMPOSER_SEND_KEY_HINTS[sendKeyMode])
  const editorRef = React.useRef<TokenEditorHandle | null>(null)

  const isControlled = value !== undefined
  const promptRef = React.useRef(value ?? defaultValue ?? "")
  if (isControlled) promptRef.current = value
  const [hasPromptText, setHasPromptText] = React.useState(
    () => (value ?? defaultValue ?? "").trim().length > 0
  )
  const allowSubmitWithoutModelRef = React.useRef(allowSubmitWithoutModel)
  allowSubmitWithoutModelRef.current = allowSubmitWithoutModel
  const [allowWithoutModelState, setAllowWithoutModelState] = React.useState(
    () => Boolean(allowSubmitWithoutModel?.(value ?? defaultValue ?? ""))
  )
  React.useEffect(() => {
    if (!isControlled) {
      setAllowWithoutModelState(Boolean(allowSubmitWithoutModel?.(promptRef.current)))
    }
  }, [allowSubmitWithoutModel, isControlled])
  const [externalSync, setExternalSync] = React.useState(() => ({
    value: defaultValue ?? "",
    seq: 0,
  }))
  const effectiveHasPromptText = isControlled ? value.trim().length > 0 : hasPromptText
  const effectiveAllowWithoutModel = isControlled
    ? Boolean(allowSubmitWithoutModel?.(value))
    : allowWithoutModelState
  const getPrompt = React.useCallback(
    () => (isControlled ? value : promptRef.current),
    [isControlled, value]
  )

  const setPromptProgrammatic = React.useCallback(
    (next: string) => {
      if (!isControlled) {
        promptRef.current = next
        setHasPromptText(next.trim().length > 0)
        setAllowWithoutModelState(Boolean(allowSubmitWithoutModelRef.current?.(next)))
        setExternalSync((prev) => ({ value: next, seq: prev.seq + 1 }))
      }
      onValueChange?.(next)
    },
    [isControlled, onValueChange]
  )

  const menus = useComposerMenus({
    permissionModes,
    permissionModeId,
    defaultPermissionModeId,
    onPermissionModeChange,
    models,
    modelId,
    defaultModelId,
    onModelChange,
    onEffortChange,
    commandProviders,
    editorRef,
  })

  const ingestion = useAttachmentIngestion({
    attachments,
    onAttachmentsChange,
    uploadsEnabled,
    onAttachmentRemoved,
    onCardDrop,
    editorRef,
    isControlled,
    value,
    getPrompt,
    setPromptProgrammatic,
  })

  const history = usePromptHistory({
    promptHistory,
    editorRef,
    getPrompt,
    setPromptProgrammatic,
  })

  function handlePromptChange(next: string) {
    history.noteUserEdit()
    if (!isControlled) {
      promptRef.current = next
      setHasPromptText(next.trim().length > 0)
      setAllowWithoutModelState(Boolean(allowSubmitWithoutModelRef.current?.(next)))
    }
    ingestion.syncAttachmentTokensForPrompt(next)
    onValueChange?.(next)
  }

  const { modelMissing, canSubmit } = evaluateComposerSubmitGate({
    hasPromptOrAttachments: effectiveHasPromptText || attachments.length > 0,
    disabled,
    uploadsBlocking: ingestion.uploadsBlocking,
    hideComposerOptions,
    hasSelectedModel: Boolean(menus.currentModel),
    allowWithoutModel: effectiveAllowWithoutModel,
  })

  /** Enter：发出去（智能体在干活时是插话）；Tab：作为条件触发的待发送消息放进对话流最下面（设了条件才发）。 */
  function handleSubmit(mode: "send" | "schedule" = "send") {
    if (!canSubmit) return
    const handler = mode === "schedule" ? onSchedule : onSubmit
    if (!handler) return
    const accepted = handler({
      value: getPrompt(),
      modelId: menus.currentModel?.id,
      attachments: attachments.length > 0 ? attachments : undefined,
    })
    if (accepted === false) return
    history.resetHistoryBrowse()
    ingestion.clearTokenSync()
    setPromptProgrammatic("")
    menus.resetCommandSession()
    if (attachments.length > 0) onAttachmentsChange?.([])
  }

  return (
    <ComposerMenuProvider>
      <LargePasteConfirmDialog
        pendingPaste={ingestion.pendingPaste}
        onCancel={() => ingestion.setPendingPaste(null)}
        onResolve={ingestion.resolvePendingPaste}
      />
      <div
        data-slot="agent-input-composer"
        data-running={running}
        className={cn("relative grid w-full grid-cols-[minmax(0,1fr)] gap-1.5", className)}
      >
        <ComposerTopBars labels={labels} contextBar={contextBar} chips={chips} />

        <div className="relative">
          {commandProviders && menus.commandMenu?.open ? (
            <AgentInputCommandMenu
              open
              items={menus.commandMenu.items}
              activeIndex={menus.commandMenu.activeIndex}
              loading={menus.commandMenu.loading}
              onPick={menus.handlePickCommandItem}
            />
          ) : null}
          {cornerSlot ? (
            <div className="pointer-events-none absolute bottom-full right-2 z-20 flex translate-y-px justify-end">
              {cornerSlot}
            </div>
          ) : null}
          <div
            data-slot="agent-input-composer-surface"
            {...(composerDropId && !disabled ? { [COMPOSER_DROP_ATTR]: composerDropId } : {})}
            className="vtl-agent-input-composer-surface relative grid w-full gap-2 rounded-2xl border border-border px-3.5 py-2.5 shadow-sm transition-colors"
            onDragOver={disabled ? undefined : ingestion.handleSurfaceDragOver}
            onDrop={disabled ? undefined : ingestion.handleSurfaceDrop}
          >
            <ComposerAttachmentRow
              attachments={attachments}
              removeLabel={labels.removeAttachment}
              onRemove={ingestion.removeAttachment}
              onRetry={onRetryAttachment}
            />

            <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2">
              <TokenEditor
                ref={editorRef}
                value={isControlled ? value : externalSync.value}
                externalSeq={isControlled ? undefined : externalSync.seq}
                disabled={disabled}
                minRows={minRows}
                maxRows={maxRows}
                placeholder={labels.placeholder}
                className={textareaClassName}
                onValueChange={handlePromptChange}
                onPaste={ingestion.handlePaste}
                resolveAttachmentToken={ingestion.resolveAttachmentToken}
                onCaretContextChange={commandProviders ? menus.handleCaretContextChange : undefined}
                onKeyDown={(event) => {
                  if (menus.handleCommandMenuKeyDown(event)) return
                  if (
                    history.hasHistory &&
                    event.shiftKey &&
                    !event.altKey &&
                    !event.ctrlKey &&
                    !event.metaKey &&
                    (event.key === "ArrowUp" || event.key === "ArrowDown") &&
                    !event.nativeEvent.isComposing
                  ) {
                    if (history.navigateHistory(event.key === "ArrowUp" ? "older" : "newer")) {
                      event.preventDefault()
                      return
                    }
                  }
                  if (onSchedule && event.key === "Tab" && !event.shiftKey && !event.nativeEvent.isComposing && canSubmit) {
                    event.preventDefault()
                    handleSubmit("schedule")
                    return
                  }
                  if (!event.nativeEvent.isComposing && isComposerSubmitKey(sendKeyMode, event)) {
                    event.preventDefault()
                    handleSubmit()
                  }
                  if (event.key === "Escape" && running && !effectiveHasPromptText && onStop) {
                    event.preventDefault()
                    onStop()
                  }
                }}
              />

              <ComposerInlineActions
                running={running}
                stopPending={stopPending}
                hasPrompt={effectiveHasPromptText || attachments.length > 0}
                canSubmit={canSubmit}
                modelMissing={modelMissing}
                uploadsBlocking={ingestion.uploadsBlocking}
                uploadsFailed={ingestion.uploadsFailed}
                sendKeyHint={sendKeyHint}
                labels={labels}
                onStop={onStop}
                onSubmit={() => handleSubmit()}
              />
            </div>
          </div>
          {composerDropId ? <ComposerSurfaceDropOverlay composerDropId={composerDropId} /> : null}
        </div>

        <ComposerBottomToolbar
          toolbarClassName={toolbarClassName}
          toolbarExtras={toolbarExtras}
          hideComposerOptions={hideComposerOptions}
          hidePermissionMode={hidePermissionMode}
          permissionModeNotice={permissionModeNotice}
          visiblePermissionModes={menus.visiblePermissionModes}
          currentPermissionMode={menus.currentPermissionMode}
          onPermissionModeSelect={menus.handlePermissionModeChange}
          onAttach={onAttach}
          disabled={disabled}
          labels={labels}
          actions={actions}
          statusIndicator={statusIndicator}
          noSelectableModel={menus.noSelectableModel}
          modelMenuFooter={modelMenuFooter}
          onModelMenuEmptyClick={onModelMenuEmptyClick}
          models={models}
          currentModel={menus.currentModel}
          onModelSelect={menus.handleModelChange}
          onModelOptionContextMenu={onModelOptionContextMenu}
          effortOptions={effortOptions}
          selectedEffort={selectedEffort}
          onEffortChange={onEffortChange}
          onEffortSelect={menus.handleEffortChange}
          fastModeEnabled={fastModeEnabled}
          onFastModeChange={onFastModeChange}
          pendingSettings={pendingSettings}
          contextUsage={contextUsage}
          footer={footer}
        />
      </div>
    </ComposerMenuProvider>
  )
}

export {
  AgentInputComposer,
  attachmentsFromFiles,
  nextAttachmentLabel,
  attachmentBlocksSend,
  type AgentInputChip,
  type AgentInputAttachment,
  type AgentInputAttachmentUpload,
  type AgentInputComposerLabels,
  type AgentInputComposerProps,
  type AgentInputComposerSubmitPayload,
  type AgentInputContextUsage,
  type AgentInputContextSegment,
  type AgentInputQuota,
  type AgentInputOption,
  type AgentInputPendingSettings,
  type PromptCommandItem,
  type PromptCommandProviders,
}
