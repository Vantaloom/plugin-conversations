import {
  absorbTokenDelimiters,
  attachTokenIsImage,
  parsePromptSegments,
  PROMPT_TOKEN_CLASS,
  PROMPT_TOKEN_MARK_CLASS,
  PROMPT_TOKEN_NAME_CLASS,
  tokenNeedsLeadingBoundary,
  tokenNeedsTrailingDelimiter,
  tokenSegmentDisplayName,
  tokenSegmentMark,
  tokenSegmentTone,
  type PromptTokenSegment,
} from "../prompt-tokens"

export const TOKEN_RAW_ATTR = "data-token-raw"
export const TOKEN_GUARD_ATTR = "data-token-guard"

export type EditorAtom =
  | { kind: "text"; node: Text; text: string }
  | { kind: "token"; node: HTMLElement; raw: string }
  | { kind: "br"; node: HTMLElement }
  | { kind: "guard"; node: HTMLElement }
  | { kind: "block-start"; node: HTMLElement }

/** 编辑器里能点开预览的 token：图片附件与引用（解析不出内容时点了不弹）。 */
export function tokenSegmentPreviewable(segment: PromptTokenSegment): boolean {
  return (
    (segment.kind === "attach" && attachTokenIsImage(segment.name)) ||
    segment.kind === "quote"
  )
}

/** 单个 token 原文（可能带并进来的空格）解析回 segment。 */
export function segmentOfTokenRaw(raw: string): PromptTokenSegment | null {
  const segments = parsePromptSegments(raw.trim())
  const only = segments.length === 1 ? segments[0] : undefined
  return only && only.type === "token" ? only : null
}

/**
 * 在 [start, end) 处插入 text 时，文法要求补的分隔：紧贴在「后面要分隔」的 token
 * 之后插入非空白开头的文本，前面补一个空格；紧贴在「前面要边界」的 token 之前
 * 插入非空白结尾的文本，后面补一个空格。补的空格会在重建时并进 token。
 */
export function padInsertAroundTokens(
  root: HTMLElement,
  start: number,
  end: number,
  text: string
): { text: string; lead: number } {
  if (!text) return { text, lead: 0 }
  let pos = 0
  let before: string | null = null
  let after: string | null = null
  for (const atom of collectEditorAtoms(root)) {
    const len = atomPlainLength(atom)
    if (atom.kind === "token") {
      if (pos + len === start) before = atom.raw
      if (pos === end) after = atom.raw
    }
    pos += len
  }
  const beforeSegment = before ? segmentOfTokenRaw(before) : null
  const afterSegment = after ? segmentOfTokenRaw(after) : null
  const padBefore =
    beforeSegment !== null &&
    tokenNeedsTrailingDelimiter(beforeSegment) &&
    !/\s$/.test(before ?? "") &&
    !/^\s/.test(text)
  const padAfter =
    afterSegment !== null &&
    tokenNeedsLeadingBoundary(afterSegment) &&
    !/^\s/.test(after ?? "") &&
    !/\s$/.test(text)
  return {
    text: `${padBefore ? " " : ""}${text}${padAfter ? " " : ""}`,
    lead: padBefore ? 1 : 0,
  }
}

export function createTokenSpan(
  doc: Document,
  segment: PromptTokenSegment
): HTMLSpanElement {
  const span = doc.createElement("span")
  span.contentEditable = "false"
  span.setAttribute(TOKEN_RAW_ATTR, segment.raw)
  span.setAttribute("draggable", "false")
  span.className = PROMPT_TOKEN_CLASS
  span.dataset.tone = tokenSegmentTone(segment)
  if (tokenSegmentPreviewable(segment)) span.dataset.interactive = ""
  // 悬停提示不用原生 title（L56）：token-editor.tsx 按 data-token-raw 锚一个 AnchoredHint。
  const mark = doc.createElement("span")
  mark.className = PROMPT_TOKEN_MARK_CLASS
  mark.textContent = tokenSegmentMark(segment)
  const name = doc.createElement("span")
  name.className = PROMPT_TOKEN_NAME_CLASS
  name.textContent = tokenSegmentDisplayName(segment)
  span.append(mark, name)
  return span
}

export function createGuardBr(doc: Document): HTMLBRElement {
  const guard = doc.createElement("br")
  guard.setAttribute(TOKEN_GUARD_ATTR, "")
  return guard
}

