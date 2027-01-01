import { create } from "@bufbuild/protobuf"
import {
  GetConversationRequestSchema,
  GetRoundEventsRequestSchema,
  ListRoundsRequestSchema,
  PageDirection,
  PageRequestSchema,
  type ConversationEventItem,
  type RoundSummary,
} from "@vantaloom/contracts"

import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"

import type { ConversationRecord } from "../../modules/conversation-data/api"
import type { DirectoryStore } from "./directory-store"
import {
  type ConversationServiceEnv,
  envNormalizeNodeId,
  formatRpcError,
  type LiveConvState,
  mapQueuedItem,
  MAX_IN_MEMORY_ROUNDS,
  msgText,
  nodeHeaders,
  REMOTE_ROUND_WINDOW_LIMIT,
  ROUND_WINDOW_LIMIT,
  TRACE_FETCH_CONCURRENCY,
  TRACE_INITIAL_ROUNDS_LOCAL,
  TRACE_INITIAL_ROUNDS_REMOTE,
  type RoundSliceEntry,
} from "./proto-mappers"
import {
  commitStateLiveTail,
  eventPoolKey,
  internEventInPool,
  materializeStateRoundSlice,
  mergeStateLiveEvent,
  pruneStateEventPool,
} from "./round-slice-merger"

export class RoundWindowStore {
  private inflightLoads = new Map<string, Promise<void>>()
  private initialDeltas = new WeakMap<LiveConvState, Map<string, { event: AgentConversationFlowEvent; patch: boolean }>>()
  private traceQueues = new Map<string, { pending: string[]; active: number }>()
  private readonly env: ConversationServiceEnv
  private readonly convStates: Map<string, LiveConvState>
  private readonly dirStore: DirectoryStore
  private readonly onInitialLoadReady?: (id: string, st: LiveConvState) => void

  constructor(
    env: ConversationServiceEnv,
    convStates: Map<string, LiveConvState>,
    dirStore: DirectoryStore,
    onInitialLoadReady?: (id: string, st: LiveConvState) => void
  ) {
    this.env = env
    this.convStates = convStates
    this.dirStore = dirStore
    this.onInitialLoadReady = onInitialLoadReady
  }

  private resolveKnownMachine(id: string, st?: LiveConvState): string | undefined {
    const direct = st?.record.machine ?? this.dirStore.getById(id)?.machine
    if (direct) return direct
    if (id.startsWith("side:")) {
      const parentId = id.slice("side:".length)
      return this.dirStore.getById(parentId)?.machine ?? this.convStates.get(parentId)?.record.machine
    }
    return undefined
  }

  internEvent(st: LiveConvState, protoEv: ConversationEventItem): AgentConversationFlowEvent {
    return internEventInPool(st, protoEv)
  }

  pruneEventPool(st: LiveConvState): void {
    pruneStateEventPool(st)
  }

  isRecentlyDeleted(id: string): boolean {
    return this.dirStore.isRecentlyDeleted(id)
  }

  commitLiveTailToLastRound(st: LiveConvState): number {
    return commitStateLiveTail(st)
  }

  mergeLiveEventIntoState(st: LiveConvState, ev: AgentConversationFlowEvent, isPatch: boolean): boolean {
    const pending = this.initialDeltas.get(st)
    if (pending) {
      const key = eventPoolKey(ev.roundId, ev.id)
      pending.set(key, { event: ev, patch: isPatch && (pending.get(key)?.patch ?? true) })
    }
    return mergeStateLiveEvent(st, ev, isPatch)
  }

  materializeRoundSlice(st: LiveConvState, r: RoundSummary): RoundSliceEntry {
    return materializeStateRoundSlice(st, r)
  }

