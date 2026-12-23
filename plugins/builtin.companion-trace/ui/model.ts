// 轨迹的数据：会话事件 → 按轮分组的一行行调用；搜索框的筛选语法；时间的写法。纯函数，不碰界面。

import { type AgentConversationFlowEvent, callsAwaitingApproval, foldPlans, hasApprovalLine } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { pickTraceKind, type TraceKindEntry } from "./modules/companion-trace/extension-points"
import { flattenRoundGroups } from "./round-groups"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export type TraceStatus = "running" | "failed" | "done"

export interface TraceRow {
  id: string
  event: AgentConversationFlowEvent
  entry: TraceKindEntry
  status: TraceStatus
  text: string
  /** 下面还有一行「审批」（对话流的 approval-line.ts）。 */
  approval: boolean
  /** 在等用户批准，还没开始跑。 */
  awaitingApproval: boolean
}

export interface TraceGroup {
  id: string
  /** 这一轮的开头：用户消息，或叫醒它的来信。对话最前面没有开头的那几条没有。 */
  head?: TraceRow
  rows: TraceRow[]
}

const RUNNING_PHASES = new Set(["preparing", "queued", "approving", "executing"])

export function traceStatus(event: AgentConversationFlowEvent): TraceStatus {
  if (
    event.status === "running" ||
    event.isStreaming ||
    (event.toolPhase !== undefined && RUNNING_PHASES.has(event.toolPhase))
  ) {
    return "running"
  }
  if (
    event.kind === "error" ||
    event.status === "failed" ||
    event.toolPhase === "failed" ||
    (typeof event.shellMeta?.exitCode === "number" && event.shellMeta.exitCode !== 0)
  ) {
    return "failed"
  }
  return "done"
}

/** 开启新一轮的事件：用户消息、叫醒它的来信。 */
function isRoundHead(event: AgentConversationFlowEvent): boolean {
  return event.kind === "user" || (event.kind === "system-note" && Boolean(event.wakeAnchor))
}

/** 事件 → 按轮分组。挑不到条目、条目说不进轨迹、或者没有字可显示的事件不出行（轮的开头除外）。 */
export function buildTraceGroups(
  events: readonly AgentConversationFlowEvent[],
  entries: readonly TraceKindEntry[]
): TraceGroup[] {
  const groups: TraceGroup[] = []
  const flat = foldPlans(flattenRoundGroups(events))
  const awaiting = callsAwaitingApproval(flat)
  for (const event of flat) {
    const entry = pickTraceKind(entries, event)
    if (!entry || entry.hidden) continue
    const status = traceStatus(event)
    const awaitingApproval = awaiting.has(event.id)
    const row: TraceRow = {
      id: event.id,
      event,
      entry,
      status,
      text: entry.text(event),
      approval: awaitingApproval || hasApprovalLine(event, status === "running"),
      awaitingApproval,
    }
    if (isRoundHead(event)) {
      groups.push({ id: event.id, head: row, rows: [] })
      continue
    }
    if (!row.text) continue
    if (groups.length === 0) groups.push({ id: "start", rows: [] })
    groups[groups.length - 1]!.rows.push(row)
  }
  return groups
}

/* -------------------------------------------------------------------------- */
/* 筛选：`type:shell, -status:failed  grep`                                       */
/* -------------------------------------------------------------------------- */

export interface TraceFilter {
  text: string[]
  notText: string[]
  types: Set<string>
  notTypes: Set<string>
  statuses: Set<TraceStatus>
  notStatuses: Set<TraceStatus>
}

const STATUS_WORDS: Record<string, TraceStatus> = {
  running: "running",
  run: "running",
  运行中: "running",
  进行中: "running",
  failed: "failed",
  fail: "failed",
  error: "failed",
  失败: "failed",
  出错: "failed",
  done: "done",
  ok: "done",
  success: "done",
  完成: "done",
  成功: "done",
}

