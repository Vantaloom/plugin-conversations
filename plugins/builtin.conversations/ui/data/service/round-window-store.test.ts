import assert from "node:assert/strict"
import test from "node:test"
import { create } from "@bufbuild/protobuf"
import {
  ConversationEventItemSchema,
  ListRoundsResponseSchema,
  RoundSummarySchema,
} from "@vantaloom/contracts"

import { DirectoryStore } from "./directory-store"
import {
  REMOTE_ROUND_WINDOW_LIMIT,
  ROUND_WINDOW_LIMIT,
  TRACE_FETCH_CONCURRENCY,
  TRACE_INITIAL_ROUNDS_LOCAL,
  TRACE_INITIAL_ROUNDS_REMOTE,
  type ConversationServiceEnv,
  type LiveConvState,
} from "./proto-mappers"
import { RoundWindowStore } from "./round-window-store"

function makeRoundSlices(count: number) {
  return Array.from({ length: count }, (_, idx) => {
    const rid = `r-${idx}`
    return {
      roundId: rid,
      roundIndex: idx,
      events: [
        { id: rid, roundId: rid, kind: "user" as const, title: `Q${idx}` },
        { id: `${rid}:group`, roundId: rid, kind: "roundgroup" as const, title: "", lazyRoundId: rid },
      ],
    }
  })
}

test("a stale initial window retains concurrent round appends and newer patches", async () => {
  const response = Promise.withResolvers<ReturnType<typeof roundWindow>>()
  const { store, st } = storeForHistory({
    listRounds: () => response.promise,
  })
  const ready = store.loadConversationInitial("conv", false)
  const oldLead = protoEvent("r0", "r0", "user")
  const oldReply = protoEvent("reply", "r0", "assistant")
  const append = (event: ReturnType<typeof protoEvent>, patch = false) =>
    store.mergeLiveEventIntoState(st, store.internEvent(st, event), patch)
  append(oldLead)
  append(oldReply)
  append(create(ConversationEventItemSchema, { ...oldReply, rev: 3n, title: "updated" }), true)
  append(protoEvent("r1", "r1", "user"))
  append(protoEvent("reply", "r1", "assistant"))
  response.resolve(roundWindow(oldLead, [oldReply]))
  await ready

  assert.deepEqual(st.roundSlices.map((s) => [s.roundId, ...s.events.map((e) => e.title)]), [
    ["r0", "r0", "updated"],
    ["r1", "r1", "reply"],
  ])
  assert.deepEqual(st.liveTailEvents, [])
  assert.equal(st.totalRounds, 2)
})

test("reopening a long running round exposes lazy history across response pages", async () => {
  const events = Array.from({ length: 1502 }, (_, i) => protoEvent(`tool-${i}`, "r0", "tool"))
  const cursors: string[] = []
  const { store, st } = storeForHistory({
    listRounds: async () => roundWindow(protoEvent("r0", "r0", "user"), events.slice(-120), events.length),
    getRoundEvents: async ({ page }: { page: { cursor: string; limit: number } }) => {
      cursors.push(page.cursor)
      assert.equal(page.limit, 1500)
      return page.cursor
        ? { events: events.slice(1500) }
        : { events: events.slice(0, 1500), pageMeta: { nextCursor: "1500", hasMore: true } }
    },
  })
  await store.loadConversationInitial("conv", false)
  assert.equal(st.roundSlices[0]!.events[1]?.lazyRoundId, "r0")
  assert.equal(st.roundSlices[0]!.events.length, 122)
  assert.deepEqual(cursors, [])
  store.requestRoundEvents("conv", "r0")
  await new Promise<void>((resolve) => setImmediate(resolve))
  assert.deepEqual(cursors, ["", "1500"])
  const group = st.roundSlices[0]!.events[1]
  assert.equal(group?.groupedEvents?.length, events.length)
  assert.equal(group?.groupedEvents?.[0]?.id, "tool-0")
})

test("a slow earlier fetch cannot overwrite a newer live patch", async () => {
  const response = Promise.withResolvers<{ events: ReturnType<typeof protoEvent>[] }>()
  const old = protoEvent("tool", "r0", "tool")
  const { store, st } = storeForHistory({
    listRounds: async () => roundWindow(protoEvent("r0", "r0", "user"), [old], 122),
    getRoundEvents: () => response.promise,
  })
  await store.loadConversationInitial("conv", false)
  store.requestRoundEvents("conv", "r0")
  store.mergeLiveEventIntoState(st, store.internEvent(st, create(ConversationEventItemSchema, { ...old, rev: 3n, title: "latest" })), true)
  response.resolve({ events: [old] })
  await new Promise<void>((resolve) => setImmediate(resolve))
  assert.equal(st.expandedRounds.get("r0")?.[0]?.title, "latest")
})

function protoEvent(id: string, roundId: string, kind: string) {
  return create(ConversationEventItemSchema, { id, roundId, kind, title: id, rev: 1n })
}

