import assert from "node:assert/strict"
import test from "node:test"

import { openSessionLink, sessionLinkLabel, type SessionLinkOpenDeps } from "./session-link-model"

type Rec = { id: string; title: string }

function deps(records: Rec[], rounds: Record<string, number | null | Error> = {}) {
  const log: string[] = []
  const d: SessionLinkOpenDeps<Rec> = {
    record: (id) => records.find((r) => r.id === id),
    findRound: async (id, roundId) => {
      log.push(`find ${id}/${roundId}`)
      const n = rounds[roundId]
      if (n instanceof Error) throw n
      return n === undefined ? null : n
    },
    openConversation: (r) => {
      log.push(`open ${r.id}`)
      return r.title !== "复制中"
    },
    requestRoundJump: (id, roundId) => log.push(`jump ${id}/${roundId}`),
    notFound: (what) => log.push(`toast ${what}`),
    failed: (message) => log.push(`error ${message}`),
  }
  return { d, log }
}

test("the label is the session's current title, with the round number once known; a missing session has none", () => {
  const round = (n: number) => `第 ${n} 轮`
  assert.equal(sessionLinkLabel({ title: " 修登录页 " }, undefined, round), "修登录页")
  assert.equal(sessionLinkLabel({ title: "修登录页" }, 3, round), "修登录页 · 第 3 轮")
  assert.equal(sessionLinkLabel({ title: "修登录页" }, undefined, round, "Linux 工作站"), "[Linux 工作站] 修登录页")
  assert.equal(sessionLinkLabel({ title: "修登录页" }, 3, round, "Linux 工作站"), "[Linux 工作站] 修登录页 · 第 3 轮")
  assert.equal(sessionLinkLabel({ title: "修登录页" }, null, round), "修登录页")
  assert.equal(sessionLinkLabel(undefined, 3, round), null)
  assert.equal(sessionLinkLabel({ title: "  " }, 3, round), null)
})

test("clicking a session link opens it like the sidebar does", async () => {
  const { d, log } = deps([{ id: "c-a", title: "甲" }])
  assert.equal(await openSessionLink({ href: "vantaloom://sessions/c-a", conversationId: "c-a" }, d), "opened")
  assert.deepEqual(log, ["open c-a"])
})

test("a round link checks the round, opens the session, then asks the timeline to jump", async () => {
  const { d, log } = deps([{ id: "c-a", title: "甲" }], { r2: 2 })
  const link = { href: "vantaloom://sessions/c-a/rounds/r2", conversationId: "c-a", roundId: "r2" }
  assert.equal(await openSessionLink(link, d), "opened")
  assert.deepEqual(log, ["find c-a/r2", "open c-a", "jump c-a/r2"])
})

test("a missing session or round is a toast and no navigation", async () => {
  const { d, log } = deps([{ id: "c-a", title: "甲" }])
  assert.equal(await openSessionLink({ href: "vantaloom://sessions/c-gone", conversationId: "c-gone" }, d), "session-missing")
  assert.equal(await openSessionLink({ href: "x", conversationId: "c-gone", roundId: "r1" }, d), "session-missing")
  assert.equal(await openSessionLink({ href: "x", conversationId: "c-a", roundId: "r-gone" }, d), "round-missing")
  assert.deepEqual(log, ["toast session", "toast session", "find c-a/r-gone", "toast round"])
})

test("a round lookup that fails says so and does not navigate; a fork still copying is not opened", async () => {
  const { d, log } = deps([{ id: "c-a", title: "甲" }, { id: "c-f", title: "复制中" }], { r1: new Error("offline") })
  assert.equal(await openSessionLink({ href: "x", conversationId: "c-a", roundId: "r1" }, d), "failed")
  assert.equal(await openSessionLink({ href: "x", conversationId: "c-f" }, d), "not-openable")
  assert.deepEqual(log, ["find c-a/r1", "error offline", "open c-f"])
})

test("clicking a machine-qualified deep link lazy-fetches the remote session summary before checking rounds and opening", async () => {
  const { d, log } = deps([], { r3: 3 })
  d.ensureRemoteRecord = async (machineId, id) => {
    log.push(`remote ${machineId}/${id}`)
    return id === "c-remote" ? { id: "c-remote", title: "远端重构" } : null
  }
  assert.equal(
    await openSessionLink(
      {
        href: "vantaloom://machines/node-2/sessions/c-remote/rounds/r3",
        machineId: "node-2",
        conversationId: "c-remote",
        roundId: "r3",
      },
      d
    ),
    "opened"
  )
  assert.equal(
    await openSessionLink(
      {
        href: "vantaloom://machines/node-2/sessions/c-missing",
        machineId: "node-2",
        conversationId: "c-missing",
      },
      d
    ),
    "session-missing"
  )
  assert.deepEqual(log, [
    "remote node-2/c-remote",
    "find c-remote/r3",
    "open c-remote",
    "jump c-remote/r3",
    "remote node-2/c-missing",
    "toast session",
  ])
})