export function parseTraceFilter(query: string): TraceFilter {
  const filter: TraceFilter = {
    text: [],
    notText: [],
    types: new Set(),
    notTypes: new Set(),
    statuses: new Set(),
    notStatuses: new Set(),
  }
  for (const raw of query.split(/[\s,，、]+/)) {
    if (!raw) continue
    const negative = raw.startsWith("-") && raw.length > 1
    const token = negative ? raw.slice(1) : raw
    const field = /^(type|类型|status|状态):(.*)$/i.exec(token)
    if (!field) {
      ;(negative ? filter.notText : filter.text).push(token.toLowerCase())
      continue
    }
    const isType = /^(type|类型)$/i.test(field[1]!)
    for (const value of field[2]!.split("|")) {
      const v = value.trim().toLowerCase()
      if (!v) continue
      if (isType) {
        ;(negative ? filter.notTypes : filter.types).add(v)
      } else {
        const status = STATUS_WORDS[v]
        if (status) (negative ? filter.notStatuses : filter.statuses).add(status)
      }
    }
  }
  return filter
}

export function isEmptyFilter(filter: TraceFilter): boolean {
  return (
    filter.text.length === 0 &&
    filter.notText.length === 0 &&
    filter.types.size === 0 &&
    filter.notTypes.size === 0 &&
    filter.statuses.size === 0 &&
    filter.notStatuses.size === 0
  )
}

export function matchTraceRow(row: TraceRow, filter: TraceFilter): boolean {
  const type = row.entry.type.toLowerCase()
  if (filter.types.size > 0 && !filter.types.has(type)) return false
  if (filter.notTypes.has(type)) return false
  if (filter.statuses.size > 0 && !filter.statuses.has(row.status)) return false
  if (filter.notStatuses.has(row.status)) return false
  if (filter.text.length === 0 && filter.notText.length === 0) return true
  const hay = `${row.text}\n${row.entry.searchText?.(row.event) ?? ""}`.toLowerCase()
  return filter.text.every((word) => hay.includes(word)) && !filter.notText.some((word) => hay.includes(word))
}

/** 筛过的分组：一轮里有调用对得上就留着这一轮（开头作上下文）；只写了字的筛选也认对得上的开头。 */
export function filterTraceGroups(groups: readonly TraceGroup[], filter: TraceFilter): TraceGroup[] {
  if (isEmptyFilter(filter)) return groups as TraceGroup[]
  const textOnly =
    filter.types.size === 0 &&
    filter.notTypes.size === 0 &&
    filter.statuses.size === 0 &&
    filter.notStatuses.size === 0
  const out: TraceGroup[] = []
  for (const group of groups) {
    const rows = group.rows.filter((row) => matchTraceRow(row, filter))
    const headHit = Boolean(group.head) && textOnly && matchTraceRow(group.head!, filter)
    if (rows.length > 0 || headHit) out.push({ ...group, rows })
  }
  return out
}

/* -------------------------------------------------------------------------- */
/* 时间                                                                          */
/* -------------------------------------------------------------------------- */

