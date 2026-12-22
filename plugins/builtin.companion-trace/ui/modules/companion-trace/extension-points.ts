// 右侧卡片「轨迹」（builtin.companion-trace）对插件开放的扩展点。
//
// 轨迹是当前对话的每一次工具调用（外加回复、来信、错误），一行一次、事无巨细。**每一种调用长什么样都是
// 贡献列表 TRACE_KINDS 里的一条**：图标、这一行显示的字、筛选用的类型名、详情区画什么。内置的那些由轨迹插件
// 自己登记（builtin-kinds.tsx）；以后经 ACP 接进来的外部 agent（Claude Code、Codex、Gemini CLI…）插件
// 登记自己的工具，长得就和内置的一样，不用改轨迹本身。挑哪一条的规则和对话流的 FLOW_ROWS 一样。
//
// id 一律从这里引用——拼错的 id 不会报编译错误，只会让那个扩展静默失效。

import type * as React from "react"

import type { AgentConversationFlowEvent } from "../../../../builtin.conversations/ui/modules/conversation-flow/api"

/** 缝：轨迹面板整块。 */
export const TRACE_PANEL_SEAM = "companion.panel.trace"

/** 贡献列表：一种调用在轨迹里的样子。 */
export const TRACE_KINDS = "companion.trace.kinds"

/** kinds 里写它 = 认任何事件 kind（再用 match 细分），排在认具体 kind 的条目后面。 */
export const TRACE_KIND_ANY = "*"

export const TRACE_SLOTS = {
  /** 搜索框右边的按钮（筛选、跟随最新之后）。context: TraceToolbarContext。 */
  toolbar: "companion.trace.toolbar",
  /** 工具详情最下面（详情之后、同一块滚动里），比如这条调用的审批记录（L75）。context: TraceDetailProps。 */
  detailFooter: "companion.trace.detailFooter",
} as const

export interface TraceToolbarContext {
  conversationId: string
}

export interface TraceDetailProps {
  event: AgentConversationFlowEvent
  /** 这条调用所在的会话（「在侧边打开」这类动作要发给它的标签页组）。 */
  conversationId: string
}

export interface TraceKindEntry {
  /** 同 id 后登记的取代先登记的（插件只换掉内置的某一种）。 */
  id: string
  /** 同一个 kind 有几条时按它排（小的先试）。 */
  order?: number
  /** 认哪些事件 kind；TRACE_KIND_ANY = 都认。 */
  kinds: readonly string[]
  /** 同 kind 里再细分（比如 tool 里有没有 shellMeta）。 */
  match?: (event: AgentConversationFlowEvent) => boolean
  /** 不进轨迹（思考、合成的组…）。 */
  hidden?: boolean
  /** 筛选用的类型名：搜索框里写 `type:<它>`，筛选菜单里一项一个。 */
  type: string
  /** 这个类型的叫法（筛选菜单）。 */
  typeLabel: string
  /** 筛选菜单里这一类没有调用时也列出来（主要的几类工具）；不写就只在有调用时列。 */
  filterCore?: boolean
  /** 筛选菜单里的先后（小的在前；不写排在最后，按登记先后）。 */
  filterOrder?: number
  /** 详情区标题：「执行了命令」「读取了文件」… */
  verb: string
  icon: React.ComponentType<{ className?: string }>
  /** 列表里这一行的字（也是文字筛选的对象）。 */
  text: (event: AgentConversationFlowEvent) => string
  /** 这一行用等宽字（命令、路径）。 */
  mono?: boolean
  /** 详情区的内容；不写就画标题与原始详情。 */
  detail?: (props: TraceDetailProps) => React.ReactNode
  /** 详情标题行右边的按钮（「在标签页里打开」这类）。 */
  actions?: (props: TraceDetailProps) => React.ReactNode
  /** 文字筛选另外还查哪些字（命令输出、文件路径…）。 */
  searchText?: (event: AgentConversationFlowEvent) => string
}

/** 给一个事件挑一条：先找 kinds 里有它的（按 order，match 通过的第一个），再找 TRACE_KIND_ANY 的。 */
export function pickTraceKind(
  entries: readonly TraceKindEntry[],
  event: AgentConversationFlowEvent
): TraceKindEntry | undefined {
  const sorted = [...entries].sort((a, b) => (a.order ?? 100) - (b.order ?? 100))
  const hit = (entry: TraceKindEntry) => !entry.match || entry.match(event)
  return (
    sorted.find((entry) => entry.kinds.includes(event.kind) && hit(entry)) ??
    sorted.find((entry) => entry.kinds.includes(TRACE_KIND_ANY) && hit(entry))
  )
}

/* -------------------------------------------------------------------------- */
/* 事件：从别处打开轨迹并选中某一条                                                  */
/* -------------------------------------------------------------------------- */

export const TRACE_EVENTS = {
  /** 打开右侧「轨迹」卡片，选中这个会话里的这一条事件（对话流里计划调用那一行点了就发这个）。 */
  reveal: "companion-trace/reveal",
} as const

declare module "cordis" {
  interface Events {
    "companion-trace/reveal"(conversationId: string, eventId: string): void
  }
}
