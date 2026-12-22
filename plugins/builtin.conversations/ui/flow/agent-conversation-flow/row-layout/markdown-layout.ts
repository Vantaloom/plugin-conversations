// 回复正文（AgentMarkdown）有多高：按 markdown.tsx 的块（段落 / 标题 / 列表 / 引用 / 代码块 / 表格 / 分割线）与
// markdown.css 的尺寸排一遍竖向布局——每段字折几行交给量尺（浏览器里是 pretext），块与块之间按 CSS 的外边距折叠规则
// 合并，一行字多高看 line-metrics.ts（页面里实测）。常量都抄自 styles/markdown.css，改了那边要改这里（stress.mjs 的
// heights 一项逐行比对算出的与量出的）。
//
// 算不准的：挂上去才知道多高的东西（图片、视频、公式、Mermaid 图）给一个猜测值；宽到要挤的表格（列宽按 CSS 自动表格
// 布局分，里面的行内代码会折行）按近似算。这两种把结果标成不精确。

import { buildListTree, type AgentMarkdownBlock, LIST_TASK, type ListTree } from "../markdown-blocks"
import { fileRefDisplay, fileRefLinkLabel, parseFileRefTarget } from "../file-refs"
import { artifactIdOf, deliverableFilename, type InlineToken, linkRendering, parseInlineMarkdown } from "../inline-tokens"
import { parseSessionLink, type SessionLink, sessionLinkText } from "../session-links"
import type { LineMetrics } from "./line-metrics"
import type { FontSpec, InlineRun, TextMeasurer } from "./types"

/** 竖向排版里的一块：上外边距、自身高度（边框盒）、下外边距。 */
export interface VBox {
  mt: number
  h: number
  mb: number
}

/** 一串相邻的块：相邻外边距取大的（都是正值）；返回的盒子保留首块的上边距、末块的下边距，留给外层接着折叠。 */
export function stackBoxes(boxes: readonly VBox[]): VBox {
  if (boxes.length === 0) return { mt: 0, h: 0, mb: 0 }
  let h = 0
  for (let i = 0; i < boxes.length; i++) {
    h += boxes[i]!.h
    if (i > 0) h += Math.max(boxes[i - 1]!.mb, boxes[i]!.mt)
  }
  return { mt: boxes[0]!.mt, h, mb: boxes[boxes.length - 1]!.mb }
}

/** 没有内边距 / 边框的容器：首末子块的外边距穿过容器边缘，和容器自己的合并。 */
export function collapseInto(inner: VBox, mt: number, mb: number): VBox {
  if (inner.h === 0 && inner.mt === 0 && inner.mb === 0) {
    // 空容器：上下外边距彼此折叠。
    return { mt: Math.max(mt, mb), h: 0, mb: 0 }
  }
  return { mt: Math.max(mt, inner.mt), h: inner.h, mb: Math.max(mb, inner.mb) }
}

// ── markdown.css 的尺寸 ────────────────────────────────────────────────────────

