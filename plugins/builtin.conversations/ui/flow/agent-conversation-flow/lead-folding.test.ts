import assert from "node:assert/strict"
import test from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "../i18n"
import { foldLeads } from "./helpers/lead-folding"
import { toolLineState } from "./helpers/reflection-phase"
import { buildRoundGroups } from "./helpers/round-folding"
import { deriveStatusTail } from "./helpers/status-tail"
import type { AgentConversationFlowEvent } from "./types"

const user: AgentConversationFlowEvent = { id: "u1", kind: "user", title: "跑一下", roundId: "r1" }
const thought = (id: string, detail: string, durationMs?: number): AgentConversationFlowEvent => ({
  id,
  kind: "thought",
  title: "思考",
  detail,
  durationMs,
  roundId: "r1",
})
const command: AgentConversationFlowEvent = {
  id: "t1",
  kind: "tool",
  title: "安装依赖",
  roundId: "r1",
  shellMeta: { command: "pnpm i", purpose: "安装依赖" },
}
const approval = (status: AgentConversationFlowEvent["status"], note?: string): AgentConversationFlowEvent => ({
  id: "a1",
  kind: "approval",
  title: "Execute Supervised Command",
  status,
  roundId: "r1",
  approvalId: "appr-1",
  approval: { id: "appr-1", command: "pnpm i", decisionNote: note },
})

test("foldLeads leaves a list without thoughts or approvals untouched", () => {
  const events = [user, command]
  assert.equal(foldLeads(events), events)
})

test("thoughts right before a call fold into that call's lead", () => {
  const t1 = thought("th1", "先看看", 1200)
  const t2 = thought("th2", "再装依赖", 800)
  const out = foldLeads([user, t1, t2, command])
  assert.deepEqual(out.map((e) => e.id), ["u1", "t1"])
  assert.deepEqual(out[1]!.leadThoughts?.map((e) => e.id), ["th1", "th2"])
  // Same input again → same derived object (row caches key on identity).
  assert.equal(foldLeads([user, t1, t2, command])[1], out[1])
})

test("thoughts not followed by a call merge into one standalone row", () => {
  const reply: AgentConversationFlowEvent = { id: "re1", kind: "assistant", title: "好了", roundId: "r1" }
  const out = foldLeads([user, thought("th1", "a", 1000), thought("th2", "b", 2000), reply])
  assert.deepEqual(out.map((e) => e.id), ["u1", "th1", "re1"])
  assert.equal(out[1]!.thoughtCount, 2)
  assert.equal(out[1]!.durationMs, 3000)
  assert.match(out[1]!.detail ?? "", /a[\s\S]*b/)
})

test("a decided approval disappears and marks the call it approved", () => {
  const out = foldLeads([user, command, approval("done", "别动 main")])
  assert.deepEqual(out.map((e) => e.id), ["u1", "t1"])
  assert.deepEqual(out[1]!.approvalOutcome, { decision: "approved", note: "别动 main" })
})

test("a pending approval is hidden and its call waits instead of running", () => {
  const running: AgentConversationFlowEvent = { ...command, status: "running" }
  const events = [user, running, approval("pending")]
  const out = foldLeads(events)
  assert.deepEqual(out.map((e) => e.id), ["u1", "t1"])
  assert.equal(out[1]!.toolPhase, "approving")
  assert.equal(out[1]!.approvalOutcome, undefined)
  assert.equal(foldLeads(events)[1], out[1])
  // 批准以后回到运行中；没人答就停了的那条照它自己的结果。
  assert.equal(foldLeads([user, running, approval("done")])[1]!.toolPhase, undefined)
  const stopped: AgentConversationFlowEvent = { ...command, status: "failed" }
  assert.equal(foldLeads([user, stopped, approval("pending")])[1], stopped)
})

test("while a call waits for approval nothing says it is running", () => {
  const unregister = registerMessages(NS, MESSAGES)
  setLocale("zh")
  try {
    const events = [user, { ...command, status: "running" as const }, approval("pending")]
    const live = (list: AgentConversationFlowEvent[]) =>
      buildRoundGroups(foldLeads(list), new Set(), undefined, { running: true }).find((e) => e.liveActivity)?.liveActivity
    assert.equal(live(events), "等你批准 pnpm i")
    assert.equal(live([user, events[1]!, approval("done")]), "等待工具状态")
    assert.equal(live([user, { ...events[1]!, toolPhase: "executing" }, approval("done")]), "正在运行 pnpm i")
    // 后面又发了别的调用：还是先写等批准的那条。
    const read: AgentConversationFlowEvent = { id: "rd", kind: "read", title: "a.ts", roundId: "r1", status: "running" }
    assert.equal(live([...events, read]), "等你批准 pnpm i")
    assert.deepEqual(deriveStatusTail(events), { mode: "working", label: "等待工具审批", activity: "working" })
    assert.equal(toolLineState(foldLeads(events)[1]!, true), undefined)
    setLocale("en")
    assert.equal(live(events), "Waiting for your approval: pnpm i")
  } finally {
    setLocale("zh")
    unregister()
  }
})

test("approval and thoughts can both lead the same call", () => {
  const out = foldLeads([user, thought("th1", "要装依赖"), command, approval("failed")])
  assert.deepEqual(out.map((e) => e.id), ["u1", "t1"])
  assert.equal(out[1]!.approvalOutcome?.decision, "rejected")
  assert.equal(out[1]!.leadThoughts?.length, 1)
})
