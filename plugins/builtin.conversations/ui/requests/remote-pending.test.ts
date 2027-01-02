import assert from "node:assert/strict"
import { test } from "node:test"

import type { ConversationRecord } from "../modules/conversation-data/api"
import type { PendingEvent } from "../modules/input-requests/extension-points"
import { RemotePendingLists } from "./remote-pending"

const waiting = [{ id: "conv-r", machine: "node-2", running: true, pendingApproval: true }] as unknown as ConversationRecord[]
const card = { conversationId: "conv-r", event: { id: "ev-1" } } as unknown as PendingEvent

/** 一台远端机器：前几次拉不到，之后给出一条在等的审批。 */
function remoteMachine(failures: number) {
  const seen = { pulls: 0, errors: 0, changes: 0 }
  const lists = new RemotePendingLists(
    async () => {
      if (++seen.pulls <= failures) throw new Error("offline")
      return [card]
    },
    () => seen.changes++,
    () => seen.errors++
  )
  return { lists, seen }
}

const settle = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

test("连续提问只接收当前轮的清单，等待标志没变也能换题", async () => {
  const pulls: Array<(events: PendingEvent[]) => void> = []
  const lists = new RemotePendingLists(
    () => new Promise((resolve) => pulls.push(resolve)),
    () => {},
    (err) => assert.fail(String(err))
  )
  lists.sync(waiting)
  lists.sync([])
  lists.sync(waiting)
  const current = { ...card, event: { ...card.event, id: "ev-2" } }
  pulls[1]!([current])
  await settle()
  pulls[0]!([card])
  await settle()
  assert.deepEqual(lists.events(), [current])
  lists.sync(waiting.map((r) => ({ ...r, updatedAt: 123 })))
  pulls[2]!([])
  await settle()
  assert.deepEqual(lists.events(), [])
})

test("拉不到就隔一会再拉，直到拿到，只报一次错", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] })
  const { lists, seen } = remoteMachine(2)
  lists.sync(waiting)
  await settle()
  lists.sync(waiting) // 没有变化：不另外多拉
  for (const ms of [2_000, 4_000, 60_000]) {
    t.mock.timers.tick(ms)
    await settle()
  }
  assert.deepEqual(seen, { pulls: 3, errors: 1, changes: 1 })
  assert.deepEqual(lists.events(), [card])
  lists.sync([])
  assert.deepEqual(lists.events(), [])
})

test("那台机器不再等待，或停用后，不再拉", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] })
  for (const end of [(l: RemotePendingLists) => l.sync([]), (l: RemotePendingLists) => l.stop()]) {
    const { lists, seen } = remoteMachine(99)
    lists.sync(waiting)
    await settle()
    end(lists)
    t.mock.timers.tick(60_000)
    await settle()
    assert.equal(seen.pulls, 1)
  }
})