const BODY: FontSpec = { size: 14, weight: 400 }
const P_MB = 8
const HEADINGS: ReadonlyArray<{ size: number; mt: number; mb: number }> = [
  { size: 24, mt: 20, mb: 8 },
  { size: 20, mt: 18, mb: 8 },
  { size: 18, mt: 16, mb: 8 },
  { size: 16, mt: 16, mb: 8 },
  { size: 14, mt: 12, mb: 6 },
  { size: 13, mt: 12, mb: 6 },
]
/** 计划标题前的图标占几个字宽（`.vtl-agent-plan-mark`：1em 宽 + 0.3em 右边距，L57）。 */
const PLAN_MARK_EM = 1.3
/** `.vtl-agent-markdown > :first-child:is(h1…h6)` */
const FIRST_HEADING_MT = 4
/** `.vtl-agent-markdown` 自己的下外边距。 */
const MD_MB = 6
const HR: VBox = { mt: 16, h: 1, mb: 16 }
/** 引用：左竖条 3 + 左内边距 14。 */
const QUOTE_INDENT = 17
const QUOTE_MB = 8
const NESTED_QUOTE_MT = 8
const LIST_INDENT = 28
const LIST_GAP = 6
const LIST_MB = 8
const NESTED_LIST_MT = 6
/** 任务框 15 + 右边距 8。 */
const TASK_BOX = 23
const CODE_FONT: FontSpec = { size: 12, weight: 400, mono: true }
const CODE_LINE = 18
const CODE_PAD_Y = 14
const CODE_PAD_X = 20
const CARD_BORDER = 1
const CARD_MB = 8
const TABLE_FONT: FontSpec = { size: 13, weight: 400 }
const TABLE_LINE = 20
const TABLE_CELL_PAD_X = 14
const TABLE_CELL_PAD_Y = 7
const TABLE_SCROLL_PAD_X = 8
const TABLE_SCROLL_PAD_Y = 6
/** 全局细滚动条（tokens.css 的 ::-webkit-scrollbar）：横向滚动条占这么高。 */
const SCROLLBAR = 5
/** 行内代码：字号 0.9em，左右内边距各 0.4em（按代码自己的字号）。 */
const INLINE_CODE_SCALE = 0.9
const INLINE_CODE_PAD = 0.4
/** 交付物 / 文件引用 / 产物 token（.vtl-prompt-token）：左右外边距各 0.16em；前面的彩色文件图标 0.92em + 右边距 0.14em。 */
const CHIP_MARGIN_EM = 0.16
const TOKEN_ICON_EM = 0.92 + 0.14

// 挂上去才知道多高的东西：给一个猜测（标成不精确）。
const IMAGE_GUESS = 16 + 200
const MERMAID_GUESS = 320
const MATH_GUESS = 48

/**
 * 回复里的视频（L70）：占位卡与点了之后的播放框是同一个框（styles/markdown.css 的 .vtl-agent-deliverable-video-poster /
 * -frame）——宽 min(行宽, 32rem)、16:9（边框盒）、上下外边距各 8。仍标成不精确（落在段落里时前后的空行盒、表格里的对齐
 * 挂上去再量），但不再按图片猜 216。
 */
const VIDEO_MAX_WIDTH = 512
const VIDEO_MARGIN_Y = 16
export function inlineVideoHeight(width: number): number {
  return VIDEO_MARGIN_Y + Math.round((Math.max(0, Math.min(width, VIDEO_MAX_WIDTH)) * 9) / 16)
}
/** 表格里：12rem 宽（192）、16:9、上下外边距各 4。 */
export const TABLE_VIDEO_HEIGHT = 8 + Math.round((192 * 9) / 16)

/** 一次算高要带着的东西。exact 在遇到算不准的内容时被置成 false。 */
interface Env {
  measurer: TextMeasurer
  metrics: LineMetrics
  hasDeliverable: boolean
  /** 会话链接 token 上的字（宿主的 AgentSessionLinks.label）；没有 = 会话链接按普通链接画。 */
  sessionLabel?: SessionLinkLabeler
  exact: boolean
}

/** 会话链接 token 上的字从哪来（L55）：宿主给会话当前标题（带轮次的接上「第 N 轮」），不在会话记录里给 null。 */
export type SessionLinkLabeler = (link: SessionLink) => string | null

// ── 行内 ───────────────────────────────────────────────────────────────────────

/** 一段行内内容切成的几截：一串字（量尺折行），或者把段落切开的一块（块级图片 / 视频，高度由用的地方按宽算）。 */
type InlinePiece = { runs: InlineRun[]; code: boolean } | { media: "image" | "video" }

