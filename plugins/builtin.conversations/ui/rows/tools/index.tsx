// 对话行 · 工具调用：读取 / 探索 / 搜索 / 编辑 / 命令 / 浏览器。读取、搜索、探索不下拉，文件名 / 文件夹名就是
// 链接（点了在侧边开）；编辑行的文件名开文件、「+N −M」开改动；命令与带输出的读取是可展开的一行（命令卡片）。
// 这几种也是外部 agent（ACP 的 read / search / edit / execute / fetch 工具调用）最容易复用的行。

import { WrenchIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { FLOW_ROWS, type FlowRowEntry } from "../../modules/conversation-flow/extension-points"

import { ChangeEventLine } from "./change-line"
import { ExploreLine, ReadFilesLine, SearchLine } from "./read-line"
import { BrowserEventLine, ToolResultRow } from "./tool-rows"
import { NS, MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

export const TOOL_FLOW_ROWS: FlowRowEntry[] = [
  {
    id: "explore",
    kinds: ["read"],
    order: 10,
    match: (e) => {
      const label = e.actionLabel?.trim()
      return label === MESSAGES.zh["verb.explore"] || label === MESSAGES.en["verb.explore"]
    },
    render: ({ event }) => <ExploreLine event={event} />,
  },
  {
    id: "read-files",
    kinds: ["read"],
    order: 20,
    match: (e) =>
      !e.shellMeta?.command?.trim() &&
      e.status !== "failed" &&
      Boolean(e.files?.length || e.title?.trim()),
    render: ({ event, onOpenFile }) => <ReadFilesLine event={event} onOpenFile={onOpenFile} />,
  },
  { id: "search", kinds: ["search"], render: ({ event, onOpenFile }) => <SearchLine event={event} onOpenFile={onOpenFile} /> },
  {
    // 命令（与带输出 / 文件的读取）：可展开的一行，展开是命令卡片 / 结果列表。
    id: "tool-result",
    kinds: ["read", "tool"],
    order: 30,
    match: (e) => Boolean(e.files?.length || e.detail?.trim() || e.shellMeta?.command?.trim()),
    render: ({ event, autoOpen, onOpenFile }) => <ToolResultRow event={event} autoOpen={autoOpen} onOpenFile={onOpenFile} />,
  },
  { id: "change", kinds: ["change"], render: ({ event, onOpenFile }) => <ChangeEventLine event={event} onOpenFile={onOpenFile} /> },
  { id: "browser", kinds: ["browser"], render: ({ event, deliverable }) => <BrowserEventLine event={event} deliverable={deliverable} /> },
]

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  for (const row of TOOL_FLOW_ROWS) ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, row)
}
