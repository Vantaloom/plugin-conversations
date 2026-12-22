// Markdown 块解析（从 markdown.tsx 抽出，纯函数）。
//
// 两处为大段流式文本做的事（#61）：
//   - 解析缓存按**总字符数**设上限。此前只按条数（512），流式展开时每一帧的前缀
//     都是新键，一段 10 万字的回复能在缓存里留下 512 份接近全文的副本。
//   - StreamingMarkdownParser：流式时只重新解析「最后一个稳定点之后」的那一段，
//     之前已经封口的块原样复用（对象引用都不变，渲染层据此跳过它们）。逐帧整段
//     重解析是平方级的——200k 字的思考就是这么把界面卡死的。

import { parseFenceOpener } from "./markdown-fence"

export type AgentMarkdownBlock =
  | {
      kind: "code"
      text: string
      /** 围栏的 info string（```mermaid 的 "mermaid"）。此前整条被丢掉。 */
      lang: string
      /** 收到闭合围栏了吗。流式里没闭合的块一律按原文渲染，别拿半张图去解析。 */
      closed: boolean
      start: number
    }
  | {
      kind: "heading"
      depth: number
      text: string
      start: number
      /** 紧跟在独占一行的 `<proposed_plan>` 后面的标题：前面画计划图标（L57）。 */
      plan?: true
    }
  | { kind: "hr"; start: number }
  | {
      kind: "list"
      ordered: boolean
      /** 有序列表的起始序号（`3.` 开头就从 3 开始数）。 */
      startNumber: number
      /**
       * 逐项平铺，嵌套靠 indent（行首空白宽度，制表符算 4）表达——渲染时按缩进还原成嵌套列表
       * （markdown-widgets.tsx 的 buildListTree）。嵌套的那层可以是另一种列表（无序里套有序）。
       */
      items: Array<{ text: string; start: number; indent: number; ordered: boolean; number: number }>
      start: number
    }
  | {
      kind: "table"
      headers: string[]
      aligns: Array<"left" | "center" | "right" | null>
      rows: string[][]
      start: number
    }
  | { kind: "math"; text: string; start: number }
  | {
      kind: "paragraph"
      /**
       * 逐行保留（不是一整段字符串）：段内软换行要渲染成 <br>，而 fade 偏移是
       * 按每行在原文里的真实位置算的——合并成一段就没法给每行正确的偏移。
       */
      lines: Array<{ text: string; start: number }>
      start: number
    }
  | {
      // 引用块 `> …`（#174）。剥掉每行的 `>` 前缀后，内容**按块递归解析**——引用里
      // 的段落、列表、代码围栏、表格、标题、嵌套引用（`> > …`）与正文一样渲染，
      // 交付物 token 在其中任何一处都能解析。内层块的 start 仍是原文里的真实偏移
      // （逐行映射，不是整体平移：每行剥掉的前缀长度可以不同），流式淡入照常对齐。
      kind: "blockquote"
      blocks: AgentMarkdownBlock[]
      start: number
    }

// 列表行：无序 `-`/`*`/`+`，有序 `1.`/`1)`。**有序列表以前完全不认**，于是
// 模型写的「1. …/2. …」整段落进段落分支、连行都并成一行（用户实锤）。
const MARKDOWN_LIST_LINE = /^\s*(?:[-*+]|(\d{1,9})[.)])\s+/

function isMarkdownListLine(line: string) {
  return MARKDOWN_LIST_LINE.test(line)
}

/** 列表行的标记类型 + 有序列表的序号（用于同一块内的类型切换判定）。 */
function markdownListMarker(
  line: string
): { ordered: boolean; number: number } | null {
  const match = MARKDOWN_LIST_LINE.exec(line)
  if (!match) {
    return null
  }
  const ordered = match[1] !== undefined
  return { ordered, number: ordered ? Number(match[1]) : 0 }
}

/** 行首空白的宽度（制表符算 4）：列表嵌套按它分层。 */
function leadingIndent(line: string): number {
  let width = 0
  for (const ch of /^[ \t]*/.exec(line)?.[0] ?? "") width += ch === "\t" ? 4 : 1
  return width
}