/** 行内 token → 量尺要的一串 run；块级的图片 / 视频把段落切开（单独一块）。 */
function inlinePieces(text: string, font: FontSpec, env: Env): InlinePiece[] {
  const pieces: InlinePiece[] = [{ runs: [], code: false }]
  const current = () => pieces[pieces.length - 1] as { runs: InlineRun[]; code: boolean }
  const blockMedia = (media: "image" | "video") => {
    env.exact = false
    pieces.push({ media }, { runs: [], code: false })
  }
  const blockImage = () => blockMedia("image")
  // 外边距与图标只在 token 的头尾各算一次（行内元素折行时续行不带，和行内代码一样拆成三截）：首字带左外边距 + 图标，
  // 尾字带右外边距。
  const chip = (label: string, at: FontSpec) => {
    const chars = Array.from(label)
    const lead = (CHIP_MARGIN_EM + TOKEN_ICON_EM) * at.size
    const trail = CHIP_MARGIN_EM * at.size
    if (chars.length <= 1) {
      current().runs.push({ text: label, font: at, extraWidth: lead + trail })
      return
    }
    current().runs.push({ text: chars[0]!, font: at, extraWidth: lead })
    if (chars.length > 2) current().runs.push({ text: chars.slice(1, -1).join(""), font: at })
    current().runs.push({ text: chars[chars.length - 1]!, font: at, extraWidth: trail })
  }
  const walk = (list: readonly InlineToken[], at: FontSpec) => {
    for (const token of list) {
      switch (token.kind) {
        case "text":
          current().runs.push({ text: token.text, font: at })
          break
        case "strong":
          walk(token.children, { ...at, weight: 700 })
          break
        case "em":
          walk(token.children, { ...at, italic: true })
          break
        case "strong-em":
          walk(token.children, { ...at, weight: 700, italic: true })
          break
        case "del":
          walk(token.children, at)
          break
        case "code": {
          const size = at.size * INLINE_CODE_SCALE
          const font: FontSpec = { ...at, mono: true, size, italic: false }
          const pad = INLINE_CODE_PAD * size
          current().code = true
          // 内边距只在代码的头尾各算一次（CSS 默认 box-decoration-break: slice）：代码折到下一行时，续行不再带左右
          // 内边距。pretext 给带 extraWidth 的一截在它跨到的每一行都算一遍，所以拆成三截——首字带左边距、尾字带右边距、
          // 中间不带；同一段落里的几截照样连着断行（拆开不会多出断点）。
          // 文件路径只显示文件名（带行号）：deliverable-media.tsx 的 CodeFileRef 同一个 fileRefDisplay。
          const chars = Array.from(token.fileRef ? fileRefDisplay(token.fileRef) : (token.machinePath ?? token.content))
          // 整段是文件路径的代码前面有一枚彩色文件图标（字号跟着代码：0.92em + 右边距 0.14em）。
          const icon = token.fileRef ? TOKEN_ICON_EM * size : 0
          if (chars.length === 1) {
            current().runs.push({ text: chars[0]!, font, extraWidth: 2 * pad + icon })
          } else {
            current().runs.push({ text: chars[0]!, font, extraWidth: pad + icon })
            if (chars.length > 2) current().runs.push({ text: chars.slice(1, -1).join(""), font })
            current().runs.push({ text: chars[chars.length - 1]!, font, extraWidth: pad })
          }
          break
        }
        case "autolink":
          current().runs.push({ text: token.url, font: at })
          break
        case "file":
          chip(fileRefDisplay(token.ref), at)
          break
        case "link": {
          const rendering = linkRendering(token.target, env.hasDeliverable, Boolean(env.sessionLabel))
          if (rendering === "session") {
            // 会话 token（session-link-token.tsx）：智能体图标盒和文件图标一样宽，字与渲染同一个 sessionLinkText。
            const link = parseSessionLink(token.target)!
            chip(sessionLinkText(env.sessionLabel!(link), token.label, link), at)
          } else if (rendering === "image") blockImage()
          else if (rendering === "file") {
            const ref = parseFileRefTarget(token.target, "link")
            chip(ref ? fileRefLinkLabel(token.label, ref) : token.label.trim() || deliverableFilename(token.target), at)
          }
          else current().runs.push({ text: token.label || token.target, font: at })
          break
        }
        case "image":
          blockImage()
          break
        case "artifact":
          // 会话产物（artifact://<id>）一律是 token，画面在这一轮下面的产物卡片里。
          if (artifactIdOf(token.target)) chip(token.label.trim() || artifactIdOf(token.target)!, at)
          else if (token.type === "image" || token.type === "video") blockMedia(token.type)
          else chip(token.label.trim() || (token.type === "service" ? serviceDisplay(token.target) : deliverableFilename(token.target)), at)
          break
        case "math":
          // KaTeX 画出来多宽多高要等它渲染：按 TeX 原文的宽度猜。
          env.exact = false
          current().runs.push({ text: token.tex, font: { ...at, italic: true } })
          break
      }
    }
  }
  walk(parseInlineMarkdown(text, env.hasDeliverable), font)
  return pieces
}

