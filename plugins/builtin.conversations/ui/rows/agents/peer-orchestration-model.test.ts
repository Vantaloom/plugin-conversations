import assert from "node:assert/strict"
import { test } from "node:test"

import { peerHintKeys, peerLabelKey, peerOrchestrationOf } from "./peer-orchestration-model"

const ev = (orchestration: unknown) => ({ id: "e1", kind: "agent", title: "", orchestration }) as never

test("后端 payload 的 orchestration 读成这一行的数据，不认识的形状不接", () => {
  assert.deepEqual(
    peerOrchestrationOf(ev({ action: "send", peerConversationId: "conv-a", message: "## 你好", notify: true, delivery: "woke" })),
    { action: "send", peerConversationId: "conv-a", message: "## 你好", notify: true, delivery: "woke" }
  )
  assert.deepEqual(peerOrchestrationOf(ev({ action: "whoami" })), { action: "whoami" })
  assert.equal(peerOrchestrationOf(ev({ action: "spawn" })), null)
  assert.equal(peerOrchestrationOf(ev(undefined)), null)
  assert.deepEqual(peerOrchestrationOf(ev({ action: "send", delivery: "lost" })), { action: "send" })
})

test("L55 改会话的四个工具也是同伴行：没给对方的 fork / 改名说的是自己", () => {
  const fork = peerOrchestrationOf(ev({ action: "fork", title: "方案 B" }))!
  assert.deepEqual(fork, { action: "fork", title: "方案 B" })
  assert.equal(peerLabelKey(fork), "orch.forkSelf")
  assert.equal(peerLabelKey(peerOrchestrationOf(ev({ action: "fork", peerConversationId: "conv-a" }))!), "orch.fork")
  assert.equal(peerLabelKey(peerOrchestrationOf(ev({ action: "rename", title: "新名字" }))!), "orch.renameSelf")
  assert.equal(peerLabelKey(peerOrchestrationOf(ev({ action: "rename", peerConversationId: "conv-b", title: "x" }))!), "orch.rename")
  const created = peerOrchestrationOf(ev({ action: "create", peerConversationId: "conv-new", message: "开始", notify: true, delivery: "woke" }))!
  assert.equal(peerLabelKey(created), "orch.create")
  assert.deepEqual(peerHintKeys(created), ["orch.woke", "orch.awaitReply"])
  assert.equal(peerLabelKey(peerOrchestrationOf(ev({ action: "unarchive", peerConversationId: "conv-c" }))!), "orch.unarchive")
})

test("行尾小字：交付结果在前，要了回音再加一个", () => {
  assert.deepEqual(peerHintKeys({ action: "send", delivery: "next_step", notify: true }), ["orch.delivered", "orch.awaitReply"])
  assert.deepEqual(peerHintKeys({ action: "send", delivery: "held" }), ["orch.held"])
  assert.deepEqual(peerHintKeys({ action: "send", delivery: "held", notify: true }), ["orch.held"])
  assert.deepEqual(peerHintKeys({ action: "subscribe", notify: true }), ["orch.awaitReply"])
})