  ensureState(id: string, autoLoad = true): LiveConvState {
    let st = this.convStates.get(id)
    if (st) {
      if (!st.record.machine && id.startsWith("side:")) {
        const inherited = this.resolveKnownMachine(id, st)
        if (inherited) {
          st.record = { ...st.record, machine: inherited }
          st.snapshot = null
        }
      }
      return st
    }

    const dirRec = this.dirStore.getById(id)
    const inheritedMachine = !dirRec ? this.resolveKnownMachine(id) : undefined
    const record: ConversationRecord = dirRec ?? {
      id,
      title: id.startsWith("side:") ? msgText("default.sideTitle") : msgText("default.newTitle"),
      ...(inheritedMachine ? { machine: inheritedMachine } : {}),
      tags: [],
      subscribers: [],
    }

    if (this.dirStore.isRecentlyDeleted(id)) {
      return {
        record,
        recordLoaded: false,
        status: "ready",
        running: false,
        queued: [],
        queueRevision: 1n,
        totalRounds: 0,
        prevCursor: "",
        nextCursor: "",
        hasEarlier: false,
        hasMore: false,
        loadingEarlier: false,
        loadingLater: false,
        eventPool: new Map(),
        expandedRounds: new Map(),
        loadingRoundIds: new Set(),
        roundSlices: [],
        liveTailEvents: [],
        timelineTicks: null,
        timelineLoaded: true,
        timelineLoading: false,
        previewInFlight: new Set(),
        snapshot: null,
      }
    }

    st = {
      record,
      recordLoaded: Boolean(dirRec),
      status: this.env.isLiveV3() ? "loading" : this.env.connectionLoadPhase(),
      running: Boolean(record.running),
      queued: [],
      queueRevision: 1n,
      totalRounds: record.roundCount ?? 0,
      prevCursor: "",
      nextCursor: "",
      hasEarlier: false,
      hasMore: false,
      loadingEarlier: false,
      loadingLater: false,
      eventPool: new Map(),
      expandedRounds: new Map(),
      loadingRoundIds: new Set(),
      roundSlices: [],
      liveTailEvents: [],
      timelineTicks: null,
      timelineLoaded: false,
      timelineLoading: false,
      previewInFlight: new Set(),
      snapshot: null,
    }
    this.convStates.set(id, st)

    if (autoLoad && this.env.isLiveV3()) {
      void this.loadConversationInitial(id, false)
    }
    return st
  }

  async ensureRecordLoaded(id: string): Promise<ConversationRecord> {
    const st = this.ensureState(id)
    if (st.recordLoaded) return st.record
    const fromDir = this.dirStore.getById(id)
    if (fromDir) {
      st.record = fromDir
      st.recordLoaded = true
      return fromDir
    }
    if (this.inflightLoads.has(id)) {
      await this.inflightLoads.get(id)
      if (st.recordLoaded) return st.record
    }
    const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
    const res = await this.env
      .rpc()
      .getConversation(
        create(GetConversationRequestSchema, { conversationId: id }),
        { headers: nodeHeaders(knownNode) }
      )
    if (!res.conversation) {
      throw new Error(msgText("error.recordNotLoaded"))
    }
    const rec = this.dirStore.mapItem(res.conversation, knownNode)
    st.record = rec
    st.recordLoaded = true
    st.queueRevision = res.conversation.queueRevision
    st.queued = res.queued.map(mapQueuedItem)
    this.dirStore.upsertDirRecord(rec)
    return rec
  }

  private isRemoteNode(knownNode: string | undefined): boolean {
    return Boolean(knownNode && knownNode !== "local")
  }

  private windowLimitForNode(knownNode: string | undefined): number {
    return this.isRemoteNode(knownNode) ? REMOTE_ROUND_WINDOW_LIMIT : ROUND_WINDOW_LIMIT
  }

