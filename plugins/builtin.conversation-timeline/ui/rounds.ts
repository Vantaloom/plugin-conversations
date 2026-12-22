// 时间轴的数据与几何（纯函数，单测在 rounds.test.ts）。
//
// 一轮 = 一条用户消息 + 它后面直到下一条用户消息之前的所有事件（回复、思考、工具调用……）。轮与轮的分界、「正在读
// 哪一轮」由对话流按阅读线判（conversation-flow 的 reading-line.ts），这里只管画：每轮一根横线，长短表示这一轮的内容量。

import type { AgentConversationFlowEvent } from "../../builtin.conversations/ui/modules/conversation-flow/api"

export interface TimelineRound {
  /** 这一轮的用户消息 id（对话流报读位、跳转都用它）。 */
  id: string
  user: AgentConversationFlowEvent
  /** 内容量：这一轮所有事件的字数（标题 + 详情：回复正文、思考、命令与输出、改动……）。 */
  volume: number
}

function eventSize(event: AgentConversationFlowEvent): number {
  return (event.title?.length ?? 0) + (event.detail?.length ?? 0)
}

/** 事件按轮切开。第一条用户消息之前的事件（会话开场的系统内容）不算轮。 */
export function buildRounds(events: readonly AgentConversationFlowEvent[]): TimelineRound[] {
  const rounds: TimelineRound[] = []
  let current: TimelineRound | null = null
  for (const event of events) {
    if (event.kind === "user") {
      current = { id: event.id, user: event, volume: eventSize(event) }
      rounds.push(current)
    } else if (current) {
      current.volume += eventSize(event)
    }
  }
  return rounds
}

/**
 * 每轮横线的长度（px）：按内容量的对数摊到 [min, max]——几十个字和几十万字（一轮跑了上千次命令）差得太远，线性
 * 会把绝大多数轮压成一样短。全都一样多时取中间。
 */
export function tickLengths(rounds: readonly TimelineRound[], min: number, max: number): number[] {
  if (rounds.length === 0) return []
  const logs = rounds.map((round) => Math.log1p(round.volume))
  let lo = Infinity
  let hi = -Infinity
  for (const value of logs) {
    if (value < lo) lo = value
    if (value > hi) hi = value
  }
  if (!(hi > lo)) return logs.map(() => (min + max) / 2)
  return logs.map((value) => min + ((max - min) * (value - lo)) / (hi - lo))
}

/** 「引力」：离指针 distance 处的横线伸长多少（0～1）。高斯衰减，sigma 越大波及越远。 */
export function gravity(distance: number, sigma: number): number {
  return Math.exp(-(distance * distance) / (2 * sigma * sigma))
}

/**
 * 时间轴自己的滚动位置：正在读的那根线（content 坐标 y）要待在不渐隐的那一段里（上下各留 fade 的渐隐区），出去了才挪，
 * 只挪刚好够的距离；两头夹住，不露出第一根之前 / 最后一根之后的空白。
 */
export function followOffset(input: { y: number; offset: number; view: number; content: number; fade: number }): number {
  const { y, offset, view, content, fade } = input
  const max = Math.max(0, content - view)
  let next = offset
  if (y < offset + fade) next = y - fade
  else if (y > offset + view - fade) next = y - (view - fade)
  return Math.min(max, Math.max(0, next))
}

/**
 * 高亮一根一根地走：目标离得近时每帧走一根（滚得快、一帧掠过好几轮时也能看着它逐根经过）；离得太远（拖动、点时间轴
 * 跳过去）先跳到离目标 maxSteps 根的地方，剩下的再一根一根走。
 */
export function stepToward(shown: number, target: number, maxSteps: number): number {
  if (shown < 0 || target < 0) return target
  const diff = target - shown
  if (diff === 0) return shown
  if (Math.abs(diff) > maxSteps) return target - Math.sign(diff) * maxSteps
  return shown + Math.sign(diff)
}
