import assert from "node:assert/strict"
import test from "node:test"

import { type RoundIndexEntry, RoundNumbers, type RoundNumbersDeps } from "./round-numbers"

function setup(overrides: Partial<RoundNumbersDeps> = {}) {
  const calls: string[] = []
  const failures: string[] = []
  let changed = 0
  const records = new Map<string, { roundCount?: number }>([["c-a", { roundCount: 3 }]])
  let index: RoundIndexEntry[] = [
    { roundId: "r0", roundIndex: 0 },
    { roundId: "r1", roundIndex: 1 },
    { roundId: "r2", roundIndex: 2 },
  ]
  let fail: Error | null = null
  let now = 1000
  const numbers = new RoundNumbers({
    loaded: () => undefined,
    record: (id) => records.get(id),
    fetchIndex: async (id) => {
      calls.push(id)
      if (fail) throw fail
      return index
    },
    changed: () => {
      changed += 1
    },
    failed: (message) => failures.push(message),
    now: () => now,
    ...overrides,
  })
  return {
    numbers,
    calls,
    failures,
    records,
    changed: () => changed,
    setIndex: (next: RoundIndexEntry[]) => (index = next),
    setFail: (err: Error | null) => (fail = err),
    advance: (ms: number) => (now += ms),
  }
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0))

test("the round number comes from what the frontend has loaded, without a request", () => {
  const s = setup({ loaded: (_id, roundId) => (roundId === "r7" ? 8 : undefined) })
  assert.equal(s.numbers.peek("c-a", "r7"), 8)
  assert.deepEqual(s.calls, [])
})

test("otherwise one index request per session: unknown until it lands, then the number or null", async () => {
  const s = setup()
  assert.equal(s.numbers.peek("c-a", "r1"), undefined)
  assert.equal(s.numbers.peek("c-a", "r2"), undefined)
  await settle()
  assert.deepEqual(s.calls, ["c-a"])
  assert.equal(s.changed(), 1)
  assert.equal(s.numbers.peek("c-a", "r1"), 2)
  assert.equal(s.numbers.peek("c-a", "nope"), null)
  assert.deepEqual(s.calls, ["c-a"])
})

test("a session outside the directory is not asked about", async () => {
  const s = setup()
  assert.equal(s.numbers.peek("c-gone", "r1"), undefined)
  assert.equal(await s.numbers.find("c-gone", "r1"), null)
  assert.deepEqual(s.calls, [])
})

test("a new round count refreshes the index once", async () => {
  const s = setup()
  assert.equal(await s.numbers.find("c-a", "r3"), null)
  s.records.set("c-a", { roundCount: 4 })
  s.setIndex([...[0, 1, 2, 3].map((i) => ({ roundId: `r${i}`, roundIndex: i }))])
  assert.equal(await s.numbers.find("c-a", "r3"), 4)
  assert.equal(s.numbers.peek("c-a", "r3"), 4)
  assert.deepEqual(s.calls, ["c-a", "c-a"])
})

test("a failed background request is reported once and retried after a cool-down; a click gets the error", async () => {
  const s = setup()
  s.setFail(new Error("offline"))
  assert.equal(s.numbers.peek("c-a", "r1"), undefined)
  await settle()
  assert.deepEqual(s.failures, ["offline"])
  assert.equal(s.numbers.peek("c-a", "r1"), undefined)
  await settle()
  assert.deepEqual(s.calls, ["c-a"], "no retry inside the cool-down")
  s.advance(6000)
  s.numbers.peek("c-a", "r1")
  await settle()
  assert.deepEqual(s.calls, ["c-a", "c-a"])
  assert.deepEqual(s.failures, ["offline"], "the same failure streak is reported once")
  await assert.rejects(s.numbers.find("c-a", "r1"), /offline/)
  s.setFail(null)
  assert.equal(await s.numbers.find("c-a", "r1"), 2)
})
