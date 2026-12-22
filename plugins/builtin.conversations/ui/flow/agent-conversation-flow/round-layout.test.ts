import assert from "node:assert/strict"
import test from "node:test"

import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import type { FlowRoundBlock, FlowRoundLayoutEntry } from "../../modules/conversation-flow/extension-points"
import { MESSAGES, NS } from "../i18n"
import { buildRoundGroups } from "./helpers"
import { layoutRounds, type RoundLayoutCache } from "./round-layout"

registerMessages(NS, MESSAGES, "builtin.conversations")

type Ev = Parameters<typeof buildRoundGroups>[0][number]

const round = (n: number): Ev[] =>
  [
    { id: `u${n}`, kind: "user", title: `问题 ${n}`, createdAt: n * 1000 },
    { id: `t${n}`, kind: "tool", title: "ls", createdAt: n * 1000 + 200 },
    { id: `a${n}`, kind: "assistant", title: `回复 ${n}`, createdAt: n * 1000 + 300 },
  ] as Ev[]

/** 用户要的那个插件：状态放到最后。 */
const statusLast: FlowRoundLayoutEntry = {
  id: "status-last",
  arrange: (blocks) => [...blocks.filter((b) => b.part !== "status"), ...blocks.filter((b) => b.part === "status")],
}
const fail = (id: string, err: unknown) => assert.fail(`${id}: ${String(err)}`)
const kinds = (events: Ev[]) => events.map((event) => event.kind)

test("没有插件登记时原样返回同一个数组", () => {
  const events = buildRoundGroups(round(1), new Set(["a1"]))
  assert.equal(layoutRounds(events, [], new Map(), fail), events)
})

test("「工作中」挪到最后一句话下面：单独一行，过程组标题不再写它", () => {
  const live = buildRoundGroups([...round(1), ...round(2)], new Set(["a1"]), undefined, { running: true })
  const out = layoutRounds(live, [statusLast], new Map(), fail)
  assert.deepEqual(kinds(out), ["user", "roundgroup", "assistant", "roundstatus", "user", "roundgroup", "assistant", "roundstatus"])
  const status = out[7]!
  assert.equal(status.liveRound, true)
  assert.equal(status.liveStartedAt, 2000)
  assert.equal(out[5]!.statusDetached, true)
  assert.equal(out[3]!.liveRound, undefined)
  assert.equal(out[3]!.title, live[1]!.title)
})

test("刚发出去、还没有过程也没有回复：状态行照样在最下面", () => {
  const live = buildRoundGroups(round(1).slice(0, 1), new Set(), undefined, { running: true })
  const out = layoutRounds(live, [statusLast], new Map(), fail)
  assert.deepEqual(kinds(out), ["user", "assistant", "roundstatus"])
  assert.equal(out[2]!.liveStartedAt, 1000)
})

test("状态没被挪动、或跟着过程一起挪：仍画在过程组标题上，不多出一行", () => {
  const events = buildRoundGroups(round(1), new Set(["a1"]))
  const same = layoutRounds(events, [{ id: "noop", arrange: (blocks) => blocks }], new Map(), fail)
  assert.deepEqual(same, events)
  same.forEach((event, i) => assert.equal(event, events[i]))
  const replyFirst: FlowRoundLayoutEntry = {
    id: "reply-first",
    arrange: (blocks) => [...blocks.filter((b) => b.part === "reply"), ...blocks.filter((b) => b.part !== "reply")],
  }
  assert.deepEqual(kinds(layoutRounds(events, [replyFirst], new Map(), fail)), ["user", "assistant", "roundgroup"])
})

test("去掉一块、插进自己的块、几个插件依次处理", () => {
  const events = buildRoundGroups(round(1), new Set(["a1"]))
  const seen: string[] = []
  const hideProcess: FlowRoundLayoutEntry = { id: "hide", arrange: (blocks) => blocks.filter((b) => b.part !== "process" && b.part !== "status") }
  const addNote: FlowRoundLayoutEntry = {
    id: "note",
    arrange: (blocks, info) => {
      seen.push(...blocks.map((b) => b.part), info.id, String(info.live))
      return [...blocks, { part: "event", event: { id: `note-${info.id}`, kind: "plugin:demo", title: "备注" } as Ev }]
    },
  }
  const out = layoutRounds(events, [hideProcess, addNote], new Map(), fail)
  assert.deepEqual(kinds(out), ["user", "assistant", "plugin:demo"])
  assert.deepEqual(seen, ["reply", "u1", "false"])
})

test("插件出错或返回不合法的结果：这一条不生效并报告，其他插件照常", () => {
  const events = buildRoundGroups(round(1), new Set(["a1"]))
  const errors: string[] = []
  const broken: FlowRoundLayoutEntry[] = [
    { id: "throws", arrange: () => { throw new Error("坏了") } },
    { id: "twice", arrange: (blocks) => [...blocks, blocks[0]!] },
    { id: "nothing", arrange: () => undefined as unknown as FlowRoundBlock[] },
  ]
  const out = layoutRounds(events, [...broken, statusLast], new Map(), (id) => void errors.push(id))
  assert.deepEqual(errors, ["throws", "twice", "nothing"])
  assert.deepEqual(kinds(out), ["user", "roundgroup", "assistant", "roundstatus"])
})

test("没变的轮给回同一批对象；换了插件才重排；被来信叫醒的一轮自成一轮", () => {
  const cache: RoundLayoutCache = new Map()
  const mail = { id: "m2", kind: "system-note", noteKind: "mail", wakeAnchor: true, title: "来信", createdAt: 2000 } as Ev
  const source = [...round(1), mail, ...round(2).slice(1)]
  const finals = new Set(["a1", "a2"])
  const first = layoutRounds(buildRoundGroups(source, finals), [statusLast], cache, fail)
  assert.deepEqual(kinds(first), ["user", "roundgroup", "assistant", "roundstatus", "roundgroup", "assistant", "roundstatus"])
  const second = layoutRounds(buildRoundGroups([...source], finals), [statusLast], cache, fail)
  second.forEach((event, i) => assert.equal(event, first[i]))
  layoutRounds(buildRoundGroups(source.slice(0, 3), finals), [statusLast], cache, fail)
  assert.deepEqual([...cache.keys()], ["u1"])
})