  async loadConversationInitial(id: string, force: boolean): Promise<void> {
    if (this.dirStore.isRecentlyDeleted(id)) return
    if (!force && this.inflightLoads.has(id)) return this.inflightLoads.get(id)
    const st = this.ensureState(id, false)
    const recordAtStart = st.record
    const pending = new Map<string, { event: AgentConversationFlowEvent; patch: boolean }>()
    this.initialDeltas.set(st, pending)
    const isCurrent = () => this.convStates.get(id) === st && this.initialDeltas.get(st) === pending
    const task = (async () => {
      try {
        const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
        const headers = nodeHeaders(knownNode)
        const windowLimit = this.windowLimitForNode(knownNode)
        const [convRes, roundsRes] = await Promise.all([
          this.env.rpc().getConversation(create(GetConversationRequestSchema, { conversationId: id }), { headers }),
          this.env.rpc().listRounds(
            create(ListRoundsRequestSchema, {
              conversationId: id,
              page: create(PageRequestSchema, {
                limit: windowLimit,
                direction: PageDirection.BACKWARD,
              }),
            }),
            { headers }
          ),
        ])
        if (!isCurrent()) return
        const recordChanged = recordAtStart !== st.record
        if (convRes.conversation && !recordChanged) {
          const rec = this.dirStore.mapItem(convRes.conversation, knownNode)
          st.record = rec
          st.recordLoaded = true
          st.queueRevision = convRes.conversation.queueRevision
          st.queued = convRes.queued.map(mapQueuedItem)
          this.dirStore.upsertDirRecord(rec)
        }
        if (!recordChanged) {
          st.running = roundsRes.running
          st.runStartedAt = roundsRes.runStartedAtUnixMs !== 0n ? Number(roundsRes.runStartedAtUnixMs) : undefined
        }
        st.totalRounds = Number(roundsRes.pageMeta?.totalCount ?? 0n)
        st.prevCursor = roundsRes.pageMeta?.prevCursor ?? ""
        st.nextCursor = roundsRes.pageMeta?.nextCursor ?? ""
        st.hasEarlier = Boolean(roundsRes.pageMeta?.hasEarlier)
        st.hasMore = Boolean(roundsRes.pageMeta?.hasMore)
        st.liveTailEvents = []
        st.roundSlices = roundsRes.rounds.map((r) => this.materializeRoundSlice(st, r))
        for (const [key, delta] of pending) {
          const event = st.eventPool.get(key)?.obj ?? delta.event
          mergeStateLiveEvent(st, event, delta.patch, true)
        }
        st.totalRounds = Math.max(st.totalRounds, (st.roundSlices.at(-1)?.roundIndex ?? -1) + 1)
        this.pruneEventPool(st)
        st.status = "ready"
        st.errorMessage = undefined
        this.env.invalidateConv(st)
        this.onInitialLoadReady?.(id, st)
      } catch (err) {
        if (!isCurrent() || this.dirStore.isRecentlyDeleted(id)) return
        st.status = "error"
        st.errorMessage = formatRpcError(err)
        this.env.invalidateConv(st)
      } finally {
        if (this.initialDeltas.get(st) === pending) {
          this.initialDeltas.delete(st)
          this.inflightLoads.delete(id)
        }
      }
    })()
    this.inflightLoads.set(id, task)
    return task
  }

  async ensureRoundLoaded(id: string, roundId: string): Promise<void> {
    if (!this.env.isLiveV3()) return
    const st = this.ensureState(id)
    if (st.roundSlices.some((s) => s.roundId === roundId)) return

    const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
    const windowLimit = this.windowLimitForNode(knownNode)
    let res
    try {
      res = await this.env.rpc().listRounds(
        create(ListRoundsRequestSchema, {
          conversationId: id,
          page: create(PageRequestSchema, {
            limit: windowLimit,
            direction: PageDirection.AROUND,
            aroundId: roundId,
          }),
        }),
        { headers: nodeHeaders(knownNode) }
      )
    } catch (err) {
      throw new Error(formatRpcError(err))
    }
    st.prevCursor = res.pageMeta?.prevCursor ?? ""
    st.nextCursor = res.pageMeta?.nextCursor ?? ""
    st.hasEarlier = Boolean(res.pageMeta?.hasEarlier)
    st.hasMore = Boolean(res.pageMeta?.hasMore)
    st.roundSlices = res.rounds.map((r) => this.materializeRoundSlice(st, r))
    this.pruneEventPool(st)
    this.env.invalidateConv(st)
  }

