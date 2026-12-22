// L75 危险反思在工具行上的样子：反思中整条黄、取消红、放行回到平常并加勾；状态行写「正在反思 <命令>」。

import assert from "node:assert/strict"
import { test } from "node:test"

import { registerMessages, setLocale } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "../../i18n"
import type { AgentConversationFlowEvent } from "../types"
import { reflectionPassed, toolLineState } from "./reflection-phase"
import { deriveStatusTail } from "./status-tail"

const cmd = (patch: Partial<AgentConversationFlowEvent>) =>
  ({
    id: "tc-1",
    kind: "tool",
    title: "清理构建产物",
    status: "running",
    runId: "run-1",
    shellMeta: { command: "rm -rf ../../dist" },
    ...patch,
  }) as unknown as AgentConversationFlowEvent

test("工具行：反思中黄、取消红、放行平常加勾", () => {
  assert.equal(toolLineState(cmd({ toolPhase: "reflecting" }), true), "reflecting")
  assert.equal(toolLineState(cmd({ toolPhase: "reflection-cancelled", status: "failed" }), false), "error")
  assert.equal(toolLineState(cmd({ toolPhase: "reflected" }), true), "running")
  assert.equal(toolLineState(cmd({ toolPhase: "reflected", status: "done" }), false), undefined)
  assert.equal(reflectionPassed(cmd({ toolPhase: "reflected", status: "done" })), true)
  assert.equal(reflectionPassed(cmd({ toolPhase: "reflecting" })), false)
  // 非命令工具也会被反思：照样变黄 / 变红；平常不着色。
  const other = cmd({ shellMeta: undefined, kind: "tool", title: "安装 MCP 服务" })
  assert.equal(toolLineState({ ...other, toolPhase: "reflecting" }, true), "reflecting")
  assert.equal(toolLineState({ ...other, toolPhase: "reflection-cancelled" }, false), "error")
  assert.equal(toolLineState(other, true), undefined)
  // 平常的命令行不受影响。
  assert.equal(toolLineState(cmd({}), true), "running")
  assert.equal(toolLineState(cmd({ status: "failed" }), false), "error")
})

test("状态行：反思中的调用压过别的阶段，写「正在反思 <命令>」", () => {
  const unreg = registerMessages(NS, MESSAGES, "builtin.conversations")
  setLocale("zh")
  try {
    const events = [
      { id: "u", kind: "user", title: "清一下" } as unknown as AgentConversationFlowEvent,
      cmd({ id: "tc-0", toolPhase: "executing", shellMeta: { command: "ls" } }),
      cmd({ toolPhase: "reflecting" }),
    ]
    const tail = deriveStatusTail(events)
    assert.deepEqual(tail, { mode: "working", label: "正在反思 rm -rf ../../dist", activity: "working" })
    setLocale("en")
    assert.equal((deriveStatusTail(events) as { label: string }).label, "Reflecting on rm -rf ../../dist")
    // 反思结束（放行）后不再写反思。
    const after = deriveStatusTail([events[0]!, cmd({ toolPhase: "reflected" })])
    assert.notEqual((after as { label: string }).label.includes("反思"), true)
  } finally {
    setLocale("zh")
    unreg()
  }
})
