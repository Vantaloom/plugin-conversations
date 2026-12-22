// 回退上下文 / 截断与时间轴（12-17 用户报：回退后被截的轮留在时间轴上、成了空白，悬停报「找不到这一轮」）：
// 截断时刻度立刻截掉；截断在后端做完之前不加载索引；截断前发出的加载拿到结果也作废。

import assert from "node:assert/strict"
import test from "node:test"

import { cutTimelineTicks } from "./fork-recovery-client"
import type { ConversationServiceEnv, LiveConvState } from "./proto-mappers"
import type { RoundWindowStore } from "./round-window-store"
import { TimelineLoader } from "./timeline-loader"

const ticks = (...ids: string[]) => ids.map((id) => ({ id }))

test("截断：刻度截到这一轮（含 / 不含这一轮），找不到这一轮就清空等重新加载", () => {
  assert.deepEqual(cutTimelineTicks(ticks("a", "b", "c", "d"), "c", true), ticks("a", "b"))
  assert.deepEqual(cutTimelineTicks(ticks("a", "b", "c", "d"), "c", false), ticks("a", "b", "c"))
  assert.equal(cutTimelineTicks(ticks("a", "b"), "zz", true), null)
  assert.equal(cutTimelineTicks(null, "a", true), null)
})

function rpcTick(roundId: string) {
  return { roundId, startedAtUnixMs: 1n, volume: 1n }
}

function setup(state: Partial<LiveConvState>) {
  const convStates = new Map<string, LiveConvState>()
  const st = {
    record: { machine: "local" },
    status: "ready",
    totalRounds: 4,
    roundSlices: [],
    timelineTicks: null,
    timelineLoaded: false,
    timelineLoading: false,
    ...state,
  } as unknown as LiveConvState
  convStates.set("c-1", st)
  let release: (rounds: ReturnType<typeof rpcTick>[]) => void = () => {}
  let calls = 0
  const env = {
    isLiveV3: () => true,
    rpc: () => ({
      getTimelineIndex: () => {
        calls += 1
        return new Promise((resolve) => {
          release = (rounds) => resolve({ rounds })
        })
      },
    }),
    invalidateConv: () => {},
    notifyError: () => {},
  } as unknown as ConversationServiceEnv
  const roundStore = {
    isRecentlyDeleted: () => false,
    ensureState: () => st,
  } as unknown as RoundWindowStore
  const loader = new TimelineLoader(env, convStates, roundStore)
  return { st, loader, release: (r: ReturnType<typeof rpcTick>[]) => release(r), calls: () => calls }
}

test("截断前发出的索引加载，拿到结果时会话已被截断：丢掉，不把被截的轮写回时间轴", async () => {
  const { st, loader, release } = setup({})
  const loading = loader.loadTimeline("c-1")
  // 截断发生（fork-recovery-client 的 cutAfterRound 做的事）
  st.timelineGen = (st.timelineGen ?? 0) + 1
  st.timelineCutPending = true
  st.timelineTicks = null
  release([rpcTick("a"), rpcTick("b"), rpcTick("c"), rpcTick("d")])
  await loading
  assert.equal(st.timelineTicks, null)
  assert.equal(st.timelineLoaded, false)
})

test("截断在后端做完之前不加载索引；做完后照常加载", async () => {
  const { st, loader, release, calls } = setup({ timelineCutPending: true })
  assert.equal(loader.timeline("c-1"), null)
  await loader.loadTimeline("c-1")
  assert.equal(calls(), 0)
  st.timelineCutPending = false
  const loading = loader.loadTimeline("c-1")
  release([rpcTick("a"), rpcTick("b")])
  await loading
  assert.deepEqual(
    st.timelineTicks?.map((t) => t.id),
    ["a", "b"]
  )
  assert.equal(st.timelineLoaded, true)
})
