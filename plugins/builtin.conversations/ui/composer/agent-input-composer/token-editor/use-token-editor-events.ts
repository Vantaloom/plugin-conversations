import * as React from "react"

import {
  TokenImagePreview,
  TokenQuotePreview,
  type PromptTokenAttachmentMeta,
  type PromptTokenQuoteMeta,
  type PromptTokenSegment,
} from "../prompt-tokens"
import { useTokenMouseSelection } from "../token-editor-selection"

import {
  atomPlainLength,
  collectEditorAtoms,
  padInsertAroundTokens,
  segmentOfTokenRaw,
  serializeEditorDom,
  TOKEN_RAW_ATTR,
  tokenSegmentPreviewable,
} from "./dom-serializer"

export function useTokenEditorEvents({
  rootRef,
  disabled,
  hasTokensRef,
  composingRef,
  value,
  externalSeq,
  onKeyDown,
  onPaste,
  resolveAttachmentToken,
  resolveQuoteToken,
  emitFromDom,
  updateCaretContext,
  applyValueEdit,
  getSelectionPlainRange,
  insertPlainTextAtCaret,
}: {
  rootRef: React.RefObject<HTMLDivElement | null>
  disabled: boolean
  hasTokensRef: React.RefObject<boolean>
  composingRef: React.MutableRefObject<boolean>
  value: string
  externalSeq?: number
  onKeyDown?: (event: React.KeyboardEvent) => void
  onPaste?: (event: React.ClipboardEvent) => void
  resolveAttachmentToken?: (label: string) => PromptTokenAttachmentMeta | undefined
  resolveQuoteToken?: (label: string) => PromptTokenQuoteMeta | undefined
  emitFromDom: () => void
  updateCaretContext: () => void
  applyValueEdit: (nextValue: string, caretOffset: number) => void
  getSelectionPlainRange: () => { start: number; end: number } | null
  insertPlainTextAtCaret: (text: string) => void
}) {
  const {
    onMouseDown: handleSelectMouseDown,
    onDragStart: handleSelectDragStart,
    consumeDrag,
  } = useTokenMouseSelection(rootRef, disabled)

  const maybeDeleteAdjacentToken = React.useCallback(
    (event: React.KeyboardEvent) => {
      if (!hasTokensRef.current) return
      const root = rootRef.current
      if (!root) return
      const selection = root.ownerDocument.getSelection()
      if (!selection || !selection.isCollapsed) return
      const range = getSelectionPlainRange()
      if (!range) return
      const caret = range.start
      const current = serializeEditorDom(root)
      let pos = 0
      for (const atom of collectEditorAtoms(root)) {
        const len = atomPlainLength(atom)
        const end = pos + len
        if (atom.kind === "token") {
          if (event.key === "Backspace" && caret === end) {
            event.preventDefault()
            applyValueEdit(current.slice(0, pos) + current.slice(end), pos)
            return
          }
          if (event.key === "Delete" && caret === pos) {
            event.preventDefault()
            applyValueEdit(current.slice(0, pos) + current.slice(end), pos)
            return
          }
        }
        pos = end
      }
    },
    [applyValueEdit, getSelectionPlainRange, hasTokensRef, rootRef]
  )

  React.useEffect(() => {
    const root = rootRef.current
    if (!root) return undefined
    const onBeforeInput = (event: InputEvent) => {
      if (!hasTokensRef.current) return
      if (composingRef.current || event.isComposing) return
      if (event.inputType !== "insertText") return
      const data = event.data ?? ""
      if (!data) return
      const selection = root.ownerDocument.getSelection()
      if (!selection || !selection.isCollapsed) return
      const range = getSelectionPlainRange()
      if (!range) return
      const caret = range.start
      const padded = padInsertAroundTokens(root, caret, caret, data)
      if (padded.text === data) return
      event.preventDefault()
      const current = serializeEditorDom(root)
      applyValueEdit(
        current.slice(0, caret) + padded.text + current.slice(caret),
        caret + padded.lead + data.length
      )
    }
    root.addEventListener("beforeinput", onBeforeInput)
    return () => root.removeEventListener("beforeinput", onBeforeInput)
  }, [applyValueEdit, composingRef, getSelectionPlainRange, hasTokensRef, rootRef])

  const [preview, setPreview] = React.useState<{
    anchor: HTMLElement
    segment: PromptTokenSegment
  } | null>(null)

  const closePreview = React.useCallback(() => {
    setPreview((current) => {
      if (current) current.anchor.dataset.state = "closed"
      return null
    })
  }, [])

  const previewContent = React.useMemo(() => {
    if (!preview) return null
    const { segment } = preview
    if (segment.kind === "attach") {
      const meta = resolveAttachmentToken?.(segment.name)
      const url = meta?.kind === "image" ? meta.url : undefined
      return url ? React.createElement(TokenImagePreview, { url, name: meta?.name }) : null
    }
    if (segment.kind === "quote") {
      const meta = resolveQuoteToken?.(segment.name)
      return meta ? React.createElement(TokenQuotePreview, { meta }) : null
    }
    return null
  }, [preview, resolveAttachmentToken, resolveQuoteToken])

  const handleTokenClick = React.useCallback(
    (event: React.MouseEvent) => {
      if (consumeDrag()) return
      const target = event.target
      if (!(target instanceof Element)) return
      const span = target.closest<HTMLElement>(`[${TOKEN_RAW_ATTR}]`)
      if (!span || !rootRef.current?.contains(span)) return
      const segment = segmentOfTokenRaw(span.getAttribute(TOKEN_RAW_ATTR) ?? "")
      if (!segment || !tokenSegmentPreviewable(segment)) return
      setPreview((current) => {
        if (current) current.anchor.dataset.state = "closed"
        if (current?.anchor === span) return null
        span.dataset.state = "open"
        return { anchor: span, segment }
      })
    },
    [consumeDrag, rootRef]
  )

  React.useEffect(() => {
    closePreview()
  }, [value, externalSeq, closePreview])

  const handleInput = React.useCallback(() => {
    emitFromDom()
    updateCaretContext()
  }, [emitFromDom, updateCaretContext])

  const handleCompositionStart = React.useCallback(() => {
    composingRef.current = true
  }, [composingRef])

  const handleCompositionEnd = React.useCallback(() => {
    composingRef.current = false
    emitFromDom()
    updateCaretContext()
  }, [composingRef, emitFromDom, updateCaretContext])

  const handleKeyDown = React.useCallback(
    (event: React.KeyboardEvent) => {
      onKeyDown?.(event)
      if (event.defaultPrevented) return
      if (event.nativeEvent.isComposing) return
      if (event.key === "Enter") {
        event.preventDefault()
        insertPlainTextAtCaret("\n")
        return
      }
      if (event.key === "Backspace" || event.key === "Delete") {
        maybeDeleteAdjacentToken(event)
      }
    },
    [insertPlainTextAtCaret, maybeDeleteAdjacentToken, onKeyDown]
  )

  const handlePaste = React.useCallback(
    (event: React.ClipboardEvent) => {
      onPaste?.(event)
      if (event.defaultPrevented) return
      event.preventDefault()
      const text = event.clipboardData?.getData("text/plain") ?? ""
      if (!text) return
      insertPlainTextAtCaret(text)
    },
    [insertPlainTextAtCaret, onPaste]
  )

  const handleCopy = React.useCallback(
    (event: React.ClipboardEvent) => {
      const range = getSelectionPlainRange()
      const root = rootRef.current
      if (!range || !root || range.start === range.end) return
      event.preventDefault()
      event.clipboardData?.setData(
        "text/plain",
        serializeEditorDom(root).slice(range.start, range.end)
      )
    },
    [getSelectionPlainRange, rootRef]
  )

  const handleCut = React.useCallback(
    (event: React.ClipboardEvent) => {
      const range = getSelectionPlainRange()
      const root = rootRef.current
      if (!range || !root || range.start === range.end) return
      event.preventDefault()
      const current = serializeEditorDom(root)
      event.clipboardData?.setData(
        "text/plain",
        current.slice(range.start, range.end)
      )
      applyValueEdit(
        current.slice(0, range.start) + current.slice(range.end),
        range.start
      )
    },
    [applyValueEdit, getSelectionPlainRange, rootRef]
  )

  const handleBlur = React.useCallback(() => {
    updateCaretContext()
  }, [updateCaretContext])

  return {
    preview,
    previewContent,
    closePreview,
    handleInput,
    handleCompositionStart,
    handleCompositionEnd,
    handleKeyDown,
    handlePaste,
    handleCopy,
    handleCut,
    handleSelectMouseDown,
    handleSelectDragStart,
    handleTokenClick,
    handleBlur,
  }
}
