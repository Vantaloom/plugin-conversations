import * as React from "react"

// ── token 编辑器的鼠标选区（#113） ──
//
// token 是嵌在 contenteditable 里的 `contentEditable=false` 原子 span。它从外壳
// （`main.select-none`）继承到 `user-select: none`——编辑区里的普通文字因为可编辑
// 而照样能选，token 这座「不可编辑岛」却不能：
//   1. 选区跨过它时浏览器不画底色（全选时两边的字有底色，token 一片空白）；
//   2. 在它上面按下，浏览器把光标放到整段开头，接着一拖就走原生拖放——拽出一个
//      `#quote_1` 的拖拽幽灵，像拖超链接，而不是从这里开始拖选。
//
// 这里把编辑器里的鼠标选区接管过来：
//   · 在 token 上按下、或在已有选区里按下 → 不让浏览器动手，落一个折叠光标
//     （token 按点击位置取前/后边界），之后随指针 `setBaseAndExtent` 扩选区；
//     经过 token 时吸附到它的边界（原子，不会选半个）。
//   · 编辑器里的原生拖放一律不发生（dragstart 直接取消）。
//   · token 被选区覆盖时自己画底色（`data-selected`），不依赖浏览器。
// 其余情况（在普通文字上按下、shift 扩选）仍交给浏览器——它们本来就是对的。

const TOKEN_SELECTOR = "[data-token-raw]"

type Boundary = { node: Node; offset: number }

function tokenOf(root: HTMLElement, target: EventTarget | Node | null) {
  if (!(target instanceof Node)) return null
  const element = target instanceof Element ? target : target.parentElement
  const token = element?.closest<HTMLElement>(TOKEN_SELECTOR) ?? null
  return token && root.contains(token) ? token : null
}

/** token 前 / 后的那个边界点（按 x 落在它哪一半）。 */
function tokenBoundary(token: HTMLElement, x: number): Boundary {
  const parent = token.parentNode as Node
  const index = Array.prototype.indexOf.call(parent.childNodes, token) as number
  // 折行的 token 有多个行盒：取指针所在那一行的盒子判前后半。
  const rects = Array.from(token.getClientRects())
  const rect = rects.find((r) => x >= r.left && x <= r.right) ?? token.getBoundingClientRect()
  const after = x > rect.left + rect.width / 2
  return { node: parent, offset: index + (after ? 1 : 0) }
}

/** 视口坐标下对应的文档边界点；落在 token 上时吸附到它的边界。 */
export function boundaryAtPoint(
  root: HTMLElement,
  x: number,
  y: number
): Boundary | null {
  const doc = root.ownerDocument
  const hit = doc.elementFromPoint(x, y)
  const hitToken = tokenOf(root, hit)
  if (hitToken) return tokenBoundary(hitToken, x)

  let node: Node | null = null
  let offset = 0
  const withPosition = doc as Document & {
    caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null
  }
  if (typeof withPosition.caretPositionFromPoint === "function") {
    const position = withPosition.caretPositionFromPoint(x, y)
    if (position) {
      node = position.offsetNode
      offset = position.offset
    }
  } else if (typeof doc.caretRangeFromPoint === "function") {
    const range = doc.caretRangeFromPoint(x, y)
    if (range) {
      node = range.startContainer
      offset = range.startOffset
    }
  }
  if (!node || !root.contains(node)) {
    // 拖出了编辑框：按上下方位夹到首 / 尾（左右越界交给最近的那一行）。
    const rect = root.getBoundingClientRect()
    if (y < rect.top) return { node: root, offset: 0 }
    if (y > rect.bottom) return { node: root, offset: endOffset(root) }
    return null
  }
  const insideToken = tokenOf(root, node)
  if (insideToken) return tokenBoundary(insideToken, x)
  return { node, offset }
}

/** 根节点末尾的边界（守卫 br 之前：选区不该把它也框进来）。 */
function endOffset(root: HTMLElement): number {
  const last = root.lastChild
  return last instanceof HTMLBRElement && last.hasAttribute("data-token-guard")
    ? root.childNodes.length - 1
    : root.childNodes.length
}