function serviceDisplay(target: string): string {
  try {
    const url = new URL(target)
    return url.host + (url.pathname !== "/" ? url.pathname : "")
  } catch {
    return target
  }
}

/**
 * 一段行内内容（没有硬换行）的高度：折行数 × 行高；中间夹着的块级图片单独算。
 * `minLines`：没有字时也占的行数（段落里 <br> 隔开的空行、空的列表项）。`lead`：行首的固定宽度盒子（任务框）。
 */
function inlineHeight(text: string, font: FontSpec, lineHeight: number, width: number, env: Env, minLines = 0, lead?: number): number {
  let height = 0
  let lines = 0
  inlinePieces(text, font, env).forEach((piece, index) => {
    if ("media" in piece) height += piece.media === "video" ? inlineVideoHeight(width) : IMAGE_GUESS
    else lines += env.measurer.lineCount(index === 0 && lead ? [{ box: lead }, ...piece.runs] : piece.runs, width)
  })
  return height + Math.max(lines, minLines) * lineHeight
}

// ── 代码块 ─────────────────────────────────────────────────────────────────────

function codeBlockBox(code: string, width: number, env: Env): VBox {
  // 结尾的换行不多出一行（和 <pre> 一样）；制表符按 tab-size 4 摊开。不换行，最长的一行比框宽就出横向滚动条。
  const body = code.endsWith("\n") ? code.slice(0, -1) : code
  const lines = code === "" ? 0 : body.split("\n").length
  const inner = width - 2 * CARD_BORDER - 2 * CODE_PAD_X
  const natural = lines === 0 ? 0 : env.measurer.naturalWidth([{ text: body.replace(/\t/g, "    "), font: CODE_FONT }], true)
  const scrollbar = natural > inner + 0.5 ? SCROLLBAR : 0
  return { mt: 0, h: 2 * CARD_BORDER + 2 * CODE_PAD_Y + lines * CODE_LINE + scrollbar, mb: CARD_MB }
}

// ── 表格 ───────────────────────────────────────────────────────────────────────

/**
 * 表格（markdown-widgets.tsx 的 MarkdownTable）：单元格不换行（white-space: nowrap），但里面的行内代码是 pre-wrap +
 * 可在任意处断开——表格宽于容器时，自动表格布局先把列压到「最小内容宽度」（代码可以一个字一个字地断），代码折行、
 * 这一行变高；压到最小还放不下才横向滚动。列宽照 CSS 自动表格布局分：先给每列最小宽度，剩下的按「最大 − 最小」的
 * 比例分。都放得下（最常见）时每行就是一行字，精确；要挤的时候近似（字与代码交界处能不能断按「能」算），标成不精确。
 */