export function rebuildEditorDom(root: HTMLElement, value: string): boolean {
  const doc = root.ownerDocument
  const frag = doc.createDocumentFragment()
  let hasTokens = false
  for (const segment of absorbTokenDelimiters(parsePromptSegments(value))) {
    if (segment.type === "text") {
      frag.appendChild(doc.createTextNode(segment.text))
    } else {
      hasTokens = true
      frag.appendChild(createTokenSpan(doc, segment))
    }
  }
  frag.appendChild(createGuardBr(doc))
  root.replaceChildren(frag)
  return hasTokens
}

/**
 * 守卫 br 归一化：保证「唯一守卫且在末尾」。浏览器把内容清空后自留的占位
 * <br> 也在这里收编成守卫（否则会被序列化成一个多余的 "\n"）。
 */
export function ensureGuardBr(root: HTMLElement) {
  const last = root.lastChild
  if (
    root.childNodes.length === 2 &&
    root.firstChild?.nodeType === Node.TEXT_NODE &&
    last instanceof HTMLBRElement &&
    last.hasAttribute(TOKEN_GUARD_ATTR)
  ) {
    return
  }
  const guards = root.querySelectorAll(`br[${TOKEN_GUARD_ATTR}]`)
  guards.forEach((guard) => {
    if (guard !== root.lastChild) guard.remove()
  })
  const curLast = root.lastChild
  if (
    curLast instanceof HTMLBRElement &&
    (curLast as HTMLElement).hasAttribute(TOKEN_GUARD_ATTR)
  ) {
    return
  }
  if (
    root.childNodes.length === 1 &&
    curLast instanceof HTMLBRElement &&
    !curLast.hasAttribute(TOKEN_RAW_ATTR)
  ) {
    curLast.setAttribute(TOKEN_GUARD_ATTR, "")
    return
  }
  root.appendChild(createGuardBr(root.ownerDocument))
}

export function collectEditorAtoms(root: HTMLElement): EditorAtom[] {
  const atoms: EditorAtom[] = []
  let emittedAny = false
  const walk = (node: Node) => {
    if (node.nodeType === Node.TEXT_NODE) {
      emittedAny = true
      atoms.push({ kind: "text", node: node as Text, text: node.nodeValue ?? "" })
      return
    }
    if (node.nodeType !== Node.ELEMENT_NODE) return
    const el = node as HTMLElement
    if (el.hasAttribute(TOKEN_RAW_ATTR)) {
      emittedAny = true
      atoms.push({
        kind: "token",
        node: el,
        raw: el.getAttribute(TOKEN_RAW_ATTR) ?? "",
      })
      return
    }
    if (el.tagName === "BR") {
      if (el.hasAttribute(TOKEN_GUARD_ATTR)) {
        atoms.push({ kind: "guard", node: el })
      } else {
        emittedAny = true
        atoms.push({ kind: "br", node: el })
      }
      return
    }
    const isBlock = el.tagName === "DIV" || el.tagName === "P"
    if (isBlock && emittedAny) {
      atoms.push({ kind: "block-start", node: el })
    }
    for (const child of Array.from(el.childNodes)) walk(child)
  }
  for (const child of Array.from(root.childNodes)) walk(child)
  return atoms
}

export function atomPlainLength(atom: EditorAtom): number {
  switch (atom.kind) {
    case "text":
      return atom.text.length
    case "token":
      return atom.raw.length
    case "br":
    case "block-start":
      return 1
    case "guard":
      return 0
  }
}

export function serializeEditorDom(root: HTMLElement): string {
  const len = root.childNodes.length
  if (len === 1) {
    const only = root.firstChild
    if (only instanceof HTMLBRElement && only.hasAttribute(TOKEN_GUARD_ATTR)) {
      return ""
    }
    if (only?.nodeType === Node.TEXT_NODE) {
      return only.nodeValue ?? ""
    }
  } else if (len === 2) {
    const first = root.firstChild
    const second = root.lastChild
    if (
      first?.nodeType === Node.TEXT_NODE &&
      second instanceof HTMLBRElement &&
      second.hasAttribute(TOKEN_GUARD_ATTR)
    ) {
      return first.nodeValue ?? ""
    }
  }

  let out = ""
  for (const atom of collectEditorAtoms(root)) {
    switch (atom.kind) {
      case "text":
        out += atom.text
        break
      case "token":
        out += atom.raw
        break
      case "br":
      case "block-start":
        out += "\n"
        break
      case "guard":
        break
    }
  }
  return out
}