function pointInsideSelection(root: HTMLElement, x: number, y: number) {
  const selection = root.ownerDocument.getSelection()
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) return false
  const range = selection.getRangeAt(0)
  if (!root.contains(range.commonAncestorContainer)) return false
  return Array.from(range.getClientRects()).some(
    (r) => x >= r.left && x <= r.right && y >= r.top && y <= r.bottom
  )
}

/** 把选区覆盖到的 token 标成 `data-selected`（样式在 plugins/conversation-flow/styles/rows.css）。 */
export function paintSelectedTokens(root: HTMLElement) {
  const selection = root.ownerDocument.getSelection()
  const range =
    selection && !selection.isCollapsed && selection.rangeCount > 0
      ? selection.getRangeAt(0)
      : null
  for (const token of root.querySelectorAll<HTMLElement>(TOKEN_SELECTOR)) {
    const selected = range ? range.intersectsNode(token) : false
    if (selected) token.dataset.selected = ""
    else delete token.dataset.selected
  }
}

/**
 * 编辑器的鼠标选区接管（见文件头）。返回挂在编辑器根上的两个事件处理，外加一个
 * 「刚才那下是拖选不是点击」的查询——拖选结束时浏览器照样会派一个 click，
 * token 的预览不该被它打开。
 */
export function useTokenMouseSelection(
  rootRef: React.RefObject<HTMLDivElement | null>,
  disabled: boolean
) {
  const draggedRef = React.useRef(false)

  // 选区每变一次重画 token 的底色（键盘扩选、全选、程序化选区都走这里）。
  React.useEffect(() => {
    const root = rootRef.current
    if (!root) return
    const doc = root.ownerDocument
    const repaint = () => paintSelectedTokens(root)
    doc.addEventListener("selectionchange", repaint)
    return () => doc.removeEventListener("selectionchange", repaint)
  }, [rootRef])

  const onMouseDown = React.useCallback(
    (event: React.MouseEvent<HTMLDivElement>) => {
      draggedRef.current = false
      const root = rootRef.current
      if (!root || disabled || event.button !== 0) return
      if (event.shiftKey || event.altKey || event.metaKey || event.ctrlKey) return
      const onToken = tokenOf(root, event.target) !== null
      if (!onToken && !pointInsideSelection(root, event.clientX, event.clientY)) return
      const anchor = boundaryAtPoint(root, event.clientX, event.clientY)
      if (!anchor) return

      // 浏览器不动手：不整体选中 token、不准备拖放。焦点与光标由这里给。
      event.preventDefault()
      root.focus({ preventScroll: true })
      const selection = root.ownerDocument.getSelection()
      if (!selection) return
      selection.setBaseAndExtent(anchor.node, anchor.offset, anchor.node, anchor.offset)

      const startX = event.clientX
      const startY = event.clientY
      const doc = root.ownerDocument
      const onMove = (move: MouseEvent) => {
        if (!draggedRef.current && Math.hypot(move.clientX - startX, move.clientY - startY) < 3) return
        draggedRef.current = true
        const focus = boundaryAtPoint(root, move.clientX, move.clientY)
        if (!focus) return
        selection.setBaseAndExtent(anchor.node, anchor.offset, focus.node, focus.offset)
        // 拖到编辑框上下沿外：跟着滚（编辑框自己有 max-height 滚动）。
        const rect = root.getBoundingClientRect()
        if (move.clientY < rect.top) root.scrollTop -= 12
        else if (move.clientY > rect.bottom) root.scrollTop += 12
      }
      const onUp = () => {
        doc.removeEventListener("mousemove", onMove, true)
        doc.removeEventListener("mouseup", onUp, true)
      }
      doc.addEventListener("mousemove", onMove, true)
      doc.addEventListener("mouseup", onUp, true)
    },
    [rootRef, disabled]
  )

  // 编辑器里不发生原生拖放：选区（或 token）被拽出去、再被丢回来，会绕过
  // 「改 value → 重建 DOM」这条唯一的编辑通路。
  const onDragStart = React.useCallback((event: React.DragEvent) => {
    event.preventDefault()
  }, [])

  /** 刚结束的那下是拖选（不是点击）：读一次即复位。 */
  const consumeDrag = React.useCallback(() => {
    const dragged = draggedRef.current
    draggedRef.current = false
    return dragged
  }, [])

  return { onMouseDown, onDragStart, consumeDrag }
}
