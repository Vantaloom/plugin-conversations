import assert from "node:assert/strict"
import test from "node:test"

import { toolSwitchFailure } from "./tool-switch-error"

test("智能体正在干活时切换工具：给专门的提示，不露宿主的英文原句", () => {
  const failure = toolSwitchFailure(new Error("[failed_precondition] the agent is working in this conversation; stop it first"))
  assert.deepEqual(failure, { key: "sessionData.toggleBusy" })
})

test("别的失败照实带上错误", () => {
  assert.deepEqual(toolSwitchFailure(new Error("[unavailable] offline")), { key: "sessionData.toggleFailed", error: "[unavailable] offline" })
})
