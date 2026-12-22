import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { AnchoredHint } from "@vantaloom/plugin-sdk/shared/hint"
import {
  insertNeedsTrailingDelimiter,
  TokenPreviewPopover,
  type PromptTokenAttachmentMeta,
  type PromptTokenQuoteMeta,
} from "./prompt-tokens"

import {
  type CaretContext,
  computeEditorCaretContext,
  getEditorCaretWord,
  getEditorSelectionPlainRange,
  isEditorFocused,
  placeCaretInRoot,
  plainOffsetOfPoint,
  resolveTriggerReplacementRange,
} from "./token-editor/caret-mapping"
import {
  ensureGuardBr,
  padInsertAroundTokens,
  rebuildEditorDom,
  serializeEditorDom,
  TOKEN_RAW_ATTR,
} from "./token-editor/dom-serializer"
import { useTokenEditorEvents } from "./token-editor/use-token-editor-events"

type TokenEditorHandle = {
  focus: () => void
  setCaretToEnd: () => void
  replaceTriggerWith: (insert: string, opts?: { tokenize: boolean }) => void
  getPlainValue: () => string
  getCaretWord: () => { word: string; startOffset: number; caretOffset: number } | null
  getSelectionRange: () => { start: number; end: number } | null
  replaceRange: (start: number, end: number, insert: string, opts?: { tokenize?: boolean }) => void
}

type TokenEditorProps = {
  value: string
  externalSeq?: number
  onValueChange: (value: string) => void
  placeholder?: string
  disabled?: boolean
  minRows: number
  maxRows: number
  className?: string
  onKeyDown?: (event: React.KeyboardEvent) => void
  onPaste?: (event: React.ClipboardEvent) => void
  onCaretContextChange?: (ctx: CaretContext | null) => void
  resolveAttachmentToken?: (label: string) => PromptTokenAttachmentMeta | undefined
  resolveQuoteToken?: (label: string) => PromptTokenQuoteMeta | undefined
}

