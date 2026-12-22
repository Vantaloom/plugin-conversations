import type { ConversationEventItem, RoundSummary } from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"
import { isRoundCutUserEvent } from "../../modules/conversation-data/round-cut"

import { type LiveConvState, mapProtoEvent, type RoundSliceEntry } from "./proto-mappers"

export function eventPoolKey(roundId: string | undefined, eventId: string): string {
  return !roundId || roundId === eventId ? eventId : `${roundId}:${eventId}`
}

export function internEventInPool(
  st: LiveConvState,
  protoEv: ConversationEventItem
): AgentConversationFlowEvent {
  const key = eventPoolKey(protoEv.roundId, protoEv.id)
  const cached = st.eventPool.get(key)
  if (cached && cached.rev === protoEv.rev && protoEv.rev > 0n) {
    return cached.obj
  }
  const obj = mapProtoEvent(protoEv)
  st.eventPool.set(key, { rev: protoEv.rev, obj })
  return obj
}

export function pruneStateEventPool(st: LiveConvState): void {
  const activeRoundIds = new Set(st.roundSlices.map((s) => s.roundId))
  for (const rid of st.expandedRounds.keys()) {
    if (!activeRoundIds.has(rid)) {
      st.expandedRounds.delete(rid)
    }
  }
  const referencedPoolKeys = new Set<string>()
  const markEvent = (ev: AgentConversationFlowEvent, fallbackRoundId?: string) => {
    referencedPoolKeys.add(eventPoolKey(ev.roundId || fallbackRoundId, ev.id))
    referencedPoolKeys.add(eventPoolKey(undefined, ev.id))
  }
  for (const slice of st.roundSlices) {
    for (const ev of slice.events) {
      markEvent(ev, slice.roundId)
      if (ev.groupedEvents) {
        for (const inner of ev.groupedEvents) markEvent(inner, slice.roundId)
      }
    }
  }
  for (const [rid, innerList] of st.expandedRounds.entries()) {
    for (const inner of innerList) markEvent(inner, rid)
  }
  for (const ev of st.liveTailEvents) {
    markEvent(ev)
  }
  for (const poolKey of st.eventPool.keys()) {
    if (!referencedPoolKeys.has(poolKey)) {
      st.eventPool.delete(poolKey)
    }
  }
}

export function commitStateLiveTail(st: LiveConvState): number {
  if (st.liveTailEvents.length === 0 || st.roundSlices.length === 0) return 0
  const count = st.liveTailEvents.length
  const lastIdx = st.roundSlices.length - 1
  const lastSlice = st.roundSlices[lastIdx]!
  const existingIds = new Set(lastSlice.events.map((e) => e.id))
  const merged = [...lastSlice.events]
  for (const ev of st.liveTailEvents) {
    if (!existingIds.has(ev.id)) {
      merged.push(ev)
      existingIds.add(ev.id)
    }
  }
  const nextSlices = [...st.roundSlices]
  nextSlices[lastIdx] = { ...lastSlice, events: merged }
  st.roundSlices = nextSlices
  st.liveTailEvents = []
  return count
}

export function mergeStateLiveEvent(
  st: LiveConvState,
  ev: AgentConversationFlowEvent,
  isPatch: boolean
): boolean {
  for (let s = st.roundSlices.length - 1; s >= 0; s--) {
    const slice = st.roundSlices[s]!
    if (ev.roundId && ev.kind !== "user" && slice.roundId !== ev.roundId) {
      continue
    }
    const idx = slice.events.findIndex((e) => e.id === ev.id)
    if (idx >= 0) {
      if (slice.events[idx] === ev) return false
      const copy = [...slice.events]
      copy[idx] = ev
      st.roundSlices[s] = { ...slice, events: copy }
      return true
    }
  }
  const tailIdx = st.liveTailEvents.findIndex((e) => e.id === ev.id)
  if (tailIdx >= 0) {
    if (st.liveTailEvents[tailIdx] === ev) return false
    st.liveTailEvents = st.liveTailEvents.map((e, i) => (i === tailIdx ? ev : e))
    return true
  }
  if (!isPatch) {
    if (st.hasMore) {
      if (!isRoundCutUserEvent(ev)) {
        st.liveTailEvents = [...st.liveTailEvents, ev]
        return true
      }
      return false
    }
    if (isRoundCutUserEvent(ev)) {
      commitStateLiveTail(st)
      const nextRoundIndex = (st.roundSlices[st.roundSlices.length - 1]?.roundIndex ?? -1) + 1
      st.roundSlices = [
        ...st.roundSlices,
        {
          roundId: ev.id,
          roundIndex: nextRoundIndex,
          events: [ev],
        },
      ]
    } else {
      st.liveTailEvents = [...st.liveTailEvents, ev]
    }
    return true
  }
  return false
}

export function materializeStateRoundSlice(st: LiveConvState, r: RoundSummary): RoundSliceEntry {
  const lead = r.leadEvent
    ? internEventInPool(st, r.leadEvent)
    : ({ id: r.roundId, kind: "user", title: "" } as AgentConversationFlowEvent)

  if (r.live || r.inlineEvents.length > 0) {
    const inline = r.inlineEvents.map((e) => internEventInPool(st, e))
    return {
      roundId: r.roundId,
      roundIndex: r.roundIndex,
      events: [lead, ...inline],
    }
  }

  const events: AgentConversationFlowEvent[] = [lead]
  if (r.midEventCount > 0) {
    const expanded = st.expandedRounds.get(r.roundId)
    const isLoading = st.loadingRoundIds.has(r.roundId)
    const skelId = `roundgroup-${lead.id}`
    events.push({
      id: skelId,
      kind: "roundgroup",
      title: "",
      lazyRoundId: r.roundId,
      lazyLoading: isLoading,
      durationMs: Number(r.durationMs),
      realTokens: Number(r.totalTokens),
      groupedEvents: expanded,
    })
  }
  for (const p of r.pinnedEvents) {
    const mapped = internEventInPool(st, p)
    if (!events.some((ev) => ev.id === mapped.id)) {
      events.push(mapped)
    }
  }
  if (r.finalReply) {
    const finalEv = internEventInPool(st, r.finalReply)
    if (!events.some((ev) => ev.id === finalEv.id)) {
      events.push(finalEv)
    }
  }
  return {
    roundId: r.roundId,
    roundIndex: r.roundIndex,
    events,
  }
}