function isMarkdownHeadingLine(line: string) {
  return /^#{1,6}\s+/.test(line.trim())
}

function isMarkdownHorizontalRule(line: string) {
  return /^\s*([-*_])(?:\s*\1){2,}\s*$/.test(line)
}

// 引用块行：可有少量前导空格，随后一个 `>`（#174）。
function isMarkdownBlockquoteLine(line: string) {
  return /^\s{0,3}>/.test(line)
}

// 表格解析(GFM 宽容形态):外侧管道可省、分隔行连字符 1 个即可、认对齐冒号
// (:-- / :-: / --:)、认转义 \|。误报防线 = GFM 同款规则:表头列数必须与分隔行
// 列数相等,普通含 "|" 的散文因此不会被吸成表格。
function isMarkdownTableRow(line: string) {
  return line.includes("|")
}

const TABLE_ESCAPED_PIPE_SENTINEL = "\u0000"

// 把行内 token 里的 `|` 临时换成哨兵，免得被当成单元格分隔符（#174）。覆盖：
//   · `[[artifact:<type> <addr>|<label>]]` 交付物 token（label 用的就是裸 `|`）
//   · `[label](target)` / `![alt](src)` 链接与图片（label 或 target 里可能有 `|`）
// 哨兵与转义管道同一个字符，最后 split 后再统一还原回 `|`。
function protectInlineTokenPipes(line: string): string {
  return line
    .replace(/\[\[[\s\S]*?\]\]/g, (token) =>
      token.replace(/\|/g, TABLE_ESCAPED_PIPE_SENTINEL)
    )
    .replace(/!?\[[^\]]*\]\([^)]*\)/g, (token) =>
      token.replace(/\|/g, TABLE_ESCAPED_PIPE_SENTINEL)
    )
}

function parseMarkdownTableLine(line: string) {
  return protectInlineTokenPipes(line)
    .replace(/\\\|/g, TABLE_ESCAPED_PIPE_SENTINEL)
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split("|")
    .map((cell) =>
      cell.trim().split(TABLE_ESCAPED_PIPE_SENTINEL).join("|")
    )
}

function isMarkdownTableDivider(line: string) {
  if (!line.includes("|")) {
    return false
  }
  const cells = parseMarkdownTableLine(line)
  return cells.length >= 1 && cells.every((cell) => /^:?-+:?$/.test(cell))
}

function parseMarkdownTableAligns(
  line: string
): Array<"left" | "center" | "right" | null> {
  return parseMarkdownTableLine(line).map((cell) => {
    const left = cell.startsWith(":")
    const right = cell.endsWith(":")
    if (left && right) {
      return "center"
    }
    if (right) {
      return "right"
    }
    if (left) {
      return "left"
    }
    return null
  })
}

// 表格触发判定：当前行含管道 + 下一行是分隔行。
//
// **列数一致这条 GFM 规则刻意不执行。** 模型写 `|---|` 当省略写法是高频行为
// （用户实锤：三列表头配一格分隔行），而严格按 GFM 拒绝的结果不是「降级成
// 文本」这么温和——整张表会连同后续所有行被吸进同一个段落，软换行再被并掉，
// 输出是一坨管道糊在一行里，比渲染成表格差得多。
//
// 放宽之后的误报防线仍然足够硬：分隔行要求**每一格**都匹配 `^:?-+:?$`
// （见 isMarkdownTableDivider）。散文里出现「含管道的一行，紧跟着一行的每个
// 管道分格都只有连字符和冒号」实际上不会发生；而水平线 `---` 不含管道，走不到
// 这里。对齐信息按表头列数补齐（缺的记 null=默认左对齐）或截断。
function markdownTableStart(
  line: string,
  nextLine: string
): {
  headers: string[]
  aligns: Array<"left" | "center" | "right" | null>
} | null {
  if (!isMarkdownTableRow(line) || !isMarkdownTableDivider(nextLine)) {
    return null
  }
  const headers = parseMarkdownTableLine(line)
  if (headers.length < 1) {
    return null
  }
  const declared = parseMarkdownTableAligns(nextLine)
  const aligns = headers.map((_, index) => declared[index] ?? null)
  return { headers, aligns }
}

