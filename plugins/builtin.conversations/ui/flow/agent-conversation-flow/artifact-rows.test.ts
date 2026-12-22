// 产物卡片行挂在哪一轮的最后、同一轮没变时是不是同一个对象（L68 第 3、7、16 条）。

import assert from "node:assert/strict"
import test from "node:test"

import { type ArtifactRowCache, withArtifactRows } from "./artifact-rows"
import type { AgentConversationFlowEvent, FlowArtifact } from "./types"

const ev = (id: string, kind: string, roundId?: string, extra: Partial<AgentConversationFlowEvent> = {}) =>
  ({ id, kind, title: id, roundId, ...extra }) as AgentConversationFlowEvent
const art = (id: string, roundId: string | undefined, updatedAt: number, name = `${id}.md`): FlowArtifact => ({
  id, name, kind: "report", roundId, updatedAt,
})

const events = [
  ev("u1", "user", "u1"),
  ev("g1", "roundgroup", undefined, { groupedEvents: [ev("t1", "tool", "u1")] }),
  ev("a1", "assistant", "u1"),
  ev("u2", "user", "u2"),
  ev("a2", "assistant", "u2"),
]

test("产物挂在它那一轮的最后一行后面，按交付顺序；没有轮的、轮不在眼前的不画", () => {
  const cache: ArtifactRowCache = new Map()
  const out = withArtifactRows(events, [art("x", "u1", 20), art("y", "u1", 10), art("z", undefined, 5), art("w", "u9", 1)], cache)
  assert.deepEqual(out.map((e) => e.id), ["u1", "g1", "a1", "artifacts:u1", "u2", "a2"])
  const row = out[3]!
  assert.equal(row.kind, "artifacts")
  assert.deepEqual(row.artifacts?.map((a) => a.id), ["y", "x"])
})

test("轮里只有组时也认（组里子事件的 round id）", () => {
  const out = withArtifactRows([ev("g", "roundgroup", undefined, { groupedEvents: [ev("t", "tool", "r1")] })], [art("x", "r1", 1)], new Map())
  assert.deepEqual(out.map((e) => e.id), ["g", "artifacts:r1"])
})

test("产物没变：卡片行还是同一个对象；新版本 / 新产物：换新对象；没有产物：原数组", () => {
  const cache: ArtifactRowCache = new Map()
  const first = withArtifactRows(events, [art("x", "u2", 1)], cache)
  // 台账重新拉一遍（对象都是新的，内容一样）。
  const again = withArtifactRows(events, [art("x", "u2", 1)], cache)
  assert.equal(again[again.length - 1], first[first.length - 1])
  const newer = withArtifactRows(events, [art("x", "u2", 2)], cache)
  assert.notEqual(newer[newer.length - 1], first[first.length - 1])
  assert.equal(withArtifactRows(events, [], cache), events)
})
