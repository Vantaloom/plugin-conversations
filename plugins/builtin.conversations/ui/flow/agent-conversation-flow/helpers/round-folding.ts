import { isRoundCutUserEvent } from "../../../modules/conversation-data/round-cut"
import { isBackgroundWakeNote } from "../note-folding"
import { foldPlans } from "./plan-folding"
import { deriveStatusTail } from "./status-tail"
import {
  formatTokenCount,
  roundPillTitle,
  roundTokenTotal,
} from "../round-pill"
import {
  type AgentConversationFlowEvent,
  type AgentConversationFlowEventKind,
} from "../types"
import { getLocale, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"
import {
  buildDisplayEvents,
  type FlowFoldOf,
  isFlowAnchorEvent,
  mergeConsecutiveReadEvents,
} from "./tool-grouping"

export { isBackgroundWakeNote }

export function formatSubagentRuntime(ms?: number): string {
  if (!ms || ms < 0) return ""
  const totalSec = Math.floor(ms / 1000)
  if (totalSec < 60) return `${totalSec}s`
  const min = Math.floor(totalSec / 60)
  const sec = totalSec % 60
  if (min < 60) return sec ? `${min}m ${sec}s` : `${min}m`
  const hr = Math.floor(min / 60)
  return `${hr}h ${min % 60}m`
}

export const formatSubagentTokens = formatTokenCount

export function formatRoundDuration(ms?: number): string {
  return formatSubagentRuntime(ms)
}

const ROUND_STEP_WEIGHT_MS: Partial<Record<AgentConversationFlowEventKind, number>> = {
  thought: 9000,
  read: 4000,
  search: 4000,
  tool: 6000,
  browser: 6000,
  verify: 6000,
  change: 12000,
  subagent: 45000,
  assistant: 3000,
  done: 3000,
}

export function estimateRoundDurationMs(
  run: AgentConversationFlowEvent[],
  bounds: (number | undefined)[] = []
): number {
  const stamps: number[] = bounds.filter((stamp): stamp is number => typeof stamp === "number")
  const walk = (events: AgentConversationFlowEvent[]) => {
    for (const event of events) {
      if (typeof event.createdAt === "number") {
        stamps.push(event.createdAt)
        if (typeof event.durationMs === "number" && event.durationMs > 0) {
          stamps.push(event.createdAt + event.durationMs)
        }
      }
      if (event.groupedEvents?.length) {
        walk(event.groupedEvents)
      }
    }
  }
  walk(run)
  if (stamps.length >= 2) {
    return Math.max(0, Math.max(...stamps) - Math.min(...stamps))
  }

  let ms = 0
  const tally = (events: AgentConversationFlowEvent[]) => {
    for (const event of events) {
      if (event.groupedEvents?.length) {
        tally(event.groupedEvents)
        continue
      }
      ms += ROUND_STEP_WEIGHT_MS[event.kind] ?? 2000
    }
  }
  tally(run)
  return ms
}

export function makeRoundGroupEvent(
  run: AgentConversationFlowEvent[],
  userEvent: AgentConversationFlowEvent,
  chunk = 0,
  realTokens?: number,
  bounds?: (number | undefined)[]
): AgentConversationFlowEvent {
  const durationMs = estimateRoundDurationMs(run, bounds)
  const duration = formatRoundDuration(durationMs)
  return {
    id:
      chunk === 0
        ? `roundgroup-${userEvent.id}`
        : `roundgroup-${userEvent.id}-${chunk}`,
    kind: "roundgroup",
    roundOwner: userEvent.id,
    title: roundPillTitle(duration, realTokens),
    durationMs: durationMs || undefined,
    groupedEvents: run,
  }
}

export const ROUND_GROUP_MIN = 1

export { isRoundCutUserEvent }

export function isRoundCutEvent(event: AgentConversationFlowEvent): boolean {
  return isRoundCutUserEvent(event) || isBackgroundWakeNote(event)
}

function* eventIdsDeep(events: AgentConversationFlowEvent[]): Generator<string> {
  for (const event of events) {
    yield event.id
    if (event.groupedEvents?.length) yield* eventIdsDeep(event.groupedEvents)
  }
}

function replyRowKey(userEvent: AgentConversationFlowEvent): string {
  return `reply-${userEvent.id}`
}

function liveActivityLabel(segment: AgentConversationFlowEvent[]): string | undefined {
  const tail = deriveStatusTail(segment)
  return tail.mode === "working" ? tail.label : undefined
}

function isWakeMailAnchor(event: AgentConversationFlowEvent): boolean {
  return event.kind === "system-note" && event.noteKind === "mail" && event.wakeAnchor === true
}

function buildLiveRound(
  userEvent: AgentConversationFlowEvent,
  segment: AgentConversationFlowEvent[],
  roundTokens: ReadonlyMap<string, number> | undefined,
  leadInGroup: boolean,
  isAnchor: (event: AgentConversationFlowEvent) => boolean,
  liveActivity: string | undefined,
  prepareLoaded: (events: readonly AgentConversationFlowEvent[]) => AgentConversationFlowEvent[]
): AgentConversationFlowEvent[] {
  let replyIdx = -1
  for (let k = segment.length - 1; k >= 0; k--) {
    const kind = segment[k]!.kind
    if (kind === "assistant" || kind === "done") {
      replyIdx = k
      break
    }
  }
  const rest = segment.filter((_, k) => k !== replyIdx)
  const history = rest.find((event) => event.lazyInlineHistory)
  const visibleIds = new Set(history?.groupedEvents ? segment.map((event) => event.id) : [])
  const earlier = history?.groupedEvents
    ? prepareLoaded(history.groupedEvents.filter((event) => !visibleIds.has(event.id)))
    : []
  const anchors = rest.filter(isAnchor)
  const work = mergeConsecutiveReadEvents([
    ...(leadInGroup ? [userEvent] : []),
    ...rest.flatMap((event) => event === history ? earlier : isAnchor(event) ? [] : [event]),
  ])
  const out: AgentConversationFlowEvent[] = []
  if (work.length > 0 || history) {
    const realTokens =
      roundTokens && roundTokens.size > 0
        ? roundTokenTotal(eventIdsDeep([userEvent, ...segment]), roundTokens)
        : undefined
    out.push({
      ...makeRoundGroupEvent(work, userEvent, 0, realTokens, [userEvent.createdAt]),
      lazyRoundId: history?.lazyRoundId,
      lazyLoading: history?.lazyLoading,
      lazyPending: Boolean(history && history.groupedEvents === undefined),
      liveRound: true,
      liveActivity: liveActivity ?? liveActivityLabel(segment),
      liveStartedAt: userEvent.createdAt,
    })
  }
  out.push(...anchors)
  const mailCount =
    (leadInGroup ? 1 : 0) +
    segment.filter((event) => event.kind === "system-note" && event.noteKind === "mail").length
  const reply = replyIdx >= 0 ? segment[replyIdx]! : undefined
  const replyActivity = work.length === 0 ? liveActivity : undefined
  out.push(
    reply
      ? { ...reply, rowKey: replyRowKey(userEvent), liveRound: true, roundMailCount: mailCount, liveActivity: replyActivity }
      : {
          id: `live-${userEvent.id}`,
          liveActivity: replyActivity,
          rowKey: replyRowKey(userEvent),
          kind: "assistant",
          title: "",
          isStreaming: true,
          liveRound: true,
          roundMailCount: mailCount,
        }
  )
  return out
}

type RoundFoldCache = {
  segment: AgentConversationFlowEvent[]
  finalIdx: number
  interrupted: boolean
  leadInGroup: boolean
  roundTokens: ReadonlyMap<string, number> | undefined
  foldOf: FlowFoldOf | undefined
  prepareLoaded: (events: readonly AgentConversationFlowEvent[]) => AgentConversationFlowEvent[]
  locale: string
  out: AgentConversationFlowEvent[]
}

const ROUND_FOLD_CACHE = new WeakMap<AgentConversationFlowEvent, RoundFoldCache>()

function sameEvents(
  a: readonly AgentConversationFlowEvent[],
  b: readonly AgentConversationFlowEvent[]
): boolean {
  if (a.length !== b.length) return false
  for (let k = 0; k < a.length; k++) if (a[k] !== b[k]) return false
  return true
}

export function buildRoundGroups(
  events: AgentConversationFlowEvent[],
  finalReplyIds: ReadonlySet<string>,
  roundTokens?: ReadonlyMap<string, number>,
  options?: {
    running?: boolean
    liveActivity?: string
    foldOf?: FlowFoldOf
    /** 懒加载进来的一轮子事件要过的显示管线（过滤、并审批 / 思考、计划、错误标注）——和主列表同一条。 */
    prepareLoaded?: (events: readonly AgentConversationFlowEvent[]) => AgentConversationFlowEvent[]
  }
): AgentConversationFlowEvent[] {
  const prepareLoaded = options?.prepareLoaded ?? foldPlans
  const isAnchor = (event: AgentConversationFlowEvent) => {
    const fold = options?.foldOf?.(event)
    return fold ? fold === "anchor" : isFlowAnchorEvent(event)
  }
  const out: AgentConversationFlowEvent[] = []
  let i = 0
  while (i < events.length) {
    const current = events[i]!
    if (!isRoundCutEvent(current)) {
      out.push(current)
      i++
      continue
    }

    const leadInGroup = isWakeMailAnchor(current)
    if (!leadInGroup) out.push(current)
    let j = i + 1
    while (j < events.length && !isRoundCutEvent(events[j]!)) {
      j++
    }
    const segment = events.slice(i + 1, j)

    if (options?.running && j === events.length) {
      out.push(...buildLiveRound(current, segment, roundTokens, leadInGroup, isAnchor, options.liveActivity, prepareLoaded))
      i = j
      continue
    }

    let finalIdx = -1
    for (let k = segment.length - 1; k >= 0; k--) {
      if (finalReplyIds.has(segment[k]!.id)) {
        finalIdx = k
        break
      }
    }

    const interrupted =
      j < events.length &&
      (finalIdx === -1 || segment.slice(finalIdx + 1).some((event) => !isAnchor(event)))
    const lead = leadInGroup ? [current] : []

    const locale = getLocale()
    const cached = ROUND_FOLD_CACHE.get(current)
    if (
      cached &&
      cached.finalIdx === finalIdx &&
      cached.interrupted === interrupted &&
      cached.leadInGroup === leadInGroup &&
      cached.roundTokens === roundTokens &&
      cached.foldOf === options?.foldOf &&
      cached.prepareLoaded === prepareLoaded &&
      cached.locale === locale &&
      sameEvents(cached.segment, segment)
    ) {
      for (const event of cached.out) out.push(event)
      i = j
      continue
    }
    const roundStart = out.length

    if (!interrupted && finalIdx === -1) {
      out.push(...lead, ...segment)
    } else if (!interrupted && finalIdx === 0 && lead.length === 0) {
      out.push(
        ...segment.map((event, k) =>
          k === 0 ? { ...event, rowKey: replyRowKey(current) } : event
        )
      )
    } else {
      const collapsed = interrupted
        ? [...lead, ...segment.filter((_, k) => k !== finalIdx)]
        : [...lead, ...segment.slice(0, finalIdx)]
      const rest = interrupted
        ? finalIdx >= 0
          ? [segment[finalIdx]!]
          : []
        : segment.slice(finalIdx)
      if (rest.length > 0) rest[0] = { ...rest[0]!, rowKey: replyRowKey(current) }
      const realTokens =
        roundTokens && roundTokens.size > 0
          ? roundTokenTotal(eventIdsDeep([current, ...segment]), roundTokens)
          : undefined
      const bounds = collapsed.some(isAnchor)
        ? undefined
        : [
            current.createdAt,
            (interrupted ? segment[segment.length - 1] : segment[finalIdx])?.createdAt,
          ]
      let chunk = 0
      let foldRun: AgentConversationFlowEvent[] = []
      const flushFold = () => {
        // 历史切片每轮只有一个过程占位。来信唤醒时它前面还有来信，
        // 直接在原位放入加载的过程，避免创建两个同 ID 的嵌套组。
        const skel = foldRun.find((event) => event.kind === "roundgroup" && event.lazyRoundId)
        if (skel) {
          const gid =
            chunk === 0
              ? `roundgroup-${current.id}`
              : `roundgroup-${current.id}-${chunk}`
          const visibleIds = skel.lazyInlineHistory ? new Set(segment.map((event) => event.id)) : undefined
          const loadedChildren = skel.groupedEvents
            ? buildDisplayEvents(prepareLoaded(skel.groupedEvents.filter((event) => !visibleIds?.has(event.id))), { foldOf: options?.foldOf })
            : []
          const dur = formatRoundDuration(skel.durationMs ?? 0)
          out.push({
            ...skel,
            id: gid,
            roundOwner: current.id,
            title: skel.title || roundPillTitle(dur, skel.realTokens ?? realTokens),
            lazyPending: skel.groupedEvents === undefined,
            groupedEvents: foldRun.length === 1
              ? loadedChildren
              : foldRun.flatMap((event) => event === skel ? loadedChildren : [event]),
          })
          chunk += 1
          foldRun = []
          return
        }
        const coalescedFold = mergeConsecutiveReadEvents(foldRun)
        if (coalescedFold.length >= ROUND_GROUP_MIN) {
          out.push(
            makeRoundGroupEvent(
              coalescedFold,
              current,
              chunk,
              chunk === 0 ? realTokens : undefined,
              bounds
            )
          )
          chunk += 1
        } else {
          out.push(...coalescedFold)
        }
        foldRun = []
      }
      for (const event of collapsed) {
        if (isAnchor(event)) {
          flushFold()
          out.push(event)
        } else {
          foldRun.push(event)
        }
      }
      flushFold()
      out.push(...rest)
    }
    ROUND_FOLD_CACHE.set(current, {
      segment,
      finalIdx,
      interrupted,
      leadInGroup,
      roundTokens,
      foldOf: options?.foldOf,
      prepareLoaded,
      locale,
      out: out.slice(roundStart),
    })
    i = j
  }
  return out
}