/** 行尾的相对时间：刚刚 / 5分钟 / 2小时 / 7天 / 3个月。 */
export function relativeTime(ms: number, now: number): string {
  const diff = Math.max(0, now - ms)
  const minutes = Math.floor(diff / 60_000)
  if (minutes < 1) return t(NS, "time.justNow")
  if (minutes < 60) return t(NS, "time.minutes", { n: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return t(NS, "time.hours", { n: hours })
  const days = Math.floor(hours / 24)
  if (days < 30) return t(NS, "time.days", { n: days })
  return t(NS, "time.months", { n: Math.floor(days / 30) })
}

const pad = (n: number) => String(n).padStart(2, "0")

/** 详情标题上的时刻：HH:mm:ss（不是今天的带上月日）。 */
export function clockTime(ms: number, now: number): string {
  const date = new Date(ms)
  const time = `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
  const today = new Date(now)
  return date.toDateString() === today.toDateString()
    ? time
    : t(NS, "time.monthDay", { month: date.getMonth() + 1, day: date.getDate(), time })
}

export function fullTime(ms: number): string {
  const date = new Date(ms)
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

export { formatDuration } from "../../builtin.conversations/ui/modules/conversation-flow/api"

/** 一段多行文字的第一行（行里显示用），去掉 Markdown 的行首记号。 */
export function firstLine(text: string | undefined): string {
  if (!text) return ""
  for (const line of text.split("\n")) {
    const cleaned = line
      .replace(/^\s*(#{1,6}\s+|[-*+]\s+|>\s+|\d+\.\s+)/, "")
      .replace(/[*_`]+/g, "")
      .trim()
    if (cleaned && !/^```/.test(line.trim())) return cleaned
  }
  return ""
}

/* -------------------------------------------------------------------------- */
/* 筛选菜单 ↔ 搜索框：菜单里的勾选状态全从搜索框的 type: / status: 记号读出来，改勾选就改写这些记号         */
/* （搜索框里的文字原样留着）。                                                     */
/* -------------------------------------------------------------------------- */

export type TraceFilterField = "type" | "status"

const FIELD_TOKEN: Record<TraceFilterField, RegExp> = {
  type: /^-?(type|类型):/i,
  status: /^-?(status|状态):/i,
}

/** 某一栏里哪些值是勾着的（没写记号 = 全勾）。 */
export function filterSelection(filter: TraceFilter, field: TraceFilterField, all: readonly string[]): Set<string> {
  const positive: Set<string> = field === "type" ? filter.types : filter.statuses
  const negative: Set<string> = field === "type" ? filter.notTypes : filter.notStatuses
  return new Set(all.filter((value) => (positive.size === 0 || positive.has(value)) && !negative.has(value)))
}

/** 把某一栏的勾选写回搜索框：全勾 = 不写；勾掉的少就写 `-type:x`，勾着的少就写 `type:a|b`。 */
export function withFieldSelection(
  query: string,
  field: TraceFilterField,
  selected: ReadonlySet<string>,
  all: readonly string[]
): string {
  const tokens = query.split(/[\s,，、]+/).filter((token) => token && !FIELD_TOKEN[field].test(token))
  const chosen = all.filter((value) => selected.has(value))
  const dropped = all.filter((value) => !selected.has(value))
  if (dropped.length > 0) {
    if (chosen.length > 0 && chosen.length < dropped.length) tokens.push(`${field}:${chosen.join("|")}`)
    else for (const value of dropped) tokens.push(`-${field}:${value}`)
  }
  return tokens.join(" ") + (tokens.length > 0 ? " " : "")
}

/* -------------------------------------------------------------------------- */
/* 任务进度                                                                      */
/* -------------------------------------------------------------------------- */

export interface TraceTask {
  id: string
  title: string
  status: string
  detail?: string
}

/** 一次计划调用（或发布的计划）→ 任务清单的一行行。 */
export function planTasks(event: AgentConversationFlowEvent): TraceTask[] {
  return (event.planSteps ?? []).map((step, index) => ({ id: String(index + 1), title: step.text, status: step.status }))
}

/** 对话里最新的一份任务清单（task 事件是整份快照；没有就看计划步骤）。 */
export function latestTasks(events: readonly AgentConversationFlowEvent[]): TraceTask[] | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i]!
    if (event.kind === "task" && event.tasks?.length) return event.tasks
    if (event.kind === "plan" && event.planSteps?.length) return planTasks(event)
  }
  return undefined
}

/* -------------------------------------------------------------------------- */
/* 调查模式                                                                      */
/* -------------------------------------------------------------------------- */

/** 精确到毫秒的时刻：HH:mm:ss.SSS。 */
export function preciseTime(ms: number): string {
  const date = new Date(ms)
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${String(date.getMilliseconds()).padStart(3, "0")}`
}

/** 是 JSON 就排版成缩进两格的样子，不是就原样。 */
export function prettyJson(text: string): string {
  const trimmed = text.trim()
  if (!/^[[{]/.test(trimmed)) return text
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return text
  }
}

export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(2)} MB`
}
