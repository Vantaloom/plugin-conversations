// 命令审批卡（L75）：自动审批要的卡（护栏窗口、预筛交人工）带它的理由、倒数到点的动作（含「交 AI 裁决」）和风险高低。

import assert from "node:assert/strict"
import { test } from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "../flow/i18n"
import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import { approvalEventToRequest } from "./command-approval-source"

const approval = (a: Record<string, unknown>) =>
  ({ id: "ev-appr-1", kind: "approval", status: "pending", title: "运行 git push --force", approvalId: "appr-1", approval: { id: "appr-1", ...a } }) as unknown as AgentConversationFlowEvent

registerMessages(NS, MESSAGES)
setLocale("zh")

test("护栏窗口：命令卡写自动审批的理由，倒数到点自动放行", () => {
  const req = approvalEventToRequest(
    approval({
      command: "git push --force",
      purpose: "推上去",
      gateReason: "安全护栏：命令含风险因素。30 秒内可拒绝，超时将自动放行。",
      deadlineUnixMs: 1_800_000_030_000,
      timeoutAction: "approve",
      classification: "risky",
      riskFactors: ["force_flag"],
    })
  )
  assert.equal(req?.reason, "安全护栏：命令含风险因素（强制标志）。30 秒内可拒绝，超时将自动放行。")
  assert.equal(req?.caption, "推上去")
  assert.equal(req?.highRisk, true)
  assert.deepEqual(req?.deadline, { atMs: 1_800_000_030_000, action: "approve" })
})

test("理由写明是哪些风险因素，跟着界面语言走", () => {
  const reason = (gateReason: string, riskFactors: string[]) =>
    approvalEventToRequest(approval({ command: "git push --force", gateReason, classification: "risky", riskFactors }))?.reason
  assert.equal(reason("命令含风险因素", ["force_flag", "git_destructive", "force_flag"]), "命令含风险因素（强制标志、Git 破坏性操作）")
  assert.equal(
    reason("远端：命令含风险因素；语义护栏判定存在风险", ["network_access", "semantic_info_stealing"]),
    "远端：命令含风险因素（网络访问）；语义护栏判定存在风险（信息窃取）"
  )
  // 还没有名字的不露代号；理由自己说清了的不动。
  assert.equal(reason("命令含风险因素", ["force_flag", "brand_new"]), "命令含风险因素（强制标志、其他风险）")
  assert.equal(reason("参数解析失败", ["parse_error"]), "参数解析失败")
  setLocale("en")
  try {
    assert.equal(reason("命令含风险因素", ["force_flag", "git_destructive"]), "Risk factors: Force flag, Destructive Git")
  } finally {
    setLocale("zh")
  }
})

test("预筛交人工：到点交 AI 二次裁决；平常的卡照旧写目的", () => {
  const req = approvalEventToRequest(approval({ command: "git push --force", deadlineUnixMs: 5, timeoutAction: "ai", gateReason: "AI 审批未直接放行" }))
  assert.deepEqual(req?.deadline, { atMs: 5, action: "ai" })
  const plain = approvalEventToRequest(approval({ command: "pnpm build", purpose: "构建" }))
  assert.equal(plain?.caption, "构建")
  assert.equal(plain?.deadline, undefined)
  assert.equal(plain?.reason, undefined)
})

test("没有命令的卡：理由就是原文时不写两遍，计划确认不算高风险", () => {
  const tool = approvalEventToRequest(approval({ summary: "安装 MCP 服务", gateReason: "安装 MCP 服务", classification: "risky", riskFactors: [] }))
  assert.equal(tool?.body, "安装 MCP 服务")
  assert.equal(tool?.reason, undefined)
  assert.equal(tool?.highRisk, true)
  const plan = approvalEventToRequest(approval({ acpKind: "switch_mode", toolName: "ExitPlanMode" }))
  assert.equal(plan?.highRisk, false)
})
