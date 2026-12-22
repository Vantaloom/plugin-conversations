import {
  atomPlainLength,
  collectEditorAtoms,
  serializeEditorDom,
  TOKEN_RAW_ATTR,
} from "./dom-serializer"

/** 光标处的未完成触发上下文（命令菜单编排用）。 */
export type CaretContext = {
  trigger: "/" | "@"
  /** 触发符到光标的文本（不含空白；途中遇空白即无触发）。 */
  query: string
  /** 触发符是否在全文第 0 位（头部专属命令只有此处能成 token）。 */
  atHead: boolean
  /** 触发符之前是否已有非空白内容（含 token）。 */
  hasTextBefore: boolean
  /** 内部扩展：触发符的纯文本偏移（精确匹配自动 token 化用）。 */
  triggerOffset: number
  /** 内部扩展：光标的纯文本偏移。 */
  caretOffset: number
}

/** document order 中 node 之后的第一个节点（跳过其子树，不越出 root）。 */
function nextNodeOutside(node: Node, root: HTMLElement): Node | null {
  let current: Node | null = node
  while (current && current !== root) {
    if (current.nextSibling) return current.nextSibling
    current = current.parentNode
  }
  return null
}

/** DOM 位置（container, offset）→ 纯文本偏移；root 之外返回 null。 */
export function plainOffsetOfPoint(
  root: HTMLElement,
  container: Node | null,
  offset: number
): number | null {
  if (!container || !root.contains(container)) return null

  let textPoint: { node: Text; offset: number } | null = null
  let markerNode: Node | null = null
  let atVeryEnd = false

  if (container.nodeType === Node.TEXT_NODE) {
    textPoint = { node: container as Text, offset }
  } else {
    const el = container as Element
    markerNode = el.childNodes[offset] ?? null
    if (!markerNode) {
      markerNode = nextNodeOutside(el, root)
      if (!markerNode) atVeryEnd = true
    }
  }

  let acc = 0
  for (const atom of collectEditorAtoms(root)) {
    if (textPoint && atom.kind === "text" && atom.node === textPoint.node) {
      return acc + Math.min(Math.max(textPoint.offset, 0), atom.text.length)
    }
    if (
      atom.kind === "token" &&
      ((textPoint && atom.node.contains(textPoint.node)) ||
        (markerNode &&
          markerNode !== atom.node &&
          atom.node.contains(markerNode)))
    ) {
      return acc + atom.raw.length
    }
    if (
      markerNode &&
      (atom.node === markerNode || markerNode.contains(atom.node))
    ) {
      return acc
    }
    acc += atomPlainLength(atom)
  }
  if (textPoint) return null
  if (atVeryEnd || markerNode) return acc
  return acc
}

/** 节点是否在某个 token span 之内（含自身）。 */
export function isInsideTokenSpan(node: Node): boolean {
  const el =
    node.nodeType === Node.ELEMENT_NODE
      ? (node as Element)
      : node.parentElement
  return Boolean(el?.closest(`[${TOKEN_RAW_ATTR}]`))
}

/** 纯文本偏移 → DOM 位置。落在 token 内部时贴到 token 之后。 */
export function pointOfPlainOffset(
  root: HTMLElement,
  target: number
): { node: Node; offset: number } {
  const atoms = collectEditorAtoms(root)
  const clamped = Math.max(0, target)
  let acc = 0
  let guardNode: HTMLElement | null = null

  const pointBefore = (node: Node): { node: Node; offset: number } => {
    const parent = node.parentNode ?? root
    return {
      node: parent,
      offset: Array.prototype.indexOf.call(parent.childNodes, node),
    }
  }
  const pointAfter = (node: Node): { node: Node; offset: number } => {
    const parent = node.parentNode ?? root
    return {
      node: parent,
      offset: Array.prototype.indexOf.call(parent.childNodes, node) + 1,
    }
  }

  for (const atom of atoms) {
    if (atom.kind === "guard") {
      guardNode = atom.node
      continue
    }
    const len = atomPlainLength(atom)
    if (atom.kind === "text") {
      if (clamped <= acc + len) {
        return { node: atom.node, offset: clamped - acc }
      }
    } else if (atom.kind === "token") {
      if (clamped === acc) return pointBefore(atom.node)
      if (clamped < acc + len) return pointAfter(atom.node)
    } else {
      if (clamped === acc) return pointBefore(atom.node)
      if (clamped < acc + len) return pointAfter(atom.node)
    }
    acc += len
  }
  if (guardNode) return pointBefore(guardNode)
  return { node: root, offset: root.childNodes.length }
}

export function isEditorFocused(root: HTMLElement): boolean {
  const active = root.ownerDocument.activeElement
  return active === root || root.contains(active)
}

