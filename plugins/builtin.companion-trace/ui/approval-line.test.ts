import assert from "node:assert/strict"
import test from "node:test"

import type { AgentConversationFlowApprovalTrail, AgentConversationFlowEvent } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { approvalLine, hasApprovalLine } from "./approval-line"
import { MESSAGES } from "./i18n"

const zh: Record<string, string> = MESSAGES.zh
const tr = (key: string, params: Record<string, string | number> = {}) =>
  (zh[key] ?? key).replace(/\{(\w+)\}/g, (_, name: string) => String(params[name]))

const explain = (reason: string, factors: readonly string[] = []) => (factors.length > 0 ? `${reason}（${factors.join("、")}）` : reason)

const command = (approvalTrail?: AgentConversationFlowApprovalTrail): AgentConversationFlowEvent => ({
  id: "tc-1", kind: "tool", title: "git push", shellMeta: { command: "git push" }, approvalTrail,
})
const line = (trail?: AgentConversationFlowApprovalTrail) => approvalLine(command(trail), tr, explain)

test("跑完的命令一定有一行；还没有结果的、不是命令的没有", () => {
  assert.equal(hasApprovalLine(command(), false), true)
  assert.equal(line().text, "没有审批记录")
  assert.equal(approvalLine(command(), tr, explain, true).text, "等你批准")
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

test("经过 JEV 的写结论、分数、用时", () => {
  const scores = [{ domain: "malicious_code", probability: 0.03 }, { domain: "dangerous_operation", probability: 0.12 }]
  assert.equal(gate({ gate: "autoScreened", decidedBy: "jev", jevMs: 240, scores }).text, "放行 · JEV 没发现风险 危险操作 12% 240ms")
  assert.equal(
    gate({
      gate: "selfReflection", decidedBy: "self", jevMs: 1200, semanticHigh: true, riskFactors: ["force_flag", "semantic_dangerous_operation"],
      scores: [{ domain: "dangerous_operation", probability: 0.91 }], reflectionVerdict: "cancel", reflectionMs: 6200, decisionNote: "会覆盖远端", reason: "命令含风险因素",
    }, "rejected").text,
    "拒绝 · JEV 高风险 危险操作 91% 1.2s · 危险反思取消 6.2s · 理由：会覆盖远端 · 命令含风险因素（force_flag、semantic_dangerous_operation）"
  )
})

test("JEV 没答上来的写原因；审批模型代打分的写明是代打", () => {
  const absent = (jevAbsentReason: string, jevMs = 0) => gate({ gate: "none", decidedBy: "mechanical", jevAbsentReason, jevMs }).text
  assert.equal(absent("unconfigured"), "放行 · 无需复查 · JEV 未配置")
  assert.equal(absent("paused"), "放行 · 无需复查 · JEV 暂停中")
  assert.equal(absent("timeout", 8000), "放行 · 无需复查 · JEV 超时 8.0s")
  assert.equal(absent("error: HTTP 500: upstream"), "放行 · 无需复查 · JEV 出错（HTTP 500: upstream）")
  assert.equal(
    gate({ gate: "autoScreen", decidedBy: "approvalModel", jevAbsentReason: "timeout", jevMs: 8000, judgeMs: 3400, semanticSource: "approvalModel", scores: [{ domain: "dangerous_operation", probability: 0.2 }] }).text,
    "放行 · JEV 超时 8.0s · 审批模型代打分 没发现风险 危险操作 20% · 审批模型用时 3.4s"
  )
})

test("反思没有结论写真实原因，后面是到点放行还是用户点的", () => {
  const record = {
    gate: "dangerWindow", riskFactors: ["force_flag"], reflectionVerdict: "undecided: 反思超时（90 秒）", reflectionMs: 90_000, humanMs: 30_000,
    reason: "命令含风险因素；危险反思没有得出结论（反思超时（90 秒））", decisionNote: "安全护栏窗口：超时自动放行",
  }
  assert.equal(gate({ ...record, decidedBy: "timeout" }).text, "到点放行 · 危险反思没有结论（反思超时（90 秒）） 1m 30s · 等了 30s · 命令含风险因素（force_flag）")
  assert.equal(gate({ ...record, decidedBy: "user", decisionNote: "" }, "rejected").text, "你拒绝 · 危险反思没有结论（反思超时（90 秒）） 1m 30s · 等了 30s · 命令含风险因素（force_flag）")
  assert.equal(gate({ decidedBy: "cancelled", gate: "human" }, "stopped").text, "没等到决定，运行就停了")
})

test("硬拒绝写明是哪一道；后端新加的值原样写", () => {
  assert.deepEqual(gate({ gate: "hardRefuse", decidedBy: "mechanical", reason: "清空磁盘" }, "refused"), { text: "硬拒绝 · 机械规则 · 清空磁盘", rejected: true })
  assert.equal(line({ source: "somethingNew", outcome: "executed" }).text, "somethingNew")
})

test("中英文的键一一对应", () => {
  assert.deepEqual(Object.keys(MESSAGES.en).sort(), Object.keys(MESSAGES.zh).sort())
})
