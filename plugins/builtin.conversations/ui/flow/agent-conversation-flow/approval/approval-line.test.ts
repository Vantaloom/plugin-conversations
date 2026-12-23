import assert from "node:assert/strict"
import test from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "../../i18n"
import type { AgentConversationFlowEvent } from "../types/event-types"
import type { AgentConversationFlowApprovalTrail } from "../types/tool-and-approval-meta"
import { approvalLine, hasApprovalDetail, hasApprovalLine } from "./approval-line"

registerMessages(NS, MESSAGES)
setLocale("zh")

const command = (approvalTrail?: AgentConversationFlowApprovalTrail): AgentConversationFlowEvent => ({
  id: "tc-1", kind: "tool", title: "git push", shellMeta: { command: "git push" }, approvalTrail,
})
const line = (trail?: AgentConversationFlowApprovalTrail) => approvalLine(command(trail))

test("跑完的命令一定有一行；还没有结果的、不是命令的没有", () => {
  assert.equal(hasApprovalLine(command(), false), true)
  assert.equal(line().text, "没有审批记录")
  assert.equal(approvalLine(command(), true).text, "等你批准")
  assert.equal(hasApprovalLine(command(), true), false)
  assert.equal(hasApprovalLine(command({ source: "unrestricted", outcome: "executed" }), true), true)
  const event = (shellMeta?: AgentConversationFlowEvent["shellMeta"]): AgentConversationFlowEvent => ({ id: "a", kind: "tool", title: "x", shellMeta })
  assert.equal(hasApprovalLine(event(), false), false)
  assert.equal(hasApprovalLine(event({ command: "npm test", processAction: "output" }), false), false)
  assert.equal(hasApprovalLine(event({ processAction: "input", input: "y" }), false), true)
  // 不是命令、但走过审批的调用（装的 MCP 工具）也写。
  assert.equal(hasApprovalLine({ ...event(), approvalTrail: { source: "granted", outcome: "executed" } }, false), true)
})

test("没经过自动审批的写明为什么放行，或谁拒绝的", () => {
  const texts = {
    unrestricted: "危险模式，直接放行",
    allowlist: "白名单放行",
    granted: "之前选过始终允许，放行",
    agentAuto: "由智能体自己审查",
    agentSelf: "智能体没有请求审批",
    policy: "放行 · 默认策略",
  }
  for (const [source, text] of Object.entries(texts)) assert.deepEqual(line({ source, outcome: "executed" }), { text, rejected: false })
  assert.deepEqual(line({ source: "rule", outcome: "refused", note: "no-push" }), { text: "拒绝 · 策略规则 no-push", rejected: true })
  assert.deepEqual(line({ source: "user", outcome: "rejected", note: "先别推" }), { text: "你拒绝 · 附言：先别推", rejected: true })
  assert.equal(line({ source: "user", outcome: "executed" }).text, "你批准")
  assert.equal(line({ source: "timeout", outcome: "executed" }).text, "到点放行")
  assert.equal(line({ source: "user", outcome: "stopped" }).text, "没等到决定，运行就停了")
})

test("自动审批没答上来、记录读不出来都写原因", () => {
  assert.equal(line({ source: "gate", outcome: "refused", gateError: "plugin stopped" }).text, "拒绝 · 自动审批没答上来：plugin stopped")
  assert.equal(line({ source: "user", outcome: "executed", gateError: "plugin stopped" }).text, "你批准 · 自动审批没答上来：plugin stopped")
  assert.equal(line({ source: "unreadable", outcome: "", note: "illegal base64" }).text, "审批经过读不出来：illegal base64")
})

const gate = (record: AgentConversationFlowApprovalTrail["record"], outcome = "executed") => line({ source: "gate", outcome, record })

test("次序：结果、风险因素、JEV、危险反思、理由、等了多久", () => {
  const scores = [{ domain: "malicious_code", probability: 0.03 }, { domain: "dangerous_operation", probability: 0.12 }]
  assert.equal(gate({ gate: "autoScreened", decidedBy: "jev", jevMs: 240, scores, reason: "一般命令" }).text, "放行 · 一般命令 · JEV 没发现风险 危险操作 12% 240ms")
  assert.equal(
    gate({
      gate: "selfReflection", decidedBy: "self", jevMs: 1200, semanticHigh: true, riskFactors: ["force_flag", "git_destructive", "semantic_dangerous_operation"],
      scores: [{ domain: "dangerous_operation", probability: 0.91 }], reflectionVerdict: "cancel", reflectionMs: 6200, decisionNote: "会覆盖远端",
      reason: "命令含风险因素；语义护栏判定存在风险",
    }, "rejected").text,
    "拒绝 · 强制标志、Git 破坏性操作 · JEV 高风险 危险操作 91% 1.2s · 危险反思取消 6.2s · 理由：会覆盖远端"
  )
  assert.equal(
    gate({ gate: "human", decidedBy: "user", riskFactors: ["force_flag"], reason: "远端：命令含风险因素；删除会删 3 项", decisionNote: "推吧", humanMs: 12_000, jevAbsentReason: "paused" }).text,
    "你批准 · 远端：强制标志；删除会删 3 项 · JEV 暂停中 · 附言：推吧 · 等了 12s"
  )
})

