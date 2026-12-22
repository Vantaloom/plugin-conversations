// 每个会话正在跑的后台命令 + 面板开没开：芯片（输入框上方的芯片条）负责拉取、写进来，停靠面板读。
// 只收还在跑的后台命令：前台命令看对话流里那一行；结束了的后台命令自动从清单里消失（看输出去它的标签页）。
// 两个来源：Vantaloom 进程监管器里的（vantaloom_exec 起的）、智能体自己起的（agent-task-client.ts）。

import * as React from "react"

import type { AgentProcess, AgentProcessClient } from "./agent-process-client"
import type { AgentTask, AgentTaskClient } from "./agent-task-client"

export interface AgentProcessEntry {
  processes: readonly AgentProcess[]
  /** 智能体自己起的、还在跑的后台任务。 */
  tasks: readonly AgentTask[]
  open: boolean
  /** 最近一次拉取失败的原因；成功后清掉。 */
  error?: string
  tasksError?: string
}

const EMPTY: AgentProcessEntry = { processes: [], tasks: [], open: false }

/** 清单里一共几条（芯片上的个数、面板开不开）。 */
export function entryCount(entry: AgentProcessEntry): number {
  return entry.processes.length + entry.tasks.length
}

/** 只留还在跑的后台命令，新启动的在前。 */
export function orderProcesses(list: readonly AgentProcess[]): AgentProcess[] {
  return list
    .filter((p) => p.background && p.running)
    .sort((a, b) => Number(b.startedAtUnixMs - a.startedAtUnixMs))
}

/** 只留还在跑的任务，新启动的在前（没报启动时刻的排后面）。 */
export function orderTasks(list: readonly AgentTask[]): AgentTask[] {
  return list.filter((t) => t.running).sort((a, b) => Number(b.startedAtUnixMs - a.startedAtUnixMs))
}

export class AgentProcessStore {
  private readonly entries = new Map<string, AgentProcessEntry>()
  private readonly listeners = new Set<() => void>()

  get(conversationId: string): AgentProcessEntry {
    return this.entries.get(conversationId) ?? EMPTY
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  setProcesses(conversationId: string, list: readonly AgentProcess[]): void {
    this.patch(conversationId, { processes: orderProcesses(list), error: undefined })
  }

  setError(conversationId: string, error: string): void {
    this.patch(conversationId, { error })
  }

  setTasks(conversationId: string, list: readonly AgentTask[]): void {
    this.patch(conversationId, { tasks: orderTasks(list), tasksError: undefined })
  }

  setTasksError(conversationId: string, error: string): void {
    this.patch(conversationId, { tasksError: error })
  }

  /** 结束一个任务后先在本地拿掉，不等下一次拉取。 */
  dropTask(conversationId: string, taskId: string): void {
    const cur = this.get(conversationId)
    this.patch(conversationId, { tasks: cur.tasks.filter((t) => t.taskId !== taskId) })
  }

  /** 结束一个进程后先在本地更新（已退出的就从清单里拿掉），不等下一次拉取。 */
  replace(conversationId: string, process: AgentProcess): void {
    const cur = this.get(conversationId)
    this.patch(conversationId, {
      processes: orderProcesses(cur.processes.map((p) => (p.shellId === process.shellId ? process : p))),
    })
  }

  setOpen(conversationId: string, open: boolean): void {
    this.patch(conversationId, { open })
  }

  private patch(conversationId: string, change: Partial<AgentProcessEntry>): void {
    this.entries.set(conversationId, { ...this.get(conversationId), ...change })
    for (const listener of this.listeners) listener()
  }
}

export function useAgentProcessEntry(store: AgentProcessStore, conversationId: string): AgentProcessEntry {
  return React.useSyncExternalStore(
    store.subscribe,
    () => store.get(conversationId),
    () => store.get(conversationId)
  )
}

const POLL_MS = 2000

/**
 * 拉这个会话的后台命令（两个来源）：挂上时拉一次；会话在跑、或者有后台命令还在跑、或者面板开着时每 2 秒拉一次
 * （会话在跑时智能体随时可能起新的后台命令；都停了就不再空转）。
 */
export function useAgentProcessPolling(
  client: AgentProcessClient,
  taskClient: AgentTaskClient,
  store: AgentProcessStore,
  conversationId: string,
  nodeId: string,
  conversationRunning: boolean
): void {
  const entry = useAgentProcessEntry(store, conversationId)
  const live = conversationRunning || entryCount(entry) > 0 || entry.open

  React.useEffect(() => {
    let disposed = false
    const message = (err: unknown) => (err instanceof Error ? err.message : String(err))
    const pull = () => {
      client
        .list(conversationId, nodeId)
        .then((list) => {
          if (!disposed) store.setProcesses(conversationId, list)
        })
        .catch((err: unknown) => {
          if (!disposed) store.setError(conversationId, message(err))
        })
      taskClient
        .list(conversationId, nodeId)
        .then((list) => {
          if (!disposed) store.setTasks(conversationId, list)
        })
        .catch((err: unknown) => {
          if (!disposed) store.setTasksError(conversationId, message(err))
        })
    }
    pull()
    if (!live) return () => void (disposed = true)
    const timer = setInterval(pull, POLL_MS)
    return () => {
      disposed = true
      clearInterval(timer)
    }
  }, [client, taskClient, store, conversationId, nodeId, live])
}
