import * as React from "react"

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@vantaloom/ui/components/alert-dialog"
import { AgentInputAttachmentChip } from "./attachment-chip"
import { AgentInputChipItem } from "./chip-item"
import type {
  AgentInputAttachment,
  AgentInputChip,
  AgentInputComposerLabels,
} from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"
import type { PendingPasteState } from "./use-attachment-ingestion"

export function usePromptHistory({
  promptHistory,
  editorRef,
  getPrompt,
  setPromptProgrammatic,
}: {
  promptHistory?: string[]
  editorRef: React.RefObject<{ setCaretToEnd: () => void } | null>
  getPrompt: () => string
  setPromptProgrammatic: (next: string) => void
}) {
  const history = promptHistory ?? []
  const [historyCursor, setHistoryCursor] = React.useState<number | null>(null)
  const stashedDraftRef = React.useRef("")
  const browsingRef = React.useRef(false)

  React.useEffect(() => {
    setHistoryCursor(null)
    browsingRef.current = false
  }, [promptHistory])

  const loadHistoryPrompt = React.useCallback(
    (next: string) => {
      browsingRef.current = true
      setPromptProgrammatic(next)
      requestAnimationFrame(() => editorRef.current?.setCaretToEnd())
    },
    [editorRef, setPromptProgrammatic]
  )

  const navigateHistory = (direction: "older" | "newer"): boolean => {
    if (history.length === 0) return false
    if (direction === "older") {
      if (historyCursor === null) {
        stashedDraftRef.current = getPrompt()
        const index = history.length - 1
        setHistoryCursor(index)
        loadHistoryPrompt(history[index] ?? "")
        return true
      }
      if (historyCursor <= 0) return true
      const index = historyCursor - 1
      setHistoryCursor(index)
      loadHistoryPrompt(history[index] ?? "")
      return true
    }
    if (historyCursor === null) return false
    const index = historyCursor + 1
    if (index >= history.length) {
      setHistoryCursor(null)
      browsingRef.current = false
      loadHistoryPrompt(stashedDraftRef.current)
      browsingRef.current = false
      return true
    }
    setHistoryCursor(index)
    loadHistoryPrompt(history[index] ?? "")
    return true
  }

  const noteUserEdit = () => {
    if (!browsingRef.current && historyCursor !== null) setHistoryCursor(null)
    browsingRef.current = false
  }

  const resetHistoryBrowse = () => {
    setHistoryCursor(null)
    browsingRef.current = false
    stashedDraftRef.current = ""
  }

  return {
    hasHistory: history.length > 0,
    navigateHistory,
    noteUserEdit,
    resetHistoryBrowse,
  }
}

export function LargePasteConfirmDialog({
  pendingPaste,
  onCancel,
  onResolve,
}: {
  pendingPaste: PendingPasteState | null
  onCancel: () => void
  onResolve: (asFile: boolean) => void
}) {
  const _t = useT(NS)
  return (
    <AlertDialog
      open={pendingPaste !== null}
      onOpenChange={(open) => {
        if (!open) onCancel()
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{_t("paste.dialogTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {_t("paste.has")} {pendingPaste?.lines ?? 0} {_t("paste.lines")}
            {(pendingPaste?.chars ?? 0).toLocaleString()} {_t("paste.charsBody")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel onClick={() => onResolve(false)}>
            {_t("paste.direct")}
          </AlertDialogCancel>
          <AlertDialogAction autoFocus onClick={() => onResolve(true)}>
            {_t("paste.asFile")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

export function ComposerTopBars({
  labels,
  contextBar,
  chips,
}: {
  labels: Required<AgentInputComposerLabels>
  contextBar?: React.ReactNode
  chips: AgentInputChip[]
}) {
  return (
    <>
      {(contextBar || chips.length > 0) && (
        <div
          data-slot="agent-input-composer-context"
          className="mb-[3px] flex min-w-0 flex-wrap-reverse items-center gap-1.5 px-0.5"
        >
          {contextBar}
          {chips.map((chip) => (
            <AgentInputChipItem
              key={chip.id}
              chip={chip}
              removeLabel={labels.removeChip}
            />
          ))}
        </div>
      )}
    </>
  )
}

export function ComposerAttachmentRow({
  attachments,
  removeLabel,
  onRemove,
  onRetry,
}: {
  attachments: AgentInputAttachment[]
  removeLabel: string
  onRemove: (attachment: AgentInputAttachment) => void
  onRetry?: (attachment: AgentInputAttachment) => void
}) {
  if (attachments.length === 0) return null
  return (
    <div
      data-slot="agent-input-composer-attachments"
      className="flex min-w-0 flex-wrap items-center gap-2"
    >
      {attachments.map((attachment) => (
        <AgentInputAttachmentChip
          key={attachment.id}
          attachment={attachment}
          removeLabel={removeLabel}
          onRemove={() => onRemove(attachment)}
          onRetry={onRetry ? () => onRetry(attachment) : undefined}
        />
      ))}
    </div>
  )
}
