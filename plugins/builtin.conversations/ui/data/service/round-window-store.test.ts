import assert from "node:assert/strict"
import test from "node:test"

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
