import assert from "node:assert/strict"
import test from "node:test"

import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { MESSAGES, NS } from "../i18n"
import { buildRoundGroups } from "./helpers"

registerMessages(NS, MESSAGES)

type Ev = Parameters<typeof buildRoundGroups>[0][number]

function round(n: number): Ev[] {
  return [
    { id: `u${n}`, kind: "user", title: `问题 ${n}`, createdAt: n * 1000 },
    { id: `r${n}`, kind: "read", title: "a.ts", createdAt: n * 1000 + 100 },
    { id: `t${n}`, kind: "tool", title: "ls", createdAt: n * 1000 + 200 },
    { id: `a${n}`, kind: "assistant", title: `回复 ${n}`, createdAt: n * 1000 + 300 },
  ] as Ev[]
}

test("a running round recovers missing early events on expand and deduplicates the inline tail", () => {
  const history: Ev[] = Array.from({ length: 125 }, (_, i) => ({
    id: `t${i}`, kind: "tool", title: `tool ${i}`,
  }))
  const lead: Ev = { id: "live-user", kind: "user", title: "request" }
  const placeholder: Ev = { id: "roundgroup-live-user", kind: "roundgroup", title: "", lazyRoundId: lead.id, lazyInlineHistory: true }
  const inline = history.slice(-120)
  const first = buildRoundGroups([lead, placeholder, ...inline], new Set(), undefined, { running: true })
  const group = first.find((event) => event.kind === "roundgroup")
  assert.equal(group?.lazyRoundId, lead.id)
  assert.equal(group?.lazyPending, true)
  const expanded = buildRoundGroups([lead, { ...placeholder, groupedEvents: history }, ...inline], new Set(), undefined, { running: true })
  const children = expanded.find((event) => event.kind === "roundgroup")?.groupedEvents ?? []
  assert.deepEqual(children.map((event) => event.id), history.map((event) => event.id))
})

test("已结束的轮：事件没变时折叠结果原样复用（对象身份不变），改了哪一轮只重折那一轮", () => {
  const events = [...round(1), ...round(2), ...round(3)]
  const finals = new Set(["a1", "a2", "a3"])
  const first = buildRoundGroups(events, finals)
  const second = buildRoundGroups([...events], finals)
  assert.equal(first.length, second.length)
  first.forEach((event, i) => assert.equal(second[i], event))

  // 改第二轮的一条事件：第二轮重折（新对象），第一、三轮照旧复用。
  const changed = events.map((event) => (event.id === "t2" ? { ...event, title: "ls -la" } : event))
  const third = buildRoundGroups(changed, finals)
  const group = (out: Ev[], id: string) => out.find((event) => event.id === `roundgroup-${id}`)
  assert.equal(group(third, "u1"), group(first, "u1"))
  assert.equal(group(third, "u3"), group(first, "u3"))
  assert.notEqual(group(third, "u2"), group(first, "u2"))
  assert.equal(group(third, "u2")?.groupedEvents?.find((event) => event.id === "t2")?.title, "ls -la")
})

test("懒加载进来的历史轮子事件走传入的显示管线（审批、过滤和主列表一致）", () => {
  const skeleton = {
    id: "lazy-u9",
    kind: "roundgroup",
    title: "",
    lazyRoundId: "u9",
    durationMs: 3000,
    createdAt: 9000,
    groupedEvents: [
      { id: "ap9", kind: "approval", title: "Execute Supervised Command", status: "done", createdAt: 9100 },
      { id: "t9", kind: "tool", title: "ls", createdAt: 9200 },
    ],
  } as Ev
  const events = [
    { id: "u9", kind: "user", title: "问题 9", createdAt: 9000 },
    skeleton,
    { id: "a9", kind: "assistant", title: "回复 9", createdAt: 9300 },
  ] as Ev[]
  const prepareLoaded = (list: readonly Ev[]) => list.filter((event) => event.kind !== "approval")
  const out = buildRoundGroups(events, new Set(["a9"]), undefined, { prepareLoaded })
  const group = out.find((event) => event.kind === "roundgroup")
  assert.deepEqual(
    group?.groupedEvents?.map((event) => event.id),
    ["t9"]
  )
})

test("来信唤醒的历史轮只用一个过程组，来信不阻止首次加载，空结果也能结束加载", () => {
  const mail: Ev = { id: "m", kind: "system-note", title: "来信", noteKind: "mail", wakeAnchor: true }
  const skeleton: Ev = { id: "roundgroup-m", kind: "roundgroup", title: "", lazyRoundId: "m", durationMs: 40000 }
  const reply: Ev = { id: "a", kind: "assistant", title: "完成" }
  const progress: Ev = { id: "p", kind: "assistant", title: "进度" }
  const prepareLoaded = (list: readonly Ev[]) => list.filter((event) => event.kind !== "approval")
  const fold = (patch: Partial<Ev>) => {
    const out = buildRoundGroups([mail, { ...skeleton, ...patch }, reply], new Set(["a"]), undefined, { prepareLoaded })
    assert.deepEqual(out.map((event) => event.id), ["roundgroup-m", "a"])
    const group = out[0]!
    assert.equal(group.roundOwner, mail.id)
    assert.equal(group.lazyRoundId, mail.id)
    assert.equal(group.durationMs, 40000)
    assert.ok(group.title)
    assert.equal(group.groupedEvents?.[0], mail)
    return group
  }
  for (const lazyLoading of [false, true]) {
    const pending = fold({ lazyLoading })
    assert.equal(pending.lazyPending, true)
    assert.deepEqual(pending.groupedEvents, [mail])
  }
  const loaded = fold({ groupedEvents: [{ id: "ap", kind: "approval", title: "审批" }, progress] })
  assert.equal(loaded.lazyPending, false)
  assert.deepEqual(loaded.groupedEvents, [mail, progress])
  const empty = fold({ groupedEvents: [] })
  assert.equal(empty.lazyPending, false)
  assert.deepEqual(empty.groupedEvents, [mail])
})

test("最终回复的位置变了（新的一轮开始、上一轮收尾）也重折", () => {
  const events = [...round(7)]
  const before = buildRoundGroups(events, new Set())
  const after = buildRoundGroups([...events], new Set(["a7"]))
  assert.notDeepEqual(
    before.map((event) => event.kind),
    after.map((event) => event.kind)
  )
})
