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

test("实时状态只展示当前轮实际开始的调用，并保留并发审批和重试", () => {
  const unregister = registerMessages(NS, MESSAGES)
  setLocale("zh")
  try {
    const label = (events: AgentConversationFlowEvent[], model?: string) => {
      const tail = deriveStatusTail(events, model)
      return tail.mode === "working" ? tail.label : tail.mode
    }
    const running = cmd({ toolPhase: "executing", shellMeta: { command: "ls" } })
    const done = cmd({ id: "other", status: "done", toolPhase: "executing" })
    const approval = cmd({ kind: "approval", status: "pending" })
    assert.equal(label([]), "等待上游回应")
    assert.equal(label([], "tool-arguments"), "等待工具调用参数接收完整")
    assert.equal(label([cmd({ toolPhase: "preparing" })]), "等待工具调用参数接收完整")
    assert.equal(label([cmd({ toolPhase: "queued" })]), "工具排队中")
    assert.equal(label([approval, running], "waiting"), "等待工具审批")
    assert.equal(label([running, done]), "正在运行 ls")
    assert.equal(label([done]), "等待上游回应")
    assert.equal(label([approval, cmd({ kind: "user" })]), "等待上游回应")
    assert.equal(label([cmd({ kind: "assistant", isStreaming: true })]), "输出中")
    assert.equal(label([cmd({ kind: "assistant", status: "done" })]), "等待智能体结束本轮")
    assert.equal(label([cmd({ kind: "error", status: "retried" })]), "retry")
    setLocale("en")
    assert.equal(label([done]), "Waiting for upstream response")
  } finally {
    setLocale("zh")
    unregister()
  }
})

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
  const unreg = registerMessages(NS, MESSAGES)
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