const TokenEditor = React.forwardRef<TokenEditorHandle, TokenEditorProps>(
  function TokenEditor(
    {
      value,
      externalSeq,
      onValueChange,
      placeholder,
      disabled = false,
      minRows,
      maxRows,
      className,
      onKeyDown,
      onPaste,
      onCaretContextChange,
      resolveAttachmentToken,
      resolveQuoteToken,
    },
    ref
  ) {
    const rootRef = React.useRef<HTMLDivElement | null>(null)
    const [hoveredToken, setHoveredToken] = React.useState<HTMLElement | null>(null)
    const [isEmpty, setIsEmpty] = React.useState(() => value === "")
    const hasTokensRef = React.useRef(false)
    const lastDomValueRef = React.useRef<string | null>(null)
    const composingRef = React.useRef(false)
    const recentEmitsRef = React.useRef<string[]>([])
    const lastPingKeyRef = React.useRef("")

    const onValueChangeRef = React.useRef(onValueChange)
    const onCaretContextChangeRef = React.useRef(onCaretContextChange)
    React.useLayoutEffect(() => {
      onValueChangeRef.current = onValueChange
      onCaretContextChangeRef.current = onCaretContextChange
    })

    const placeCaret = React.useCallback((offset: number) => {
      if (rootRef.current) placeCaretInRoot(rootRef.current, offset)
    }, [])

    const updateCaretContext = React.useCallback(() => {
      const root = rootRef.current
      if (!root || !onCaretContextChangeRef.current) return
      const ctx = computeEditorCaretContext(root)
      let key: string
      if (ctx) {
        key = `c:${ctx.trigger}:${ctx.query}:${ctx.triggerOffset}:${ctx.caretOffset}`
      } else if (isEditorFocused(root)) {
        const selection = root.ownerDocument.getSelection()
        let offset: number | null = null
        if (selection && selection.rangeCount > 0) {
          if (
            !hasTokensRef.current &&
            root.childNodes.length <= 2 &&
            selection.focusNode === root.firstChild &&
            selection.focusNode?.nodeType === Node.TEXT_NODE
          ) {
            offset = selection.focusOffset
          } else {
            offset = plainOffsetOfPoint(root, selection.focusNode, selection.focusOffset)
          }
        }
        key = `n:${offset ?? "x"}`
      } else {
        key = "n:blur"
      }
      if (key === lastPingKeyRef.current) return
      lastPingKeyRef.current = key
      onCaretContextChangeRef.current(ctx)
    }, [])

    const emitFromDom = React.useCallback(() => {
      const root = rootRef.current
      if (!root) return
      if (!composingRef.current) ensureGuardBr(root)
      const next = serializeEditorDom(root)
      lastDomValueRef.current = next
      setIsEmpty(next === "")
      recentEmitsRef.current.push(next)
      if (recentEmitsRef.current.length > 16) recentEmitsRef.current.shift()
      onValueChangeRef.current?.(next)
    }, [])

    const applyValueEdit = React.useCallback(
      (nextValue: string, caretOffset: number) => {
        const root = rootRef.current
        if (!root) return
        hasTokensRef.current = rebuildEditorDom(root, nextValue)
        lastDomValueRef.current = nextValue
        setIsEmpty(nextValue === "")
        if (isEditorFocused(root)) placeCaret(caretOffset)
        recentEmitsRef.current.push(nextValue)
        if (recentEmitsRef.current.length > 16) recentEmitsRef.current.shift()
        onValueChangeRef.current?.(nextValue)
        updateCaretContext()
      },
      [placeCaret, updateCaretContext]
    )

    const getSelectionPlainRange = React.useCallback(
      () => (rootRef.current ? getEditorSelectionPlainRange(rootRef.current) : null),
      []
    )

    const insertPlainTextAtCaret = React.useCallback(
      (text: string) => {
        const root = rootRef.current
        if (!root) return
        const range = getSelectionPlainRange()
        const current = serializeEditorDom(root)
        const start = range?.start ?? current.length
        const end = range?.end ?? current.length
        const padded = padInsertAroundTokens(root, start, end, text)
        applyValueEdit(
          current.slice(0, start) + padded.text + current.slice(end),
          start + padded.lead + text.length
        )
      },
      [applyValueEdit, getSelectionPlainRange]
    )

    const events = useTokenEditorEvents({
      rootRef,
      disabled: Boolean(disabled),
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
    })

    const initializedRef = React.useRef(false)
    React.useLayoutEffect(() => {
      const root = rootRef.current
      if (!root) return
      if (!initializedRef.current) {
        initializedRef.current = true
        hasTokensRef.current = rebuildEditorDom(root, value)
        lastDomValueRef.current = value
        setIsEmpty(value === "")
        recentEmitsRef.current = []
        return
      }
      if (lastDomValueRef.current === value) {
        recentEmitsRef.current = []
        return
      }
      const current = serializeEditorDom(root)
      lastDomValueRef.current = current
      if (current === value) {
        setIsEmpty(value === "")
        recentEmitsRef.current = []
        return
      }
      const focused = isEditorFocused(root)
      if (focused && externalSeq === undefined) {
        const idx = recentEmitsRef.current.indexOf(value)
        if (idx >= 0) {
          recentEmitsRef.current = recentEmitsRef.current.slice(idx + 1)
          return
        }
      }
      hasTokensRef.current = rebuildEditorDom(root, value)
      lastDomValueRef.current = value
      setIsEmpty(value === "")
      recentEmitsRef.current = []
      if (focused) placeCaret(value.length)
    }, [value, externalSeq, placeCaret])

    React.useLayoutEffect(() => {
      const root = rootRef.current
      if (!root) return
      const style = getComputedStyle(root)
      const lineHeight = Number.parseFloat(style.lineHeight)
      const lh = Number.isFinite(lineHeight) ? lineHeight : 21
      const padding =
        (Number.parseFloat(style.paddingTop) || 0) +
        (Number.parseFloat(style.paddingBottom) || 0)
      root.style.minHeight = `${lh * minRows + padding}px`
      root.style.maxHeight = `${lh * maxRows + padding}px`
    }, [minRows, maxRows])

    React.useEffect(() => {
      const doc = rootRef.current?.ownerDocument ?? document
      const handleSelectionChange = () => updateCaretContext()
      doc.addEventListener("selectionchange", handleSelectionChange)
      return () => doc.removeEventListener("selectionchange", handleSelectionChange)
    }, [updateCaretContext])

    React.useImperativeHandle(
      ref,
      (): TokenEditorHandle => ({
        focus: () => {
          const root = rootRef.current
          if (!root) return
          root.focus()
          placeCaret(serializeEditorDom(root).length)
          updateCaretContext()
        },
        setCaretToEnd: () => {
          const root = rootRef.current
          if (!root) return
          placeCaret(serializeEditorDom(root).length)
          updateCaretContext()
        },
        getPlainValue: () => (rootRef.current ? serializeEditorDom(rootRef.current) : ""),
        getCaretWord: () => (rootRef.current ? getEditorCaretWord(rootRef.current) : null),
        getSelectionRange: () => {
          const root = rootRef.current
          return root && isEditorFocused(root) ? getSelectionPlainRange() : null
        },
        replaceRange: (start, end, insert, opts) => {
          const root = rootRef.current
          if (!root) return
          const current = serializeEditorDom(root)
          const s = Math.max(0, Math.min(start, current.length))
          const e = Math.max(s, Math.min(end, current.length))
          const inserted = opts?.tokenize && insertNeedsTrailingDelimiter(insert) ? `${insert} ` : insert
          root.focus()
          applyValueEdit(current.slice(0, s) + inserted + current.slice(e), s + inserted.length)
        },
        replaceTriggerWith: (insert, opts) => {
          const root = rootRef.current
          if (!root) return
          root.focus()
          const current = serializeEditorDom(root)
          const inserted = opts?.tokenize && insertNeedsTrailingDelimiter(insert) ? `${insert} ` : insert
          const { start, end } = resolveTriggerReplacementRange(root, current.length)
          applyValueEdit(current.slice(0, start) + inserted + current.slice(end), start + inserted.length)
        },
      }),
      [applyValueEdit, getSelectionPlainRange, placeCaret, updateCaretContext]
    )

    return (
      <div className="relative min-w-0">
        <div
          ref={rootRef}
          role="textbox"
          // L56：token 的悬停提示（原来是 DOM 上的原生 title）：委托在编辑区上，悬停到哪个 token 就锚在哪个。
          onPointerOver={(event) => {
            const target = event.target instanceof Element ? event.target.closest<HTMLElement>(`[${TOKEN_RAW_ATTR}]`) : null
            setHoveredToken(target && rootRef.current?.contains(target) ? target : null)
          }}
          onPointerLeave={() => setHoveredToken(null)}
          aria-multiline="true"
          aria-disabled={disabled || undefined}
          aria-placeholder={placeholder}
          contentEditable={!disabled}
          suppressContentEditableWarning
          data-slot="agent-input-composer-textarea"
          className={cn(
            "w-full whitespace-pre-wrap break-words px-0.5 py-0.5 text-reading font-medium leading-[1.5] text-foreground outline-none",
            "overflow-y-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
            disabled && "cursor-not-allowed opacity-60",
            className
          )}
          onInput={events.handleInput}
          onCompositionStart={events.handleCompositionStart}
          onCompositionEnd={events.handleCompositionEnd}
          onKeyDown={events.handleKeyDown}
          onPaste={events.handlePaste}
          onCopy={events.handleCopy}
          onCut={events.handleCut}
          onMouseDown={events.handleSelectMouseDown}
          onDragStart={events.handleSelectDragStart}
          onClick={events.handleTokenClick}
          onBlur={events.handleBlur}
        />
        <AnchoredHint
          anchor={events.preview ? null : hoveredToken}
          label={hoveredToken?.getAttribute(TOKEN_RAW_ATTR)?.trim()}
        />
        {events.preview && events.previewContent ? (
          <TokenPreviewPopover
            anchor={events.preview.anchor}
            open
            onOpenChange={(open) => {
              if (!open) events.closePreview()
            }}
          >
            {events.previewContent}
          </TokenPreviewPopover>
        ) : null}
        {placeholder && isEmpty ? (
          <div
            aria-hidden
            className="pointer-events-none absolute left-0.5 top-0.5 select-none text-reading font-normal leading-[1.5] text-muted-foreground"
          >
            {placeholder}
          </div>
        ) : null}
      </div>
    )
  }
)

export { TokenEditor, type CaretContext, type TokenEditorHandle, type TokenEditorProps }
