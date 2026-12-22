import assert from "node:assert/strict"
import test from "node:test"

import { createCommandApprovalSource } from "./command-approval-source"
import { decodePendingTopic, remoteWaitingKey } from "./pending-wire"
import { ancestorsOf, isDescendantOf, rootConversationOf, selectPendingRequests } from "./pending-select"

// The topic payload is protojson of PendingUserInputs (camelCase, int64 as string).
const topic = {
  inputs: [
    {
      conversationId: "child",
      eventId: "ev-ap-child-1",
      kind: "approval",
      title: "Bash",
      status: "pending",
      payloadJson: JSON.stringify({ approvalId: "ap-child-1", approval: { id: "ap-child-1", command: "git push", purpose: "推送", acpKind: "execute" } }),
      createdAtUnixMs: "1700000000000",
    },
    {
      conversationId: "root",
      eventId: "ev-ap-root-2",
      kind: "approval",
      title: "ExitPlanMode",
      status: "pending",
      payloadJson: JSON.stringify({ approvalId: "ap-root-2", approval: { id: "ap-root-2", summary: "执行计划", acpKind: "switch_mode" } }),
      createdAtUnixMs: "1700000001000",
    },
  ],
}

test("a topic snapshot becomes conversation events the approval source picks, across conversations", () => {
  const events = decodePendingTopic(topic)
  assert.equal(events.length, 2)
  assert.equal(events[0]!.event.id, "ev-ap-child-1")
  assert.equal(events[0]!.event.createdAt, 1700000000000)

  const decided: string[] = []
  const source = createCommandApprovalSource((conv, id, decision) => decided.push(`${conv}:${id}:${decision}`))
  const pending = selectPendingRequests(events, [source])
  assert.deepEqual(
    pending.map((p) => [p.conversationId, p.key, p.request.body]),
    [
      ["child", "command-approval:ev-ap-child-1", "git push"],
      ["root", "command-approval:ev-ap-root-2", "执行计划"],
    ]
  )
  // Plan confirmations are approvals, described as such.
  const plan = source.describe!(pending[1]!.request)
  const cmd = source.describe!(pending[0]!.request)
  assert.notEqual(plan.status, cmd.status)
  assert.equal(cmd.summary, "git push")
  // The plan card never shows the agent's tool name (Claude Code's ExitPlanMode) as its caption.
  assert.notEqual(pending[1]!.request.caption, "ExitPlanMode")
  assert.equal(plan.summary, "执行计划")

  // Deciding goes to the conversation the request lives in.
  source.decide({ conversationId: pending[0]!.conversationId, request: pending[0]!.request, decision: "approve", note: "" })
  assert.deepEqual(decided, ["child:ap-child-1:approve"])
})

test("a retracted topic (plugin gone) means nothing waits; unknown fields are tolerated", () => {
  assert.deepEqual(decodePendingTopic(undefined), [])
  assert.deepEqual(decodePendingTopic(null), [])
  assert.equal(decodePendingTopic({ inputs: [], later: 1 }).length, 0)
})

test("sub-agent ancestry: descendants at any depth, root conversation, cycles don't hang", () => {
  const parentOf = new Map<string, string | undefined>([
    ["root", undefined],
    ["child", "root"],
    ["grand", "child"],
    ["loop-a", "loop-b"],
    ["loop-b", "loop-a"],
  ])
  assert.equal(isDescendantOf("grand", "root", parentOf), true)
  assert.equal(isDescendantOf("root", "root", parentOf), false)
  assert.equal(isDescendantOf("loop-a", "root", parentOf), false)
  assert.equal(rootConversationOf("grand", parentOf), "root")
  assert.deepEqual(ancestorsOf("grand", parentOf), ["child", "root"])
  assert.equal(typeof rootConversationOf("loop-a", parentOf), "string")
})

test("remote machines are pulled only when their waiting conversations change", () => {
  const key = remoteWaitingKey([
    { id: "a", title: "", machine: "m1", running: true, pendingApproval: true },
    { id: "b", title: "", machine: "m1", running: false, pendingApproval: true },
    { id: "c", title: "", running: true, pendingApproval: true },
  ])
  assert.deepEqual([...key.entries()], [["m1", "a"]])
})
