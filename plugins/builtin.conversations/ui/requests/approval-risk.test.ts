import assert from "node:assert/strict"
import { test } from "node:test"

import { isHighRiskApproval } from "./approval-risk"

test("自动审批看过的命令按它找到的风险因素算", () => {
  const gate = (classification: string, riskFactors: string[]) => isHighRiskApproval({ id: "a", command: "x", risk: "system_exec", classification, riskFactors })
  assert.equal(gate("risky", ["force_flag", "git_destructive"]), true)
  assert.equal(gate("risky", ["network_access", "semantic_dangerous_operation"]), true)
  assert.equal(gate("risky", ["network_access", "process_management"]), false)
  assert.equal(gate("risky", []), true)
  assert.equal(gate("normal", []), false)
})

test("没人看过内容的：命令和有破坏性的算高风险，改会话名、联网工具不算", () => {
  assert.equal(isHighRiskApproval({ id: "a", command: "npm publish", classification: "risky" }), true)
  assert.equal(isHighRiskApproval({ id: "a", risk: "destructive" }), true)
  assert.equal(isHighRiskApproval({ id: "a", risk: "system_exec", classification: "risky" }), false)
  assert.equal(isHighRiskApproval({ id: "a", risk: "external_network", classification: "risky" }), false)
  assert.equal(isHighRiskApproval(undefined), false)
})