// 块级数学起始判定,与 computeMarkdownBlocks 的派发分支、段落边界检查共用一份
// 定义(两处不一致会造成空段落死循环)。"$$" 前缀行总是交给数学分支处理(单行
// /多行/未闭合三态都在分支内消化);"\[" 只认独占行或整行全包裹形态——
// "\[x\] 后面还有话" 更可能是转义括号散文,交给行内解析。
function markdownMathBlockStart(
  line: string
): "dollar" | "bracket-single" | "bracket-open" | null {
  const trimmed = line.trim()
  if (trimmed.startsWith("$$")) {
    return "dollar"
  }
  if (trimmed === "\\[") {
    return "bracket-open"
  }
  if (/^\\\[[\s\S]+\\\]$/.test(trimmed)) {
    return "bracket-single"
  }
  return null
}

// 非流式文本的解析缓存。条数与总字符数双上限，超了从最老的开始逐出；单条超过
// 总量四分之一的不进缓存（照样解析返回）——一条就挤掉几百条短的不划算。
const MARKDOWN_BLOCK_CACHE_LIMIT = 512
const MARKDOWN_BLOCK_CACHE_MAX_CHARS = 4_000_000
const markdownBlockCache = new Map<string, AgentMarkdownBlock[]>()
let markdownBlockCacheChars = 0

function getMarkdownBlocks(content: string): AgentMarkdownBlock[] {
  const cached = markdownBlockCache.get(content)
  if (cached) {
    // Refresh recency: re-insert so it's treated as most-recently used.
    markdownBlockCache.delete(content)
    markdownBlockCache.set(content, cached)
    return cached
  }

  const blocks = computeMarkdownBlocks(content)
  if (content.length > MARKDOWN_BLOCK_CACHE_MAX_CHARS / 4) {
    return blocks
  }
  markdownBlockCache.set(content, blocks)
  markdownBlockCacheChars += content.length
  while (
    markdownBlockCache.size > MARKDOWN_BLOCK_CACHE_LIMIT ||
    markdownBlockCacheChars > MARKDOWN_BLOCK_CACHE_MAX_CHARS
  ) {
    const oldest = markdownBlockCache.keys().next().value
    if (oldest === undefined) {
      break
    }
    markdownBlockCache.delete(oldest)
    markdownBlockCacheChars -= oldest.length
  }
  return blocks
}

/** 测试用：缓存当前的条数与总字符数。 */
function markdownBlockCacheStats(): { entries: number; chars: number } {
  return { entries: markdownBlockCache.size, chars: markdownBlockCacheChars }
}

// 流式增量解析。每个正在流式的 Markdown 视图持有一个实例：新文本是上一次的
// 延长时，从上一次的稳定点（最后一个顶层空行之后）接着解析，之前的块原样复用；
// 不是延长（被替换 / 回退 / 含 \r）就整篇重来。结果与 computeMarkdownBlocks
// 逐项相同。
class StreamingMarkdownParser {
  private content = ""
  private blocks: AgentMarkdownBlock[] = []
  private stableEnd = 0
  private stableCount = 0

  parse(next: string): AgentMarkdownBlock[] {
    if (next === this.content) {
      return this.blocks
    }
    // 偏移是在去掉 \r\n 之后的文本上算的，含 \r 时切片位置对不上原文：整篇重来。
    const incremental =
      next.length > this.content.length &&
      next.startsWith(this.content) &&
      !next.includes("\r")
    if (!incremental) {
      this.stableEnd = 0
      this.stableCount = 0
    }
    const scan = scanMarkdownBlocks(next.slice(this.stableEnd), this.stableEnd)
    const head = this.blocks.slice(0, this.stableCount)
    this.blocks = this.stableCount > 0 ? head.concat(scan.blocks) : scan.blocks
    if (scan.stableEnd > 0) {
      this.stableEnd += scan.stableEnd
      this.stableCount = head.length + scan.stableCount
    }
    this.content = next
    return this.blocks
  }
}