function roundWindow(leadEvent: ReturnType<typeof protoEvent>, inlineEvents: ReturnType<typeof protoEvent>[], midEventCount = 0) {
  const round = create(RoundSummarySchema, { roundId: leadEvent.id, live: true, leadEvent, inlineEvents, midEventCount })
  return create(ListRoundsResponseSchema, { rounds: [round], running: true, pageMeta: { totalCount: 1n } })
}

function storeForHistory(rpc: Record<string, unknown>) {
  const env = {
    ctx: {},
    isLiveV3: () => true,
    localNodeId: () => "local",
    rpc: () => ({ getConversation: async () => ({ queued: [] }), ...rpc }),
    invalidateDir: () => {},
    invalidateConv: () => {},
    notifyError: (message: string) => assert.fail(message),
  } as unknown as ConversationServiceEnv
  const states = new Map<string, LiveConvState>()
  const store = new RoundWindowStore(env, states, new DirectoryStore(env, states, () => {}))
  return { store, st: store.ensureState("conv", false) }
}

test("RoundWindowStore uses smaller window limit for remote machine conversations", async () => {
  const seenLimits: Array<{ node?: string; limit: number }> = []
  const env = {
    ctx: {} as ConversationServiceEnv["ctx"],
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () =>
      ({
        getConversation: async () => ({ conversation: undefined, queued: [] }),
        listRounds: async (req: { page?: { limit?: number } }, opts?: { headers?: Record<string, string> }) => {
          seenLimits.push({
            node: opts?.headers?.["X-Vantaloom-Node-Id"],
            limit: req.page?.limit ?? 0,
          })
          return { rounds: [], running: false, runStartedAtUnixMs: 0n }
        },
        getRoundEvents: async () => ({ events: [] }),
      }) as unknown as ReturnType<ConversationServiceEnv["rpc"]>,
    localNodeId: () => "local-node",
    invalidateDir: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
  } as unknown as ConversationServiceEnv

  const convStates = new Map<string, LiveConvState>()
  const dirStore = new DirectoryStore(env, convStates, () => {})
  dirStore.upsertDirRecord({ id: "conv-local", title: "Local", tags: [], subscribers: [] })
  dirStore.upsertDirRecord({
    id: "conv-remote",
    title: "Remote",
    machine: "remote-linux-1",
    tags: [],
    subscribers: [],
  })

  const store = new RoundWindowStore(env, convStates, dirStore)
  await store.loadConversationInitial("conv-local", false)
  await store.loadConversationInitial("conv-remote", false)

  assert.deepEqual(seenLimits, [
    { node: undefined, limit: ROUND_WINDOW_LIMIT },
    { node: "remote-linux-1", limit: REMOTE_ROUND_WINDOW_LIMIT },
  ])
})

test("requestTraceEvents loads tail-first with bounded cap and concurrency instead of all 80 rounds", async () => {
  let inflight = 0
  let maxInflight = 0
  const fetchedOrder: string[] = []
  const env = {
    ctx: {} as ConversationServiceEnv["ctx"],
    isLiveV3: () => true,
    connectionLoadPhase: () => "ready" as const,
    rpc: () =>
      ({
        getRoundEvents: async (req: { roundId: string }) => {
          inflight++
          maxInflight = Math.max(maxInflight, inflight)
          fetchedOrder.push(req.roundId)
          await new Promise((r) => setTimeout(r, 5))
          inflight--
          return { events: [] }
        },
      }) as unknown as ReturnType<ConversationServiceEnv["rpc"]>,
    localNodeId: () => "local-node",
    invalidateDir: () => {},
    invalidateConv: () => {},
    notifyError: () => {},
  } as unknown as ConversationServiceEnv

  const convStates = new Map<string, LiveConvState>()
  const dirStore = new DirectoryStore(env, convStates, () => {})
  dirStore.upsertDirRecord({
    id: "conv-remote-big",
    title: "Big Remote",
    machine: "remote-linux-1",
    tags: [],
    subscribers: [],
  })
  dirStore.upsertDirRecord({
    id: "conv-local-big",
    title: "Big Local",
    tags: [],
    subscribers: [],
  })

  const store = new RoundWindowStore(env, convStates, dirStore)
  const remoteSt = store.ensureState("conv-remote-big")
  remoteSt.roundSlices = makeRoundSlices(80)
  store.requestTraceEvents("conv-remote-big")
  await new Promise((r) => setTimeout(r, 80))

  assert.equal(fetchedOrder.length, TRACE_INITIAL_ROUNDS_REMOTE)
  assert.equal(fetchedOrder[0], "r-79")
  assert.ok(maxInflight <= TRACE_FETCH_CONCURRENCY, `maxInflight=${maxInflight}`)

  fetchedOrder.length = 0
  maxInflight = 0
  const localSt = store.ensureState("conv-local-big")
  localSt.roundSlices = makeRoundSlices(80)
  store.requestTraceEvents("conv-local-big")
  await new Promise((r) => setTimeout(r, 120))

  assert.equal(fetchedOrder.length, TRACE_INITIAL_ROUNDS_LOCAL)
  assert.equal(fetchedOrder[0], "r-79")
  assert.ok(maxInflight <= TRACE_FETCH_CONCURRENCY, `maxInflight=${maxInflight}`)
})
