import assert from "node:assert/strict"
import test from "node:test"

import type { ConversationSendOptions } from "../modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"

import { retryFailedRound } from "./retry-failed-round"

function retry(events: AgentConversationFlowEvent[], modelId = "ch_1::m") {
  const calls: { roundId: string; text: string; options: ConversationSendOptions }[] = []
  let noModel = 0
  const ok = retryFailedRound({
    conversationId: "conv-1",
    events,
    modelId,
    modeId: "auto",
    effort: "medium",
    retryRound: (_id, roundId, text, options) => calls.push({ roundId, text, options }),
    onSelectModelRequired: () => (noModel += 1),
  })
  return { ok, calls, noModel }
}

test("重试的是最后一轮本身，带着它的正文和附件，跳过轮内插话", () => {
  const { ok, calls } = retry([
    { id: "u-1", roundId: "u-1", kind: "user", title: "第一句" },
    { id: "a-1", roundId: "u-1", kind: "assistant", title: "第一句回复" },
    {
      id: "u-2",
      roundId: "u-2",
      kind: "user",
      title: "第二句 [pic_1]",
      attachments: [
        {
          kind: "image",
          name: "cat.png",
          mimeType: "image/png",
          label: "pic_1",
          path: "C:/sessions/c1/downloads/123-cat.png",
          totalBytes: 2048,
          width: 400,
          height: 300,
        },
      ],
    },
    { id: "u-2-interj", roundId: "u-2", kind: "user", title: "轮内插话", inRound: true },
    { id: "err-2", roundId: "u-2", kind: "error", title: "proxy connection refused" },
  ])
  assert.equal(ok, true)
  assert.equal(calls.length, 1)
  assert.equal(calls[0]?.roundId, "u-2")
  assert.equal(calls[0]?.text, "第二句 [pic_1]")
  assert.equal(calls[0]?.options.modelId, "ch_1::m")
  assert.deepEqual(
    calls[0]?.options.attachments?.map((a) => a.path),
    ["C:/sessions/c1/downloads/123-cat.png"]
  )
})

test("被提醒叫起来的那一轮失败，重试的是它，不是更早那条用户消息", () => {
  const { calls } = retry([
    { id: "u-1", roundId: "u-1", kind: "user", title: "跑构建" },
    { id: "a-1", roundId: "u-1", kind: "assistant", title: "在后台跑了" },
    { id: "n-1", roundId: "n-1", kind: "system-note", title: "后台命令", detail: "构建完成", wakeAnchor: true },
    { id: "err-1", roundId: "n-1", kind: "error", title: "HTTP 503" },
  ])
  assert.equal(calls[0]?.roundId, "n-1")
})

test("没选模型就不重试", () => {
  const { ok, calls, noModel } = retry([{ id: "u-1", roundId: "u-1", kind: "user", title: "重试试试" }], "   ")
  assert.equal(ok, false)
  assert.equal(noModel, 1)
  assert.equal(calls.length, 0)
})