type MarkdownScan = {
  blocks: AgentMarkdownBlock[]
  /** 最后一个「顶层跳过的空行」之后的偏移（相对本次输入）；0 = 没有这样的点。 */
  stableEnd: number
  /** stableEnd 之前已经封口的块数。 */
  stableCount: number
}

function computeMarkdownBlocks(content: string): AgentMarkdownBlock[] {
  return scanMarkdownBlocks(content, 0).blocks
}

/** Codex 计划模式包住计划的标签（独占一行时才算）。 */
const PLAN_OPEN = "<proposed_plan>"
const PLAN_CLOSE = "</proposed_plan>"

// base 是这段文字在整篇里的起始偏移：所有 start 都加上它，增量解析拼回去的块
// 与整篇解析逐项相同。
function scanMarkdownBlocks(content: string, base: number): MarkdownScan {
  const lines = content.replace(/\r\n/g, "\n").split("\n")
  const lineStarts: number[] = []
  let cursor = base
  for (const line of lines) {
    lineStarts.push(cursor)
    cursor += line.length + 1
  }
  return scanMarkdownLines(lines, lineStarts, base)
}

// 按行扫块。lineStarts[i] 是第 i 行在整篇原文里的偏移——引用块剥掉 `>` 之后
// 递归调用它时，每行的偏移各自保留（剥掉的前缀长度逐行不同，不能整体平移）。
function scanMarkdownLines(
  lines: string[],
  lineStarts: number[],
  base: number
): MarkdownScan {
  let stableEnd = 0
  let stableCount = 0
  const blocks: AgentMarkdownBlock[] = []
  let index = 0
  // 刚读到独占一行的 `<proposed_plan>`：记下当时已有几个块，下一个块若是标题就带上计划标记（L57）。
  let planAt: number | null = null

  while (index < lines.length) {
    const line = lines[index] ?? ""
    const trimmed = line.trim()
    const start = lineStarts[index] ?? 0
    if (planAt !== null && blocks.length > planAt) planAt = null

    if (trimmed === PLAN_OPEN || trimmed === PLAN_CLOSE) {
      // Codex 计划模式把计划包在这对标签里：标签行本身不显示、不占高度。
      planAt = trimmed === PLAN_OPEN ? blocks.length : null
      index += 1
      continue
    }

    if (!trimmed) {
      // 顶层跳过的空行：之前的块全部封口（段落 / 列表 / 表格都在空行处断，
      // 围栏与数学块会把空行吞进去、走不到这里），之后从下一行无状态地接着解析。
      // 最后一行不算：它可能还没写完。开头标签后面还没出块时也不算：增量解析从这里接着解析会丢掉「紧跟标签」这件事。
      if (index < lines.length - 1 && planAt === null) {
        stableEnd = (lineStarts[index + 1] ?? base) - base
        stableCount = blocks.length
      }
      index += 1
      continue
    }

    if (trimmed.startsWith("```")) {
      // info string 的解析收在 markdown-fence.ts 一处：正常形态（```mermaid、
      // ```ts title=x）只取首词当语言；上游在拼接处丢了换行时（"```textfix: …"、
      // 整块黏成一行的 "```text 内容```"）把黏在围栏行上的正文还原出来——内容绝
      // 不能因为少一个换行就在界面上消失。
      const opener = parseFenceOpener(line) ?? {
        lang: "",
        gluedFirstLine: null,
        closedInline: false,
      }
      const lang = opener.lang
      const codeLines: string[] = []
      if (opener.gluedFirstLine !== null) {
        codeLines.push(opener.gluedFirstLine)
      }
      index += 1
      if (opener.closedInline) {
        // 闭合围栏就在这一行上，别再往下吞后面的内容。
        blocks.push({
          kind: "code",
          text: codeLines.join("\n"),
          lang,
          closed: true,
          start,
        })
        continue
      }
      while (
        index < lines.length &&
        !(lines[index] ?? "").trim().startsWith("```")
      ) {
        codeLines.push(lines[index] ?? "")
        index += 1
      }
      const closed = index < lines.length
      if (closed) {
        index += 1
      }
      blocks.push({
        kind: "code",
        text: codeLines.join("\n"),
        lang,
        closed,
        start,
      })
      continue
    }

    // 块级数学:$$..$$(单行/多行)与 \[..\](独占行/整行包裹)。未闭合(流式
    // 中)不产 math 块——把余下行整体作为段落原文渲染,闭合定界符到达后整段
    // 重解析即 snap 成公式(与代码块的"未闭合消费到尾"同一哲学,但公式半成品
    // 每个 delta 重排版会剧烈抖动,故未闭合期保持纯文本)。
    const mathStart = markdownMathBlockStart(line)
    if (mathStart) {
      if (mathStart === "bracket-single") {
        blocks.push({ kind: "math", text: trimmed.slice(2, -2).trim(), start })
        index += 1
        continue
      }
      if (mathStart === "dollar") {
        const single = /^\$\$([\s\S]+)\$\$$/.exec(trimmed)
        if (single && (single[1] ?? "").trim()) {
          blocks.push({
            kind: "math",
            text: (single[1] ?? "").trim(),
            start,
          })
          index += 1
          continue
        }
      }
      const closeMark = mathStart === "dollar" ? "$$" : "\\]"
      const mathLines: string[] = []
      const firstRest = trimmed.slice(2).trim()
      if (firstRest && firstRest !== closeMark) {
        mathLines.push(firstRest)
      }
      let scan = index + 1
      let closed = firstRest === closeMark
      while (!closed && scan < lines.length) {
        const candidate = (lines[scan] ?? "").trim()
        if (candidate === closeMark) {
          closed = true
          scan += 1
          break
        }
        if (candidate.endsWith(closeMark)) {
          const head = candidate.slice(0, -closeMark.length).trim()
          if (head) {
            mathLines.push(head)
          }
          closed = true
          scan += 1
          break
        }
        mathLines.push(lines[scan] ?? "")
        scan += 1
      }
      const tex = mathLines.join("\n").trim()
      if (closed && tex) {
        blocks.push({ kind: "math", text: tex, start })
        index = scan
        continue
      }
      if (closed) {
        // 空公式($$ 紧跟 $$)——丢弃定界符即可。
        index = scan
        continue
      }
      blocks.push({
        kind: "paragraph",
        lines: lines.slice(index).map((text, offset) => ({
          text,
          start: lineStarts[index + offset] ?? 0,
        })),
        start,
      })
      index = lines.length
      continue
    }

    if (isMarkdownHorizontalRule(line)) {
      blocks.push({ kind: "hr", start })
      index += 1
      continue
    }

    if (isMarkdownHeadingLine(line)) {
      const match = /^(#{1,6})\s+(.+)$/.exec(trimmed)
      const headingMarks = match?.[1] ?? "##"
      blocks.push({
        kind: "heading",
        depth: headingMarks.length,
        text: match?.[2] ?? trimmed,
        start,
        ...(planAt === blocks.length ? { plan: true as const } : {}),
      })
      index += 1
      continue
    }

    const tableStart =
      index + 1 < lines.length
        ? markdownTableStart(line, lines[index + 1] ?? "")
        : null
    if (tableStart) {
      const rows: string[][] = []
      index += 2
      while (index < lines.length && isMarkdownTableRow(lines[index] ?? "")) {
        rows.push(parseMarkdownTableLine(lines[index] ?? ""))
        index += 1
      }
      blocks.push({
        kind: "table",
        headers: tableStart.headers,
        aligns: tableStart.aligns,
        rows,
        start,
      })
      continue
    }

    const listMarker = markdownListMarker(line)
    if (listMarker) {
      const baseIndent = leadingIndent(line)
      const items: Array<{ text: string; start: number; indent: number; ordered: boolean; number: number }> = []
      // 同一层（缩进不比第一项深）里标记类型切换（`1.` 之后紧跟 `-`）要断块，否则后半段会被按前半段
      // 的类型渲染；缩进更深的是嵌套列表（可以是另一种），照收。
      while (index < lines.length) {
        const raw = lines[index] ?? ""
        const marker = markdownListMarker(raw)
        if (!marker) {
          break
        }
        const indent = leadingIndent(raw)
        if (indent <= baseIndent && marker.ordered !== listMarker.ordered) {
          break
        }
        items.push({
          text: raw.replace(MARKDOWN_LIST_LINE, ""),
          start: lineStarts[index] ?? 0,
          indent,
          ordered: marker.ordered,
          number: marker.number,
        })
        index += 1
      }
      blocks.push({
        kind: "list",
        ordered: listMarker.ordered,
        startNumber: listMarker.ordered ? listMarker.number : 1,
        items,
        start,
      })
      continue
    }

    // 引用块 `> …`（#174）：连续的 `>` 行合成一个 blockquote，每行剥掉一层前缀
    // 后按块递归解析（嵌套引用就是再剥一层）。只剩 `>` 的空引用行剥完是空行 ⇒
    // 内层分段，与正文的空行同义。
    if (isMarkdownBlockquoteLine(line)) {
      const innerLines: string[] = []
      const innerStarts: number[] = []
      while (index < lines.length && isMarkdownBlockquoteLine(lines[index] ?? "")) {
        const raw = lines[index] ?? ""
        const stripped = raw.replace(/^\s*>\s?/, "")
        innerLines.push(stripped)
        innerStarts.push((lineStarts[index] ?? 0) + (raw.length - stripped.length))
        index += 1
      }
      blocks.push({
        kind: "blockquote",
        blocks: scanMarkdownLines(innerLines, innerStarts, innerStarts[0] ?? start)
          .blocks,
        start,
      })
      continue
    }

    const paragraphLines: Array<{ text: string; start: number }> = []
    while (index < lines.length) {
      const paragraphLine = lines[index] ?? ""
      const nextLine = lines[index + 1] ?? ""
      if (
        !paragraphLine.trim() ||
        paragraphLine.trim() === PLAN_OPEN ||
        paragraphLine.trim() === PLAN_CLOSE ||
        paragraphLine.trim().startsWith("```") ||
        markdownMathBlockStart(paragraphLine) !== null ||
        isMarkdownHorizontalRule(paragraphLine) ||
        isMarkdownHeadingLine(paragraphLine) ||
        isMarkdownListLine(paragraphLine) ||
        isMarkdownBlockquoteLine(paragraphLine) ||
        markdownTableStart(paragraphLine, nextLine) !== null
      ) {
        break
      }
      paragraphLines.push({
        text: paragraphLine,
        start: lineStarts[index] ?? 0,
      })
      index += 1
    }
    blocks.push({ kind: "paragraph", lines: paragraphLines, start })
  }

  return { blocks, stableEnd, stableCount }
}


// ── 列表的嵌套（markdown-widgets.tsx 按它画、row-layout 按它算高）───────────────────────

type ListBlock = Extract<AgentMarkdownBlock, { kind: "list" }>
type ListItem = ListBlock["items"][number]
interface ListTree {
  ordered: boolean
  startNumber: number
  items: Array<{ item: ListItem; children: ListTree[] }>
}

/** 平铺的列表项按缩进还原成树：比上一层深的挂到上一项下面，回到哪一层就接着哪一层。 */
function buildListTree(block: ListBlock): ListTree {
  const root: ListTree = { ordered: block.ordered, startNumber: block.startNumber, items: [] }
  const stack: Array<{ indent: number; list: ListTree }> = [{ indent: block.items[0]?.indent ?? 0, list: root }]
  for (const item of block.items) {
    while (stack.length > 1 && item.indent < stack[stack.length - 1]!.indent) stack.pop()
    let top = stack[stack.length - 1]!
    const parent = top.list.items[top.list.items.length - 1]
    if (item.indent > top.indent && parent) {
      const child: ListTree = { ordered: item.ordered, startNumber: item.ordered ? item.number : 1, items: [] }
      parent.children.push(child)
      stack.push({ indent: item.indent, list: child })
      top = stack[stack.length - 1]!
    }
    top.list.items.push({ item, children: [] })
  }
  return root
}

/** 任务项的开头 `[ ]` / `[x]`。 */
const LIST_TASK = /^\[([ xX])\]\s+/

export {
  buildListTree,
  computeMarkdownBlocks,
  getMarkdownBlocks,
  LIST_TASK,
  markdownBlockCacheStats,
  StreamingMarkdownParser,
  type ListBlock,
  type ListTree,
}
