import * as React from "react"
import { ArrowDownIcon, ArrowUpIcon, CheckIcon, CopyIcon, TextIcon, WrapTextIcon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { SelectionContextItems } from "@vantaloom/plugin-sdk/shared/context-menu-host"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

import { useHighlightedCode } from "./code-highlight"
import {
  type AgentMarkdownBlock,
  buildListTree,
  type ListBlock,
  LIST_TASK,
  type ListTree,
} from "./markdown-blocks"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// 回复正文里的三种块（2026-12-01 照用户给的 Markdown 语法总览长图做）：
//   - 列表：按缩进还原成嵌套列表；`[ ]` / `[x]` 开头的项画成任务框；
//   - 代码块：带细边框的圆角卡片，按语言着色；右上角两个按钮常驻——切换是否自动换行、复制；
//   - 表格：同样的卡片；点任何一个表头在「不排序 → 正序 → 倒序」之间切；悬停的那一行轻微高亮；
//     鼠标在表上时右上角浮出两个按钮——切换是否自动换行、复制（复制的是 Markdown 原样的表）。
// 行内内容（加粗、链接、行内代码…）由调用方渲染好传进来（renderInline），这里不依赖 markdown.tsx。

type RenderInline = (text: string, start: number) => React.ReactNode

function useCopied(): [boolean, (text: string) => void] {
  const _t = useT(NS)
  const [copied, setCopied] = React.useState(false)
  const timerRef = React.useRef<number | null>(null)
  React.useEffect(
    () => () => {
      if (timerRef.current) window.clearTimeout(timerRef.current)
    },
    []
  )
  const copy = React.useCallback((text: string) => {
    void copyTextToClipboard(text).then((ok) => {
      if (!ok) {
        toast.error(_t("copy.failed"))
        return
      }
      setCopied(true)
      if (timerRef.current) window.clearTimeout(timerRef.current)
      timerRef.current = window.setTimeout(() => setCopied(false), 1500)
    })
  }, [])
  return [copied, copy]
}

function BlockActions({
  className,
  wrap,
  onToggleWrap,
  copied,
  onCopy,
}: {
  className: string
  wrap: boolean
  onToggleWrap: () => void
  copied: boolean
  onCopy: () => void
}) {
  const _t = useT(NS)
  return (
    <div className={cn("vtl-md-actions", className)}>
      <Hint label={wrap ? _t("code.noWrap") : _t("code.wrap")} side="top">
        <button
          type="button"
          aria-pressed={wrap}
          aria-label={wrap ? _t("code.noWrap") : _t("code.wrap")}
          onClick={onToggleWrap}
        >
          {/* 图标跟着当前状态：换行 = 带箭头的换行图标；不换行 = 三条横线、没有箭头。 */}
          {wrap ? <WrapTextIcon /> : <TextIcon />}
        </button>
      </Hint>
      <Hint label={copied ? _t("copy.copied") : _t("copy.copy")} side="top">
        <button type="button" aria-label={copied ? _t("copy.copied") : _t("copy.copy")} onClick={onCopy}>
          {copied ? <CheckIcon className="vtl-pop-in" /> : <CopyIcon />}
        </button>
      </Hint>
    </div>
  )
}

/* ------------------------------------------------------------------ 代码块 */

export function MarkdownCodeBlock({ code, lang }: { code: string; lang: string }) {
  const _t = useT(NS)
  const [wrap, setWrap] = React.useState(false)
  const [copied, copy] = useCopied()
  const highlighted = useHighlightedCode(code, lang)
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div className="vtl-md-code" data-wrap={wrap ? "" : undefined} data-lang={lang || undefined}>
          <BlockActions
            className="vtl-md-code-actions"
            wrap={wrap}
            onToggleWrap={() => setWrap((value) => !value)}
            copied={copied}
            onCopy={() => copy(code)}
          />
          <pre>
            <code>{highlighted}</code>
          </pre>
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.code" }} className="min-w-44">
        <SelectionContextItems />
        <ContextMenuItem onSelect={() => copy(code)}>
          <CopyIcon />
          {_t("copy.code")}</ContextMenuItem>
        <ContextMenuItem onSelect={() => setWrap((value) => !value)}>
          {wrap ? <TextIcon /> : <WrapTextIcon />}
          {wrap ? _t("code.noWrap") : _t("code.wrap")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}

/* ------------------------------------------------------------------ 表格 */

type TableBlock = Extract<AgentMarkdownBlock, { kind: "table" }>
type SortState = { column: number; direction: "asc" | "desc" } | null

const collator = new Intl.Collator("zh-CN", { numeric: true, sensitivity: "base" })

/** 排序看的是单元格的字面内容：去掉行内标记（`**`、反引号、链接括号…）再比，数字按数值比。 */
function sortKey(cell: string): string {
  return cell
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[*_~`]/g, "")
    .trim()
}

function tableMarkdown(block: TableBlock): string {
  const row = (cells: string[]) => `| ${cells.map((cell) => cell.replace(/\|/g, "\\|")).join(" | ")} |`
  const rule = block.aligns.map((align) =>
    align === "center" ? ":---:" : align === "right" ? "---:" : align === "left" ? ":---" : "---"
  )
  return [row(block.headers), `| ${rule.join(" | ")} |`, ...block.rows.map((cells) => row(block.headers.map((_, i) => cells[i] ?? "")))].join("\n")
}

export function MarkdownTable({
  block,
  renderInline,
}: {
  block: TableBlock
  renderInline: RenderInline
}) {
  const _t = useT(NS)
  const [wrap, setWrap] = React.useState(false)
  const [sort, setSort] = React.useState<SortState>(null)
  const [copied, copy] = useCopied()

  const rows = React.useMemo(() => {
    const indexed = block.rows.map((cells, index) => ({ cells, index }))
    if (!sort) return indexed
    const sign = sort.direction === "asc" ? 1 : -1
    return [...indexed].sort(
      (a, b) =>
        sign * collator.compare(sortKey(a.cells[sort.column] ?? ""), sortKey(b.cells[sort.column] ?? "")) ||
        a.index - b.index
    )
  }, [block.rows, sort])

  // 不排序 → 正序 → 倒序 → 不排序；换了一列就从正序开始。
  const cycleSort = (column: number) =>
    setSort((current) =>
      !current || current.column !== column
        ? { column, direction: "asc" }
        : current.direction === "asc"
          ? { column, direction: "desc" }
          : null
    )

  const cellStyle = (column: number): React.CSSProperties | undefined => {
    const align = block.aligns[column]
    return align ? { textAlign: align } : undefined
  }

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div className="vtl-md-table" data-wrap={wrap ? "" : undefined}>
      <BlockActions
        className="vtl-md-table-actions"
        wrap={wrap}
        onToggleWrap={() => setWrap((value) => !value)}
        copied={copied}
        onCopy={() => copy(tableMarkdown(block))}
      />
      <div className="vtl-md-table-scroll">
        <table>
          <thead>
            <tr>
              {block.headers.map((header, column) => {
                const active = sort?.column === column ? sort.direction : undefined
                return (
                  <Hint key={`${header}-${column}`} label={_t("table.toggleSort")} side="top">
                    <th
                      style={cellStyle(column)}
                      aria-sort={active === "asc" ? "ascending" : active === "desc" ? "descending" : "none"}
                      data-sorted={active}
                      tabIndex={0}
                      onClick={() => cycleSort(column)}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault()
                          cycleSort(column)
                        }
                      }}
                    >
                      {renderInline(header, block.start)}
                      {active === "asc" ? (
                        <ArrowUpIcon className="vtl-md-sort" aria-hidden />
                      ) : active === "desc" ? (
                        <ArrowDownIcon className="vtl-md-sort" aria-hidden />
                      ) : null}
                    </th>
                  </Hint>
                )
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map(({ cells, index }) => (
              <tr key={`row-${index}`}>
                {block.headers.map((_, column) => (
                  <td key={`cell-${index}-${column}`} style={cellStyle(column)}>
                    {renderInline(cells[column] ?? "", block.start)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
      </ContextMenuTrigger>
      <ContextMenuContent menuTarget={{ kind: "conversations.table" }} className="min-w-44">
        <SelectionContextItems />
        <ContextMenuItem onSelect={() => copy(tableMarkdown(block))}>
          <CopyIcon />
          {_t("copy.table")}</ContextMenuItem>
        <ContextMenuItem onSelect={() => setWrap((value) => !value)}>
          {wrap ? <TextIcon /> : <WrapTextIcon />}
          {wrap ? _t("code.noWrap") : _t("code.wrap")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}

/* ------------------------------------------------------------------ 列表 */

function ListView({ tree, renderInline }: { tree: ListTree; renderInline: RenderInline }) {
  const items = tree.items.map(({ item, children }, index) => {
    const task = LIST_TASK.exec(item.text)
    const text = task ? item.text.slice(task[0].length) : item.text
    const checked = task ? task[1] !== " " : false
    return (
      <li key={`${item.start}-${index}`} data-task={task ? "" : undefined}>
        {task ? (
          <span className="vtl-md-task" data-checked={checked ? "" : undefined} role="checkbox" aria-checked={checked} aria-readonly>
            {checked ? <CheckIcon aria-hidden /> : null}
          </span>
        ) : null}
        {renderInline(text, item.start + (item.text.length - text.length))}
        {children.map((child, childIndex) => (
          <ListView key={`child-${childIndex}`} tree={child} renderInline={renderInline} />
        ))}
      </li>
    )
  })
  return tree.ordered ? <ol start={tree.startNumber}>{items}</ol> : <ul>{items}</ul>
}

export function MarkdownList({ block, renderInline }: { block: ListBlock; renderInline: RenderInline }) {
  const tree = React.useMemo(() => buildListTree(block), [block])
  return <ListView tree={tree} renderInline={renderInline} />
}
