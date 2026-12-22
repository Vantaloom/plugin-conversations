// 一轮里各块的先后（扩展点 FLOW_ROUND_LAYOUTS）。显示管线的最后一步：行都折叠好、产物也插好之后，把每一轮拆成
// 状态 / 过程 / 回复 / 产物几块，依次交给登记了排版的插件，再拼回一列行。没有插件登记时整步跳过，原样返回。
//
// 「状态」（工作中 12s / 工作了 2m）平时就画在过程组的标题上，不单独占行。它被挪走了才变成单独一行，过程组的标题
// 改写成别的说法（event.statusDetached，见 rows/groups.tsx）；原地没动就还是画在标题上。

import { isRoundCutEvent } from "./helpers/round-folding"
import type { AgentConversationFlowEvent } from "./types"
import type { FlowRoundBlock, FlowRoundLayoutEntry } from "../../modules/conversation-flow/extension-points"

interface CachedRound {
  rows: readonly AgentConversationFlowEvent[]
  layouts: readonly FlowRoundLayoutEntry[]
  out: readonly AgentConversationFlowEvent[]
}

/** 按轮记着上次的结果：这一轮的行没变就给回同一批对象（行高缓存与 memo 都按对象身份认）。 */
export type RoundLayoutCache = Map<string, CachedRound>

const PART_OF: Partial<Record<AgentConversationFlowEvent["kind"], FlowRoundBlock["part"]>> = {
  roundgroup: "process",
  assistant: "reply",
  done: "reply",
  artifacts: "artifacts",
}

function sameItems<T>(a: readonly T[], b: readonly T[]): boolean {
  return a.length === b.length && a.every((item, index) => item === b[index])
}

function statusOf(
  roundId: string,
  lead: AgentConversationFlowEvent | undefined,
  rows: readonly AgentConversationFlowEvent[],
  live: boolean
): AgentConversationFlowEvent | undefined {
  const process = rows.find((row) => row.kind === "roundgroup")
  if (!live && !process) return undefined
  return {
    id: `roundstatus-${roundId}`,
    rowKey: `roundstatus-${roundId}`,
    kind: "roundstatus",
    title: process?.title ?? "",
    durationMs: process?.durationMs,
    liveRound: live || undefined,
    liveActivity: process?.liveActivity,
    liveStartedAt: process?.liveStartedAt ?? (live ? lead?.createdAt : undefined),
  }
}

function checked(blocks: unknown): readonly FlowRoundBlock[] {
  if (!Array.isArray(blocks)) throw new Error("arrange() must return an array of blocks")
  const ids = new Set<string>()
  for (const block of blocks as FlowRoundBlock[]) {
    const id = block?.event?.id
    if (!id || !block.event.kind) throw new Error("arrange() returned a block without an event")
    if (ids.has(id)) throw new Error(`arrange() returned the block ${id} twice`)
    ids.add(id)
  }
  return blocks as FlowRoundBlock[]
}

function layoutRound(
  roundId: string,
  lead: AgentConversationFlowEvent | undefined,
  rows: readonly AgentConversationFlowEvent[],
  layouts: readonly FlowRoundLayoutEntry[],
  onError: (layoutId: string, err: unknown) => void
): AgentConversationFlowEvent[] {
  const live = rows.some((row) => row.liveRound)
  const status = statusOf(roundId, lead, rows, live)
  let blocks: readonly FlowRoundBlock[] = rows.map((event) => ({ part: PART_OF[event.kind] ?? "event", event }))
  let after: FlowRoundBlock | undefined
  if (status) {
    const at = Math.max(0, blocks.findIndex((block) => block.part === "process"))
    after = blocks[at]
    blocks = [...blocks.slice(0, at), { part: "status", event: status }, ...blocks.slice(at)]
  }
  for (const layout of layouts) {
    try {
      blocks = checked(layout.arrange(blocks, { id: roundId, live }))
    } catch (err) {
      onError(layout.id, err)
    }
  }
  const at = blocks.findIndex((block) => block.event === status)
  if (!status || (at >= 0 && blocks[at + 1]?.event === after?.event)) {
    return blocks.filter((block) => block.event !== status).map((block) => block.event)
  }
  return blocks.map(({ event }) => (event === after?.event && event.kind === "roundgroup" ? { ...event, statusDetached: true } : event))
}

export function layoutRounds(
  events: AgentConversationFlowEvent[],
  layouts: readonly FlowRoundLayoutEntry[],
  cache: RoundLayoutCache,
  onError: (layoutId: string, err: unknown) => void
): AgentConversationFlowEvent[] {
  if (layouts.length === 0) {
    cache.clear()
    return events
  }
  const out: AgentConversationFlowEvent[] = []
  const used = new Set<string>()
  let round: { id: string; lead?: AgentConversationFlowEvent; rows: AgentConversationFlowEvent[] } | undefined
  const flush = () => {
    if (!round || round.rows.length === 0) return
    const { id, lead, rows } = round
    const key = lead ? [lead, ...rows] : rows
    used.add(id)
    const hit = cache.get(id)
    if (hit && sameItems(hit.rows, key) && sameItems(hit.layouts, layouts)) {
      out.push(...hit.out)
      return
    }
    const laid = layoutRound(id, lead, rows, layouts, onError)
    cache.set(id, { rows: key, layouts, out: laid })
    out.push(...laid)
  }
  for (const event of events) {
    if (isRoundCutEvent(event)) {
      flush()
      out.push(event)
      round = { id: event.id, lead: event, rows: [] }
    } else if (event.roundOwner && event.roundOwner !== round?.id) {
      // 被来信叫醒的一轮：开头那封信收在过程组里，没有自己的一行，从组上认出换了一轮。
      flush()
      round = { id: event.roundOwner, rows: [event] }
    } else if (round) {
      round.rows.push(event)
    } else {
      out.push(event)
    }
  }
  flush()
  for (const id of cache.keys()) if (!used.has(id)) cache.delete(id)
  return out
}