function tableBox(block: Extract<AgentMarkdownBlock, { kind: "table" }>, width: number, env: Env): VBox {
  const columns = block.headers.length
  const rows = [block.headers, ...block.rows]
  const cells = rows.map((row) =>
    Array.from({ length: columns }, (_, column) => {
      const text = row[column] ?? ""
      if (!text) return { runs: [] as InlineRun[], code: false, max: 0, min: 0, blocks: 0 }
      let runs: InlineRun[] = []
      let code = false
      let blocks = 0
      for (const piece of inlinePieces(text, TABLE_FONT, env)) {
        if ("media" in piece) blocks += piece.media === "video" ? TABLE_VIDEO_HEIGHT : IMAGE_GUESS
        else {
          runs = runs.concat(piece.runs)
          code ||= piece.code
        }
      }
      const max = env.measurer.naturalWidth(runs)
      // 默认（不换行）的表格里格子整段不断，代码也不断（styles/markdown.css 的 .vtl-md-table code）：
      // 最小内容宽度就是自然宽度，放不下时整张表横着滚，行高不变。
      const wrapRuns: InlineRun[] = runs.map((run) => ("text" in run ? { ...run, atomic: true } : run))
      return { runs: wrapRuns, code, max, min: max, blocks }
    })
  )
  if (cells.some((row) => row.some((cell) => cell.blocks > 0))) env.exact = false
  const pad = 2 * TABLE_CELL_PAD_X
  const colMax = Array.from({ length: columns }, (_, column) => Math.max(0, ...cells.map((row) => row[column]!.max)) + pad)
  const colMin = Array.from({ length: columns }, (_, column) => Math.max(0, ...cells.map((row) => row[column]!.min)) + pad)
  const sumMax = colMax.reduce((a, b) => a + b, 0)
  const sumMin = colMin.reduce((a, b) => a + b, 0)
  const available = width - 2 * CARD_BORDER - 2 * TABLE_SCROLL_PAD_X
  let colWidth: number[] | null = null
  let scrollbar = 0
  if (sumMax > available + 0.5) {
    env.exact = false
    if (sumMin >= available) {
      colWidth = colMin
      scrollbar = sumMin > available + 0.5 ? SCROLLBAR : 0
    } else {
      const spare = available - sumMin
      const spread = sumMax - sumMin
      colWidth = colMin.map((min, column) => min + (spread > 0 ? (spare * (colMax[column]! - min)) / spread : 0))
    }
  }
  const { tableRow, tableCodeExtra } = env.metrics
  let height = 0
  for (const row of cells) {
    let rowHeight = tableRow + (row.some((cell) => cell.code) ? tableCodeExtra : 0)
    if (colWidth) {
      row.forEach((cell, column) => {
        if (!cell.code) return
        const lines = env.measurer.lineCount(cell.runs, Math.max(1, colWidth![column]! - pad))
        rowHeight = Math.max(rowHeight, 2 * TABLE_CELL_PAD_Y + lines * (TABLE_LINE + tableCodeExtra))
      })
    }
    height += rowHeight + Math.max(0, ...row.map((cell) => cell.blocks))
  }
  return { mt: 0, h: 2 * CARD_BORDER + 2 * TABLE_SCROLL_PAD_Y + height + scrollbar, mb: CARD_MB }
}

// ── 列表 ───────────────────────────────────────────────────────────────────────

function listHeight(tree: ListTree, width: number, env: Env): number {
  const inner = width - LIST_INDENT
  let height = 0
  tree.items.forEach(({ item, children }, index) => {
    const task = LIST_TASK.exec(item.text)
    const text = task ? item.text.slice(task[0].length) : item.text
    // 空的一项也有一行（圆点 / 序号要占一行）；只有子列表时圆点挂在子列表第一行上。任务框是行首的一个盒子。
    let itemHeight = inlineHeight(text, BODY, env.metrics.body, inner, env, task || children.length === 0 ? 1 : 0, task ? TASK_BOX : undefined)
    for (const child of children) itemHeight += NESTED_LIST_MT + listHeight(child, inner, env)
    height += itemHeight + (index > 0 ? LIST_GAP : 0)
  })
  return height
}

// ── 块 ─────────────────────────────────────────────────────────────────────────

