import * as React from "react"

import { toast } from "@vantaloom/ui/components/sonner"
import {
  attachmentBlocksSend,
  attachmentsFromFiles,
} from "./helpers"
import {
  largePasteStats,
  pastedFileName,
} from "./paste-as-file"
import type { PromptTokenAttachmentMeta } from "./prompt-tokens"
import type { TokenEditorHandle } from "./token-editor"
import type { AgentInputAttachment } from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

export type PendingPasteState = {
  text: string
  start: number
  end: number
  lines: number
  chars: number
}

export function useAttachmentIngestion({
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
}: {
  attachments: AgentInputAttachment[]
  onAttachmentsChange?: (attachments: AgentInputAttachment[]) => void
  uploadsEnabled: boolean
  onAttachmentRemoved?: (
    attachment: AgentInputAttachment,
    reason: "explicit" | "token"
  ) => void
  onCardDrop?: (event: React.DragEvent) => AgentInputAttachment | null | undefined
  editorRef: React.RefObject<TokenEditorHandle | null>
  isControlled: boolean
  value?: string
  getPrompt: () => string
  setPromptProgrammatic: (next: string) => void
}) {
  const _t = useT(NS)

  const uploadsBlocking = attachments.some(attachmentBlocksSend)
  const uploadsFailed = attachments.some(
    (attachment) => attachment.upload?.state === "failed"
  )

  const prevPromptRef = React.useRef(getPrompt())
  // 正文里删掉了 token 的附件：留着，token 撤销回来时附件跟着回来（syncAttachmentTokensForPrompt）。
  const tokenRemovedRef = React.useRef(new Map<string, AgentInputAttachment>())

  const ingestPastedFiles = React.useCallback(
    async (files: File[], caretOffset?: number, replaceEnd?: number) => {
      if (files.length === 0 || !onAttachmentsChange) return
      const rejected: string[] = []
      // 编号也避开删了 token、还等着撤销找回的附件：复用它的编号，新文件的 token 一写进正文就会把旧附件
      // 「找回来」，新文件反倒成了孤儿（UX 2）。一条消息里一个编号只给一个文件。
      const taken = [...attachments, ...tokenRemovedRef.current.values()]
      const created = await attachmentsFromFiles(files, taken, {
        uploads: uploadsEnabled,
        rejected,
      })
      if (rejected.length > 0) {
        toast.error(_t("drop.notTextFile", { names: rejected.join(", ") }))
      }
      if (created.length === 0) return
      onAttachmentsChange([...attachments, ...created])
      const markers = created
        .map((att) => (att.label ? `[${att.label}]` : ""))
        .filter(Boolean)
        .join("")
      if (markers) {
        const editor = editorRef.current
        const insertAt =
          caretOffset ??
          editor?.getCaretWord()?.caretOffset ??
          getPrompt().length
        editor?.replaceRange(
          insertAt,
          Math.max(insertAt, replaceEnd ?? insertAt),
          markers
        )
      }
    },
    [_t, attachments, editorRef, getPrompt, onAttachmentsChange, uploadsEnabled]
  )

  const [pendingPaste, setPendingPaste] =
    React.useState<PendingPasteState | null>(null)

  const resolvePendingPaste = React.useCallback(
    (asFile: boolean) => {
      const pending = pendingPaste
      setPendingPaste(null)
      if (!pending) return
      if (asFile) {
        const file = new File([pending.text], pastedFileName(new Date()), {
          type: "text/plain",
        })
        void ingestPastedFiles([file], pending.start, pending.end)
        return
      }
      editorRef.current?.replaceRange(pending.start, pending.end, pending.text)
    },
    [editorRef, ingestPastedFiles, pendingPaste]
  )

  const handlePaste = React.useCallback(
    (event: React.ClipboardEvent) => {
      if (!onAttachmentsChange) return
      const files = clipboardFiles(event.clipboardData)
      if (files.length === 0) {
        const text = event.clipboardData?.getData("text/plain") ?? ""
        const stats = largePasteStats(text)
        if (!stats) return
        event.preventDefault()
        const range = editorRef.current?.getSelectionRange() ?? {
          start: getPrompt().length,
          end: getPrompt().length,
        }
        if (uploadsEnabled) {
          // 长文本直接变成一个 txt 附件放进会话（正文里留它的 token），不再问。
          const file = new File([text], pastedFileName(new Date()), { type: "text/plain" })
          void ingestPastedFiles([file], range.start, range.end)
          return
        }
        setPendingPaste({ text, ...range, ...stats })
        return
      }
      event.preventDefault()
      const caretOffset = editorRef.current?.getCaretWord()?.caretOffset
      void ingestPastedFiles(files, caretOffset)
    },
    [editorRef, getPrompt, ingestPastedFiles, onAttachmentsChange, uploadsEnabled]
  )

  const resolveAttachmentToken = React.useCallback(
    (label: string): PromptTokenAttachmentMeta | undefined => {
      const attachment = attachments.find((item) => item.label === label)
      if (!attachment) return undefined
      return {
        kind: attachment.kind,
        name: attachment.name,
        url: attachment.kind === "image" ? attachment.dataUrl : undefined,
      }
    },
    [attachments]
  )

  const clearTokenSync = React.useCallback(() => {
    tokenRemovedRef.current.clear()
    prevPromptRef.current = ""
  }, [])

  const removeAttachment = React.useCallback(
    (target: AgentInputAttachment) => {
      onAttachmentsChange?.(attachments.filter((item) => item.id !== target.id))
      onAttachmentRemoved?.(target, "explicit")
      tokenRemovedRef.current.delete(target.label ?? "")
      if (target.label) {
        const marker = `[${target.label}]`
        const currentPrompt = getPrompt()
        if (currentPrompt.includes(marker)) {
          const next = currentPrompt.split(marker).join("")
          prevPromptRef.current = next
          setPromptProgrammatic(next)
        }
      }
    },
    [
      attachments,
      getPrompt,
      onAttachmentRemoved,
      onAttachmentsChange,
      setPromptProgrammatic,
    ]
  )

  const syncAttachmentTokensForPrompt = React.useCallback(
    (nextPrompt: string) => {
      const before = prevPromptRef.current
      prevPromptRef.current = nextPrompt
      if (!onAttachmentsChange || before === nextPrompt) return
      if (attachments.length === 0 && tokenRemovedRef.current.size === 0) return
      const marker = (label: string) => `[${label}]`
      const gone = attachments.filter(
        (attachment) =>
          attachment.label &&
          before.includes(marker(attachment.label)) &&
          !nextPrompt.includes(marker(attachment.label))
      )
      const back = [...tokenRemovedRef.current.values()].filter(
        (attachment) =>
          attachment.label &&
          nextPrompt.includes(marker(attachment.label)) &&
          !attachments.some((item) => item.label === attachment.label)
      )
      if (gone.length === 0 && back.length === 0) return
      for (const attachment of gone) {
        tokenRemovedRef.current.set(attachment.label ?? "", attachment)
        onAttachmentRemoved?.(attachment, "token")
      }
      for (const attachment of back) {
        tokenRemovedRef.current.delete(attachment.label ?? "")
      }
      const goneIds = new Set(gone.map((attachment) => attachment.id))
      onAttachmentsChange([
        ...attachments.filter((attachment) => !goneIds.has(attachment.id)),
        ...back.map((attachment) =>
          attachment.upload && attachment.upload.state !== "failed"
            ? {
                ...attachment,
                upload: {
                  state: "queued" as const,
                  loaded: 0,
                  total: attachment.upload.total,
                },
              }
            : attachment
        ),
      ])
    },
    [attachments, onAttachmentRemoved, onAttachmentsChange]
  )

  React.useEffect(() => {
    if (!isControlled || value === undefined) return
    syncAttachmentTokensForPrompt(value)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isControlled, value])

  const hasDropHandlers = Boolean(onCardDrop || onAttachmentsChange)

  const handleSurfaceDragOver = React.useMemo(
    () =>
      hasDropHandlers
        ? (event: React.DragEvent<HTMLDivElement>) => {
            if (event.dataTransfer.types.length > 0) {
              event.preventDefault()
              event.dataTransfer.dropEffect = "copy"
            }
          }
        : undefined,
    [hasDropHandlers]
  )

  const handleSurfaceDrop = React.useMemo(
    () =>
      hasDropHandlers
        ? (event: React.DragEvent<HTMLDivElement>) => {
            const attachment = onCardDrop?.(event)
            if (attachment && onAttachmentsChange) {
              event.preventDefault()
              onAttachmentsChange([...attachments, attachment])
              return
            }
            const items = Array.from(event.dataTransfer?.items ?? [])
            const folderNames = new Set<string>()
            for (const item of items) {
              const entry = item.webkitGetAsEntry?.()
              if (entry?.isDirectory) folderNames.add(entry.name)
            }
            const files = Array.from(event.dataTransfer?.files ?? []).filter(
              (file) => !folderNames.has(file.name)
            )
            if (folderNames.size > 0) {
              event.preventDefault()
              toast.info(
                _t("drop.folderHint", { names: [...folderNames].join(", ") })
              )
            }
            if (files.length > 0 && onAttachmentsChange) {
              event.preventDefault()
              void ingestPastedFiles(files, getPrompt().length)
              return
            }
            // 从浏览器等外面拖进来的文字 / 链接：接到正文里（长文本变成 txt 附件）；拦下浏览器默认的插入，
            // 它会绕过 token 编辑器直接改 DOM。
            const dropped = event.dataTransfer?.getData("text/plain") || event.dataTransfer?.getData("text/uri-list") || ""
            if (dropped && folderNames.size === 0) {
              event.preventDefault()
              const at = getPrompt().length
              if (uploadsEnabled && largePasteStats(dropped) && onAttachmentsChange) {
                const file = new File([dropped], pastedFileName(new Date()), { type: "text/plain" })
                void ingestPastedFiles([file], at)
              } else {
                editorRef.current?.replaceRange(at, at, (at > 0 && !/\s$/.test(getPrompt()) ? " " : "") + dropped)
              }
            }
          }
        : undefined,
    [
      _t,
      attachments,
      editorRef,
      getPrompt,
      hasDropHandlers,
      ingestPastedFiles,
      onAttachmentsChange,
      onCardDrop,
      uploadsEnabled,
    ]
  )

  return {
    uploadsBlocking,
    uploadsFailed,
    pendingPaste,
    setPendingPaste,
    resolvePendingPaste,
    handlePaste,
    resolveAttachmentToken,
    removeAttachment,
    clearTokenSync,
    syncAttachmentTokensForPrompt,
    handleSurfaceDragOver,
    handleSurfaceDrop,
  }
}

/**
 * 剪贴板里的文件：先看 files；截图工具常常只把图片放在 items 里（files 是空的），再从 items 逐个 getAsFile。
 */
function clipboardFiles(data: DataTransfer | null): File[] {
  if (!data) return []
  const files = Array.from(data.files ?? [])
  if (files.length > 0) return files
  const out: File[] = []
  for (const item of Array.from(data.items ?? [])) {
    if (item.kind !== "file") continue
    const file = item.getAsFile()
    if (file) out.push(file)
  }
  return out
}