  loadEarlierRounds(id: string): void {
    if (!this.env.isLiveV3()) return
    const st = this.convStates.get(id)
    if (!st || !st.hasEarlier || st.loadingEarlier) return
    const anchorFirstId = st.roundSlices[0]?.roundId
    if (!st.prevCursor && !anchorFirstId) return

    st.loadingEarlier = true
    this.env.invalidateConv(st)

    const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
    const windowLimit = this.windowLimitForNode(knownNode)
    const pageReq = st.prevCursor
      ? create(PageRequestSchema, {
          cursor: st.prevCursor,
          limit: windowLimit,
          direction: PageDirection.BACKWARD,
        })
      : create(PageRequestSchema, {
          aroundId: anchorFirstId,
          limit: windowLimit,
          direction: PageDirection.AROUND,
        })

    void this.env
      .rpc()
      .listRounds(create(ListRoundsRequestSchema, { conversationId: id, page: pageReq }), {
        headers: nodeHeaders(knownNode),
      })
      .then((res) => {
        const fetched = res.rounds.map((r) => this.materializeRoundSlice(st, r))
        const firstIdx = st.roundSlices[0]?.roundIndex ?? Number.POSITIVE_INFINITY
        const existingIds = new Set(st.roundSlices.map((s) => s.roundId))
        const dedupedOlder = fetched.filter(
          (s) => !existingIds.has(s.roundId) && s.roundIndex < firstIdx
        )
        let combined = [...dedupedOlder, ...st.roundSlices]
        if (combined.length > MAX_IN_MEMORY_ROUNDS) {
          combined = combined.slice(0, MAX_IN_MEMORY_ROUNDS)
          st.hasMore = true
          st.nextCursor = ""
        }
        st.roundSlices = combined
        st.prevCursor = res.pageMeta?.prevCursor ?? ""
        st.hasEarlier = Boolean(res.pageMeta?.hasEarlier)
        this.pruneEventPool(st)
      })
      .catch((err) => {
        this.env.notifyError(formatRpcError(err))
      })
      .finally(() => {
        st.loadingEarlier = false
        this.env.invalidateConv(st)
      })
  }

  loadLaterRounds(id: string): void {
    if (!this.env.isLiveV3()) return
    const st = this.convStates.get(id)
    if (!st || !st.hasMore || st.loadingLater) return

    const anchorLast = st.roundSlices[st.roundSlices.length - 1]
    st.loadingLater = true
    this.env.invalidateConv(st)

    const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
    const windowLimit = this.windowLimitForNode(knownNode)
    const pageReq = st.nextCursor
      ? create(PageRequestSchema, {
          cursor: st.nextCursor,
          limit: windowLimit,
          direction: PageDirection.FORWARD,
        })
      : anchorLast
        ? create(PageRequestSchema, {
            aroundId: anchorLast.roundId,
            limit: windowLimit,
            direction: PageDirection.AROUND,
          })
        : create(PageRequestSchema, {
            limit: windowLimit,
            direction: PageDirection.BACKWARD,
          })

    void this.env
      .rpc()
      .listRounds(create(ListRoundsRequestSchema, { conversationId: id, page: pageReq }), {
        headers: nodeHeaders(knownNode),
      })
      .then((res) => {
        const fetched = res.rounds.map((r) => this.materializeRoundSlice(st, r))
        const currentLast = st.roundSlices[st.roundSlices.length - 1]
        const lastIdx = currentLast?.roundIndex ?? anchorLast?.roundIndex ?? -1
        const existingIds = new Set(st.roundSlices.map((s) => s.roundId))
        const dedupedNewer = fetched.filter(
          (s) => !existingIds.has(s.roundId) && s.roundIndex > lastIdx
        )
        let combined = [...st.roundSlices, ...dedupedNewer]
        if (combined.length > MAX_IN_MEMORY_ROUNDS) {
          combined = combined.slice(combined.length - MAX_IN_MEMORY_ROUNDS)
          st.hasEarlier = true
          st.prevCursor = ""
        }
        st.roundSlices = combined
        st.nextCursor = res.pageMeta?.nextCursor ?? ""
        st.hasMore = Boolean(res.pageMeta?.hasMore)
        this.pruneEventPool(st)
      })
      .catch((err) => {
        this.env.notifyError(formatRpcError(err))
      })
      .finally(() => {
        st.loadingLater = false
        this.env.invalidateConv(st)
      })
  }