function blockBoxes(blocks: readonly AgentMarkdownBlock[], width: number, env: Env, where: "top" | "nested-quote"): VBox[] {
  return blocks.map((block, index): VBox => {
    switch (block.kind) {
      case "paragraph": {
        let h = 0
        for (const line of block.lines) h += inlineHeight(line.text.trim(), BODY, env.metrics.body, width, env, 1)
        return { mt: 0, h, mb: P_MB }
      }
      case "heading": {
        const level = Math.min(6, Math.max(1, block.depth)) - 1
        const spec = HEADINGS[level]!
        const lead = block.plan ? spec.size * PLAN_MARK_EM : undefined
        const h = inlineHeight(block.text, { size: spec.size, weight: 700 }, env.metrics.heading[level]!, width, env, 0, lead)
        return { mt: where === "top" && index === 0 ? FIRST_HEADING_MT : spec.mt, h, mb: spec.mb }
      }
      case "hr":
        return HR
      case "list":
        return { mt: 0, h: listHeight(buildListTree(block), width, env), mb: LIST_MB }
      case "code":
        if (block.lang === "mermaid" && block.closed) {
          env.exact = false
          return { mt: 0, h: MERMAID_GUESS, mb: CARD_MB }
        }
        return codeBlockBox(block.text, width, env)
      case "table":
        return tableBox(block, width, env)
      case "math":
        env.exact = false
        return { mt: 0, h: MATH_GUESS, mb: CARD_MB }
      case "blockquote": {
        const inner = blockBoxes(block.blocks, width - QUOTE_INDENT, env, "nested-quote")
        // `> :last-child { margin-bottom: 0 }`；引用没有上内边距，首块的上边距穿出去。
        if (inner.length > 0) inner[inner.length - 1] = { ...inner[inner.length - 1]!, mb: 0 }
        const stacked = stackBoxes(inner)
        const mt = where === "nested-quote" ? NESTED_QUOTE_MT : 0
        return { mt: Math.max(mt, stacked.mt), h: stacked.h, mb: Math.max(QUOTE_MB, stacked.mb) }
      }
    }
  })
}

export interface MarkdownLayoutOptions {
  measurer: TextMeasurer
  metrics: LineMetrics
  /** 有交付物上下文（文件链接画成 chip）。 */
  hasDeliverable: boolean
  /** 会话链接 token 上的字（有 = 会话链接画成 token，L55）。 */
  sessionLabel?: SessionLinkLabeler
  /** `.vtl-agent-markdown` 的上外边距（回复带消息头时是 4，否则 6）。 */
  containerMt: number
}

/** 每一块各自的竖向盒子（压测探针逐块比对用）。 */
export function markdownBlockBoxes(blocks: readonly AgentMarkdownBlock[], width: number, options: MarkdownLayoutOptions): Array<VBox & { kind: string }> {
  const env: Env = { measurer: options.measurer, metrics: options.metrics, hasDeliverable: options.hasDeliverable, sessionLabel: options.sessionLabel, exact: true }
  return blockBoxes(blocks, width, env, "top").map((box, i) => ({ kind: blocks[i]!.kind, ...box }))
}

/** 列表项逐项的行数（压测探针排查用；顺序 = DOM 里 li 的先序）。 */
export function debugListItems(blocks: readonly AgentMarkdownBlock[], width: number, options: MarkdownLayoutOptions): Array<{ text: string; lines: number; width: number }> {
  const env: Env = { measurer: options.measurer, metrics: options.metrics, hasDeliverable: options.hasDeliverable, sessionLabel: options.sessionLabel, exact: true }
  const out: Array<{ text: string; lines: number; width: number }> = []
  const walkTree = (tree: ListTree, w: number) => {
    const inner = w - LIST_INDENT
    for (const { item, children } of tree.items) {
      const task = LIST_TASK.exec(item.text)
      const text = task ? item.text.slice(task[0].length) : item.text
      const h = inlineHeight(text, BODY, 1, inner, env, task || children.length === 0 ? 1 : 0, task ? TASK_BOX : undefined)
      out.push({ text: item.text, lines: h, width: inner })
      for (const child of children) walkTree(child, inner)
    }
  }
  const walkBlocks = (list: readonly AgentMarkdownBlock[], w: number) => {
    for (const block of list) {
      if (block.kind === "list") walkTree(buildListTree(block), w)
      else if (block.kind === "blockquote") walkBlocks(block.blocks, w - QUOTE_INDENT)
    }
  }
  walkBlocks(blocks, width)
  return out
}

/** 一段 AgentMarkdown 的竖向盒子（含 `.vtl-agent-markdown` 自己的外边距与首末块穿出来的外边距）。 */
export function markdownBox(blocks: readonly AgentMarkdownBlock[], width: number, options: MarkdownLayoutOptions): VBox & { exact: boolean } {
  const env: Env = { measurer: options.measurer, metrics: options.metrics, hasDeliverable: options.hasDeliverable, sessionLabel: options.sessionLabel, exact: true }
  const stacked = stackBoxes(blockBoxes(blocks, width, env, "top"))
  return { ...collapseInto(stacked, options.containerMt, MD_MB), exact: env.exact }
}
