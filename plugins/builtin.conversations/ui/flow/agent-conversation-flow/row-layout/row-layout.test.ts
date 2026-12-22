// 一行的高度怎么由各部分加起来（用户气泡的收起 / 展开、回复的消息头、算不了的退回 undefined）。量尺是假的：每个字
// 10px、宽度够就不折——折几行由 pretext 管（stress.mjs 的 heights 一项逐行对照真实 DOM），这里只钉加法。

import assert from "node:assert/strict"
import test from "node:test"

import type { AgentConversationFlowEvent } from "../types"
import { CSS_LINE_METRICS } from "./line-metrics"
import { rowLayoutHeight, type RowLayoutContext } from "./row-layout"
import type { InlineRun, TextMeasurer } from "./types"

const FAKE: TextMeasurer = {
  lineCount: (runs: readonly InlineRun[], max: number, preWrap?: boolean) => {
    let lines = 0
    for (const run of runs) {
      if (!("text" in run)) continue
      const parts = preWrap ? run.text.replace(/\n$/, "").split("\n") : [run.text]
      for (const part of parts) lines += Math.max(1, Math.ceil((Array.from(part).length * 10) / max))
    }
    return lines
  },
  naturalWidth: (runs) => runs.reduce((sum, run) => sum + ("text" in run ? Array.from(run.text).length * 10 : run.box), 0),
}

const open = new Set<string>()
const ctx: RowLayoutContext = {
  width: 600,
  header: true,
  hasDeliverable: false,
  measurer: FAKE,
  metrics: CSS_LINE_METRICS,
  isOpen: (key) => (open.has(key) ? true : undefined),
}
const user = (id: string, title: string) => ({ id, kind: "user", title }) as AgentConversationFlowEvent
const LINE = CSS_LINE_METRICS.user

test("用户消息：上下 3 + 气泡（外边距 3/2、内边距 9×2）+ 字 + 底下让出的 24", () => {
  assert.equal(rowLayoutHeight("user", user("u1", "你好"), ctx)?.height, 3 + 23 + LINE + 3 + 24)
  assert.equal(rowLayoutHeight("user", user("u2", "一\n二\n三"), ctx)?.height, 3 + 23 + 3 * LINE + 3 + 24)
})

test("用户消息：超出收起高度一截才收起（211 + 「展开全文」那一行）；展开了按全文算", () => {
  const long = user("u3", Array.from({ length: 40 }, (_, i) => `第 ${i} 行`).join("\n"))
  const collapsed = rowLayoutHeight("user", long, ctx)!.height
  assert.equal(collapsed, 3 + 23 + 211 + CSS_LINE_METRICS.userToggle + 3 + 24)
  open.add("u3:full")
  assert.equal(rowLayoutHeight("user", long, ctx)!.height, 3 + 23 + 40 * LINE + CSS_LINE_METRICS.userToggle + 3 + 24)
  open.delete("u3:full")
  // 只多一两行的不收（不到 211 + 54）。
  const slightly = user("u4", Array.from({ length: 13 }, () => "行").join("\n"))
  assert.equal(rowLayoutHeight("user", slightly, ctx)!.height, 3 + 23 + 13 * LINE + 3 + 24)
})

test("回复（带消息头）：上 3 + 名字行 20 + 正文（上外边距 4、段后 8）+ 下 3", () => {
  const reply = { id: "a1", kind: "assistant", title: "好的" } as AgentConversationFlowEvent
  assert.equal(rowLayoutHeight("reply", reply, ctx)?.height, 3 + 20 + 4 + CSS_LINE_METRICS.body + 8 + 3)
  assert.equal(rowLayoutHeight("reply-empty", reply, ctx)?.height, 0)
})

test("算不了的退回 undefined：流式中的回复、没有消息头、附件 / 设计变更单、插件换掉的画法、宽度未知", () => {
  const reply = { id: "a2", kind: "assistant", title: "x", isStreaming: true } as AgentConversationFlowEvent
  assert.equal(rowLayoutHeight("reply", reply, ctx), undefined)
  assert.equal(rowLayoutHeight("reply", { ...reply, isStreaming: false }, { ...ctx, header: false }), undefined)
  assert.equal(rowLayoutHeight("user", { ...user("u5", "看图"), attachments: [{ kind: "image", name: "a.png" }] } as AgentConversationFlowEvent, ctx), undefined)
  assert.equal(rowLayoutHeight("some-plugin-row", user("u6", "x"), ctx), undefined)
  assert.equal(rowLayoutHeight("user", user("u7", "x"), { ...ctx, width: 0 }), undefined)
})

test("提示词里有 token（@文件、/命令）按原文宽度近似，标成不精确", () => {
  assert.equal(rowLayoutHeight("user", user("u8", "看看 @src/a.ts 再说"), ctx)?.exact, false)
  assert.equal(rowLayoutHeight("user", user("u9", "普通的一句话"), ctx)?.exact, true)
})

test("产物卡片行：上下 3 + 卡片块（上下内边距 4 + 每行最高的卡 + 行间 8）", () => {
  const row = {
    id: "artifacts:u1",
    kind: "artifacts",
    title: "",
    artifacts: [
      { id: "a", name: "a.md", kind: "report", updatedAt: 1 },
      { id: "b", name: "b.png", kind: "image", width: 300, height: 150, updatedAt: 2 },
    ],
  } as AgentConversationFlowEvent
  assert.deepEqual(rowLayoutHeight("artifacts", row, ctx), { height: 3 + 4 + 144 + 4 + 3, exact: true })
  // 窄到一行放不下两张：两行。
  assert.deepEqual(rowLayoutHeight("artifacts", row, { ...ctx, width: 200 }), { height: 3 + 4 + 92 + 8 + 144 + 4 + 3, exact: true })
})