  private async fetchRoundEventsPromise(id: string, roundId: string): Promise<void> {
    if (!this.env.isLiveV3()) return
    const st = this.convStates.get(id)
    if (!st || st.expandedRounds.has(roundId) || st.loadingRoundIds.has(roundId)) {
      return
    }

    st.loadingRoundIds.add(roundId)
    this.refreshRoundSliceSkeleton(st, roundId)

    try {
      const headers = nodeHeaders(this.resolveKnownMachine(id, st))
      const events = new Map<string, ConversationEventItem>()
      let cursor = ""
      do {
        const res = await this.env.rpc().getRoundEvents(
          create(GetRoundEventsRequestSchema, {
            conversationId: id,
            roundId,
            page: create(PageRequestSchema, { limit: 1500, cursor }),
          }),
          { headers }
        )
        if (this.convStates.get(id) !== st || !st.roundSlices.some((s) => s.roundId === roundId)) return
        for (const event of res.events) events.set(event.id, event)
        const next = res.pageMeta?.nextCursor ?? ""
        if (next === cursor) break
        cursor = next
      } while (cursor)
      st.expandedRounds.set(roundId, Array.from(events.values(), (event) => this.internEvent(st, event)))
    } catch (err) {
      this.env.notifyError(formatRpcError(err))
    } finally {
      st.loadingRoundIds.delete(roundId)
      this.refreshRoundSliceSkeleton(st, roundId)
    }
  }

  requestRoundEvents(id: string, roundId: string): void {
    void this.fetchRoundEventsPromise(id, roundId)
  }

  refreshRoundSliceSkeleton(st: LiveConvState, roundId: string): void {
    const idx = st.roundSlices.findIndex((s) => s.roundId === roundId)
    if (idx < 0) {
      this.env.invalidateConv(st)
      return
    }
    const slice = st.roundSlices[idx]!
    const expanded = st.expandedRounds.get(roundId)
    const loading = st.loadingRoundIds.has(roundId)
    const nextEvents = slice.events.map((ev, k) => {
      if (k === 0) return { ...ev }
      if (ev.kind === "roundgroup" && ev.lazyRoundId === roundId) {
        return { ...ev, lazyLoading: loading, groupedEvents: expanded }
      }
      return ev
    })
    st.roundSlices = st.roundSlices.map((s, i) => (i === idx ? { ...s, events: nextEvents } : s))
    this.env.invalidateConv(st)
  }

  private pumpTraceQueue(id: string): void {
    const q = this.traceQueues.get(id)
    if (!q) return
    while (q.active < TRACE_FETCH_CONCURRENCY && q.pending.length > 0) {
      const roundId = q.pending.shift()!
      q.active++
      void this.fetchRoundEventsPromise(id, roundId).finally(() => {
        q.active--
        this.pumpTraceQueue(id)
        if (q.active === 0 && q.pending.length === 0) {
          this.traceQueues.delete(id)
        }
      })
    }
  }

  requestTraceEvents(id: string, opts?: { maxRounds?: number; all?: boolean }): void {
    if (!this.env.isLiveV3()) return
    const st = this.convStates.get(id)
    if (!st) return
    const knownNode = envNormalizeNodeId(this.env, this.resolveKnownMachine(id, st))
    const defaultCap = this.isRemoteNode(knownNode)
      ? TRACE_INITIAL_ROUNDS_REMOTE
      : TRACE_INITIAL_ROUNDS_LOCAL
    const cap = opts?.all ? Number.POSITIVE_INFINITY : (opts?.maxRounds ?? defaultCap)

    let q = this.traceQueues.get(id)
    if (!q) {
      q = { pending: [], active: 0 }
      this.traceQueues.set(id, q)
    }
    const queued = new Set(q.pending)
    let added = 0
    // Tail-first: load most recent rounds first since TraceView follows the latest turn.
    for (let i = st.roundSlices.length - 1; i >= 0 && added < cap; i--) {
      const s = st.roundSlices[i]!
      const hasLazy = s.events.some((e) => e.kind === "roundgroup" && e.lazyRoundId && !e.groupedEvents)
      if (!hasLazy || st.expandedRounds.has(s.roundId) || st.loadingRoundIds.has(s.roundId) || queued.has(s.roundId)) {
        continue
      }
      q.pending.push(s.roundId)
      queued.add(s.roundId)
      added++
    }
    this.pumpTraceQueue(id)
  }
}