test("JEV 没配置只写未配置；问了没答上来的写用时和报错；代打分写明是代打", () => {
  const absent = (jevAbsentReason: string, jevMs = 1) => gate({ gate: "none", decidedBy: "mechanical", reason: "一般命令", jevAbsentReason, jevMs }).text
  assert.equal(absent("unconfigured: channel_unset"), "放行 · 一般命令 · 无需复查 · JEV 未配置")
  assert.equal(absent("paused"), "放行 · 一般命令 · 无需复查 · JEV 暂停中")
  assert.equal(absent("timeout: context deadline exceeded", 8000), "放行 · 一般命令 · 无需复查 · JEV 超时 8.0s：context deadline exceeded")
  assert.equal(absent("error: HTTP 500: upstream", 0), "放行 · 一般命令 · 无需复查 · JEV 出错：HTTP 500: upstream")
  const standIn = { gate: "autoScreen", jevAbsentReason: "timeout", jevMs: 8000, judgeMs: 3400 }
  assert.equal(
    gate({ ...standIn, decidedBy: "approvalModel", semanticSource: "approvalModel", scores: [{ domain: "dangerous_operation", probability: 0.2 }] }).text,
    "放行 · JEV 超时 8.0s · 审批模型代打分 没发现风险 危险操作 20% · 审批模型用时 3.4s"
  )
  assert.equal(
    gate({ ...standIn, decidedBy: "ai", riskFactors: ["force_flag"], reason: "命令含风险因素；审批模型代替 jev 打分没有给出结论（HTTP 429（限流））" }).text,
    "放行 · 强制标志 · JEV 超时 8.0s · 审批模型代打分没有结论：HTTP 429（限流） · 审批模型用时 3.4s"
  )
})

test("反思没有结论：写给用户看的原因，或照原文的报错；后面是到点放行还是用户点的", () => {
  const record = {
    gate: "dangerWindow", riskFactors: ["force_flag"], reflectionVerdict: "undecided: called_tool", reflectionMs: 56, humanMs: 30_000,
    reason: "命令含风险因素；危险反思没有结论：它去调用了工具，没有回答", decisionNote: "安全护栏窗口：超时自动放行", jevAbsentReason: "unconfigured: channel_unset", jevMs: 1,
  }
  assert.equal(gate({ ...record, decidedBy: "timeout" }).text, "到点放行 · 强制标志 · JEV 未配置 · 危险反思没有结论 56ms：它去调用了工具，没有回答 · 等了 30s")
  assert.equal(
    gate({ ...record, reflectionVerdict: "undecided: HTTP 500: upstream", decidedBy: "user", decisionNote: "" }, "rejected").text,
    "你拒绝 · 强制标志 · JEV 未配置 · 危险反思没有结论 56ms：HTTP 500: upstream · 等了 30s"
  )
  assert.equal(gate({ decidedBy: "cancelled", gate: "human" }, "stopped").text, "没等到决定，运行就停了")
  setLocale("en")
  try {
    assert.equal(
      gate({ ...record, decidedBy: "timeout" }).text,
      "Allowed on timeout · Force flag · JEV not set up · Danger reflection had no conclusion 56ms: it called a tool instead of answering · Waited 30s"
    )
  } finally {
    setLocale("zh")
  }
})

test("硬拒绝写明是哪一道；后端新加的代号不露出来", () => {
  assert.deepEqual(gate({ gate: "hardRefuse", decidedBy: "mechanical", reason: "清空磁盘" }, "refused"), { text: "硬拒绝 · 清空磁盘 · 机械规则", rejected: true })
  assert.equal(line({ source: "something_new", outcome: "executed" }).text, "放行")
  assert.equal(line({ source: "something_new", outcome: "new_outcome" }).text, "结果不明")
  assert.equal(
    gate({
      gate: "new_gate", decidedBy: "new_judge", riskFactors: ["new_factor", "semantic_new_domain"], reason: "命令含风险因素", jevAbsentReason: "new_reason: new_code",
      scores: [{ domain: "new_domain", probability: 0.8 }], reflectionVerdict: "new_verdict",
    }).text,
    "放行 · 其他风险 · JEV 没有回答 · 审批模型代打分 有风险 其他风险 80% · 危险反思没有结论"
  )
})

test("展开的命令卡片：只读放行、没有记录的不写，别的都写", () => {
  assert.equal(hasApprovalDetail(command()), false)
  assert.equal(hasApprovalDetail(command({ source: "gate", outcome: "executed", record: { gate: "none", safety: "safe", reason: "只读命令" } })), false)
  assert.equal(hasApprovalDetail(command({ source: "gate", outcome: "executed", record: { gate: "none", safety: "normal", reason: "一般命令" } })), true)
  assert.equal(hasApprovalDetail(command({ source: "gate", outcome: "executed", record: { safety: "safe" }, gateError: "记录没有存下来" })), true)
  assert.equal(hasApprovalDetail(command({ source: "unrestricted", outcome: "executed" })), true)
  // 折叠时标成「等待审批」的那条，卡片里也写等你批准。
  const waiting: AgentConversationFlowEvent = { ...command(), toolPhase: "approving" }
  assert.equal(hasApprovalDetail(waiting), true)
  assert.equal(approvalLine(waiting).text, "等你批准")
})

test("中英文的键一一对应", () => {
  assert.deepEqual(Object.keys(MESSAGES.en).sort(), Object.keys(MESSAGES.zh).sort())
})
