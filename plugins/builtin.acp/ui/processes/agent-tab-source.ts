// 后台命令标签页读什么：Vantaloom 自己监管的进程（vantaloom_exec，builtin.terminal-sessions），或智能体自己的后台任务
// （Claude Code / Codex / Antigravity，经 builtin.acp-host 问它的适配器，H8）。两种来源给标签页同一个样子：命令与说明、
// 是否还在跑、怎么结束的、输出末尾；输出读不到时给原因（标签页照实写，不编）。

import type { AgentProcess, AgentProcessClient } from "./agent-process-client"
import type { AgentTask, AgentTaskClient } from "./agent-task-client"

export type TabStatus = "running" | "stopped" | "exited" | "failed"

export interface TabSnapshot {
  command: string
  purpose: string
  cwd?: string
  running: boolean
  status: TabStatus
  /** 有退出码时才有（智能体的后台任务大多不报）。 */
  exitCode?: number
}

export interface TabRead {
  /** undefined：还不知道（第一次读之前）。 */
  snapshot?: TabSnapshot
  /** null：还没读到。 */
  output: string | null
  /** 输出读不到的原因（读到了就没有）。 */
  outputError?: string
}

export interface TabReader {
  read(): Promise<TabRead>
  /** 结束它；返回结束后的样子（拿不到时 undefined，标签页再读一次）。 */
  stop(): Promise<TabSnapshot | undefined>
}

export function processSnapshot(p: AgentProcess): TabSnapshot {
  const status: TabStatus = p.running ? "running" : p.killed ? "stopped" : (p.exitCode ?? 0) !== 0 ? "failed" : "exited"
  return { command: p.command, purpose: p.purpose, cwd: p.cwd || undefined, running: p.running, status, exitCode: p.exitCode }
}

/** 智能体的任务：不在清单里了 = 已经结束（Codex 的后台终端一结束就从它的清单里消失），怎么结束的不知道。 */
export function taskSnapshot(task: AgentTask | undefined, known?: TabSnapshot): TabSnapshot {
  if (!task) {
    return { command: known?.command ?? "", purpose: known?.purpose ?? "", running: false, status: "stopped" }
  }
  const status: TabStatus = task.running
    ? "running"
    : task.status === "failed"
      ? "failed"
      : task.status === "stopped"
        ? "stopped"
        : "exited"
  return { command: task.command, purpose: task.purpose, running: task.running, status }
}

export function processReader(client: AgentProcessClient, conversationId: string, shellId: string, nodeId: string): TabReader {
  return {
    async read() {
      const res = await client.read(conversationId, shellId, nodeId)
      return { snapshot: res.process ? processSnapshot(res.process) : undefined, output: res.output }
    },
    async stop() {
      const next = await client.kill(conversationId, shellId, nodeId)
      return next ? processSnapshot(next) : undefined
    },
  }
}

export function taskReader(client: AgentTaskClient, conversationId: string, taskId: string, nodeId: string): TabReader {
  let known: TabSnapshot | undefined
  return {
    async read() {
      const [list, output] = await Promise.all([
        client.list(conversationId, nodeId),
        client.readOutput(conversationId, taskId, nodeId).then(
          (res) => ({ text: res.text, error: undefined as string | undefined }),
          (err: unknown) => ({ text: null, error: err instanceof Error ? err.message : String(err) })
        ),
      ])
      known = taskSnapshot(
        list.find((t) => t.taskId === taskId),
        known
      )
      return { snapshot: known, output: output.text, outputError: output.error }
    },
    async stop() {
      await client.stop(conversationId, taskId, nodeId)
      return undefined
    },
  }
}
