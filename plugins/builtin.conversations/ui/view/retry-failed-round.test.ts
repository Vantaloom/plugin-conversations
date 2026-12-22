import assert from "node:assert/strict"
import test from "node:test"

import type { SendAttachment } from "../modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"

import { retryFailedRound } from "./retry-failed-round"

test("retryFailedRound: rolls back failed trailing round before re-sending text and attachments", async () => {
  const calls: string[] = []
  let sentPayload = null as { text: string; attachments?: SendAttachment[]; modelId: string } | null

  const events: AgentConversationFlowEvent[] = [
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
  ]

  const ok = await retryFailedRound({
    conversationId: "conv-1",
    events,
    modelId: "ch_1::deepseek-v4.1-flash-1017",
    modeId: "auto",
    effort: "medium",
    rollbackContext: async (cid, rid) => {
      calls.push(`rollback:${cid}:${rid}`)
    },
    send: (cid, text, opts) => {
      calls.push(`send:${cid}`)
      sentPayload = { text, attachments: opts.attachments, modelId: opts.modelId }
    },
    onSelectModelRequired: () => calls.push("no-model"),
    onRollbackFailed: () => calls.push("rollback-err"),
    onRetried: () => calls.push("retried"),
  })

  assert.equal(ok, true)
  assert.deepEqual(calls, ["rollback:conv-1:u-2", "send:conv-1", "retried"])
  assert.equal(sentPayload?.text, "第二句 [pic_1]")
  assert.equal(sentPayload?.attachments?.length, 1)
  assert.equal(sentPayload?.attachments?.[0]?.path, "C:/sessions/c1/downloads/123-cat.png")
})

test("retryFailedRound: aborts without stacking duplicate round when model is missing or rollback fails", async () => {
  const events: AgentConversationFlowEvent[] = [
    { id: "u-1", roundId: "u-1", kind: "user", title: "重试试试" },
    { id: "err-1", roundId: "u-1", kind: "error", title: "network timeout" },
  ]

  let rollbacks = 0
  let sends = 0
  let noModel = 0
  let rollbackErrs = 0

  const missingModelOk = await retryFailedRound({
    conversationId: "conv-1",
    events,
    modelId: "   ",
    modeId: "auto",
    rollbackContext: async () => {
      rollbacks++
    },
    send: () => {
      sends++
    },
    onSelectModelRequired: () => {
      noModel++
    },
    onRollbackFailed: () => {
      rollbackErrs++
    },
  })
  assert.equal(missingModelOk, false)
  assert.equal(noModel, 1)
  assert.equal(rollbacks, 0)
  assert.equal(sends, 0)

  const failedRollbackOk = await retryFailedRound({
    conversationId: "conv-1",
    events,
    modelId: "ch_1::model",
    modeId: "auto",
    rollbackContext: async () => {
      rollbacks++
      throw new Error("busy")
    },
    send: () => {
      sends++
    },
    onSelectModelRequired: () => {
      noModel++
    },
    onRollbackFailed: () => {
      rollbackErrs++
    },
  })
  assert.equal(failedRollbackOk, false)
  assert.equal(rollbacks, 1)
  assert.equal(rollbackErrs, 1)
  assert.equal(sends, 0)
})