export function placeCaretInRoot(root: HTMLElement, offset: number): void {
  const point = pointOfPlainOffset(root, offset)
  const doc = root.ownerDocument
  const selection = doc.getSelection()
  if (!selection) return
  const range = doc.createRange()
  range.setStart(point.node, point.offset)
  range.collapse(true)
  selection.removeAllRanges()
  selection.addRange(range)
  const rect = range.getBoundingClientRect()
  const rootRect = root.getBoundingClientRect()
  if (rect.top !== 0 || rect.bottom !== 0) {
    if (rect.bottom > rootRect.bottom) {
      root.scrollTop += rect.bottom - rootRect.bottom
    } else if (rect.top < rootRect.top) {
      root.scrollTop -= rootRect.top - rect.top
    }
  } else if (offset >= serializeEditorDom(root).length) {
    root.scrollTop = root.scrollHeight
  }
}

export function computeEditorCaretContext(root: HTMLElement): CaretContext | null {
  if (!isEditorFocused(root)) return null
  const selection = root.ownerDocument.getSelection()
  if (!selection || selection.rangeCount === 0 || !selection.isCollapsed) {
    return null
  }
  const { focusNode, focusOffset } = selection
  if (!focusNode || !root.contains(focusNode)) return null
  if (focusNode.nodeType !== Node.TEXT_NODE) return null
  if (isInsideTokenSpan(focusNode)) return null
  const textBefore = (focusNode.nodeValue ?? "").slice(0, focusOffset)
  let triggerIndex = -1
  for (let i = textBefore.length - 1; i >= 0; i--) {
    const ch = textBefore[i] ?? ""
    if (/\s/.test(ch)) return null
    if (ch === "/" || ch === "@") {
      triggerIndex = i
      break
    }
  }
  if (triggerIndex < 0) return null
  const trigger =
    textBefore[triggerIndex] === "/" ? ("/" as const) : ("@" as const)
  const query = textBefore.slice(triggerIndex + 1)
  const caretOffset = plainOffsetOfPoint(root, focusNode, focusOffset)
  if (caretOffset == null) return null
  const triggerOffset = caretOffset - query.length - 1
  const before = serializeEditorDom(root).slice(0, Math.max(triggerOffset, 0))
  const prevChar = before.slice(-1)
  if (before.length > 0 && !/\s/.test(prevChar)) return null
  return {
    trigger,
    query,
    atHead: triggerOffset === 0,
    hasTextBefore: /\S/.test(before),
    triggerOffset,
    caretOffset,
  }
}

export function getEditorSelectionPlainRange(
  root: HTMLElement
): { start: number; end: number } | null {
  const selection = root.ownerDocument.getSelection()
  if (!selection || selection.rangeCount === 0) return null
  const range = selection.getRangeAt(0)
  const start = plainOffsetOfPoint(root, range.startContainer, range.startOffset)
  const end = plainOffsetOfPoint(root, range.endContainer, range.endOffset)
  if (start == null || end == null) return null
  return { start: Math.min(start, end), end: Math.max(start, end) }
}

export function getEditorCaretWord(root: HTMLElement): {
  word: string
  startOffset: number
  caretOffset: number
} | null {
  if (!isEditorFocused(root)) return null
  const selection = root.ownerDocument.getSelection()
  if (!selection || selection.rangeCount === 0 || !selection.isCollapsed) {
    return null
  }
  const { focusNode, focusOffset } = selection
  if (!focusNode || !root.contains(focusNode)) return null
  const caretOffset = plainOffsetOfPoint(root, focusNode, focusOffset)
  if (caretOffset == null) return null
  if (focusNode.nodeType !== Node.TEXT_NODE || isInsideTokenSpan(focusNode)) {
    return { word: "", startOffset: caretOffset, caretOffset }
  }
  const textBefore = (focusNode.nodeValue ?? "").slice(0, focusOffset)
  let start = textBefore.length
  while (start > 0 && !/\s/.test(textBefore[start - 1] ?? " ")) start--
  const word = textBefore.slice(start)
  return { word, startOffset: caretOffset - word.length, caretOffset }
}

export function resolveTriggerReplacementRange(
  root: HTMLElement,
  currentPlainLength: number
): { start: number; end: number } {
  const ctx = computeEditorCaretContext(root)
  if (ctx) {
    return { start: ctx.triggerOffset, end: ctx.caretOffset }
  }
  const selection = root.ownerDocument.getSelection()
  const caret =
    selection && selection.rangeCount > 0
      ? plainOffsetOfPoint(root, selection.focusNode, selection.focusOffset)
      : null
  const caretOffset = caret ?? currentPlainLength
  let wordStart = caretOffset
  if (
    selection &&
    selection.focusNode &&
    selection.focusNode.nodeType === Node.TEXT_NODE
  ) {
    const textBefore = (selection.focusNode.nodeValue ?? "").slice(
      0,
      selection.focusOffset
    )
    let s = textBefore.length
    while (s > 0 && !/\s/.test(textBefore[s - 1] ?? " ")) s--
    wordStart = caretOffset - (textBefore.length - s)
  }
  return { start: wordStart, end: caretOffset }
}
