// 输入框上方的「后台命令」停靠面板：这个会话里**正在跑**的后台命令，一行一个（目的，没写就是命令本身；命令原文在
// 后面淡显）、已跑多久、「结束」按钮。点一行在右侧开它的标签页看命令与实时输出。命令一结束就从这里消失。
// 智能体自己起的后台任务排在后面：说明（有才有）与命令、已跑多久（智能体报了启动时刻才有）、「结束」（经智能体结束）；
// 适配器读得到它的输出时（hasOutput，H8）点一行同样在右侧开标签页，读不到的不能点。

import * as React from "react"
import { SquareIcon, XIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { DockPop } from "@vantaloom/ui/components/dock-pop"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { AgentProcess, AgentProcessClient } from "./agent-process-client"
import { type AgentProcessStore, entryCount, useAgentProcessEntry } from "./agent-process-store"
import type { AgentTask, AgentTaskClient } from "./agent-task-client"
import { formatDuration } from "./format-duration"
import { NS } from "./i18n"

export function AgentProcessPanel({
  client,
  taskClient,
  store,
  conversationId,
  nodeId,
  onOpen,
  onOpenTask,
}: {
  client: AgentProcessClient
  taskClient: AgentTaskClient
  store: AgentProcessStore
  conversationId: string
  nodeId: string
  onOpen: (process: AgentProcess) => void
  onOpenTask: (task: AgentTask) => void
}) {
  const _t = useT(NS)
  const entry = useAgentProcessEntry(store, conversationId)
  const open = entry.open && entryCount(entry) > 0
  const error = entry.error ?? entry.tasksError

  return (
    <DockPop open={open}>
      <section
        aria-label={_t("panel.title")}
        className="mb-1.5 w-full rounded-2xl border border-border bg-popover p-1 shadow-float contain-inline-size"
      >
        <header className="flex items-center gap-2 pb-0.5 pl-2.5 pr-0.5 pt-0.5">
          <span className="text-label text-muted-foreground/80">{_t("panel.title")}</span>
          {error ? <span className="min-w-0 truncate text-label text-destructive">{error}</span> : null}
          <span className="flex-1" />
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={_t("panel.close")}
            onClick={() => store.setOpen(conversationId, false)}
          >
            <XIcon />
          </Button>
        </header>
        <ul className="max-h-80 overflow-y-auto">
          {entry.processes.map((process) => (
            <AgentProcessRow
              key={process.shellId}
              process={process}
              onOpen={() => onOpen(process)}
              onStop={() => {
                client
                  .kill(conversationId, process.shellId, nodeId)
                  .then((next) => {
                    if (next) store.replace(conversationId, next)
                  })
                  .catch((err: unknown) => toast.error(err instanceof Error ? err.message : String(err)))
              }}
            />
          ))}
          {entry.tasks.map((task) => (
            <AgentTaskRow
              key={task.taskId}
              task={task}
              onOpen={task.hasOutput ? () => onOpenTask(task) : undefined}
              onStop={() => {
                taskClient
                  .stop(conversationId, task.taskId, nodeId)
                  .then(() => store.dropTask(conversationId, task.taskId))
                  .catch((err: unknown) => toast.error(err instanceof Error ? err.message : String(err)))
              }}
            />
          ))}
        </ul>
      </section>
    </DockPop>
  )
}

function AgentProcessRow({
  process,
  onOpen,
  onStop,
}: {
  process: AgentProcess
  onOpen: () => void
  onStop: () => void
}) {
  const _t = useT(NS)
  const name = process.purpose || process.command
  return (
    <li className="flex min-w-0 items-center gap-1 rounded-xl pr-1 transition-colors hover:bg-muted/50">
      <button
        type="button"
        onClick={onOpen}
        className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-xl pl-2.5 text-left text-body outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
      >
        <span aria-label={_t("status.running")} className="grid size-3.5 shrink-0 place-items-center">
          <span className="size-1.5 animate-pulse rounded-full bg-success" />
        </span>
        <span className="min-w-0 shrink truncate text-foreground/90">{name}</span>
        {process.purpose ? (
          <Hint label={process.command} side="top">
            <span className="min-w-0 flex-1 truncate font-mono text-label text-muted-foreground/70">{process.command}</span>
          </Hint>
        ) : (
          <span className="flex-1" />
        )}
        <ProcessElapsed startedAtMs={Number(process.startedAtUnixMs)} />
      </button>
      <Button type="button" size="xs" variant="outline" onClick={onStop}>
        <SquareIcon />
        {_t("action.stop")}
      </Button>
    </li>
  )
}

function AgentTaskRow({ task, onOpen, onStop }: { task: AgentTask; onOpen?: () => void; onStop: () => void }) {
  const _t = useT(NS)
  const body = (
    <>
      <span aria-label={_t("status.running")} className="grid size-3.5 shrink-0 place-items-center">
        <span className="size-1.5 animate-pulse rounded-full bg-success" />
      </span>
      {task.purpose ? (
        <>
          <span className="min-w-0 shrink truncate text-foreground/90">{task.purpose}</span>
          <Hint label={task.command} side="top">
            <span className="min-w-0 flex-1 truncate font-mono text-label text-muted-foreground/70">{task.command}</span>
          </Hint>
        </>
      ) : (
        <Hint label={task.command} side="top">
          <span className="min-w-0 flex-1 truncate font-mono text-label text-foreground/90">{task.command}</span>
        </Hint>
      )}
      <ProcessElapsed startedAtMs={Number(task.startedAtUnixMs)} />
    </>
  )
  return (
    <li className={cn("flex min-w-0 items-center gap-1 rounded-xl pr-1", onOpen && "transition-colors hover:bg-muted/50")}>
      {onOpen ? (
        <button
          type="button"
          onClick={onOpen}
          className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-xl pl-2.5 text-left text-body outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
        >
          {body}
        </button>
      ) : (
        <div className="flex h-8 min-w-0 flex-1 items-center gap-2 pl-2.5 text-body">{body}</div>
      )}
      <Button type="button" size="xs" variant="outline" onClick={onStop}>
        <SquareIcon />
        {_t("action.stop")}
      </Button>
    </li>
  )
}

/** 从启动到现在，每秒走一次。 */
function ProcessElapsed({ startedAtMs }: { startedAtMs: number }) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  if (!startedAtMs) return null
  return <span className="shrink-0 text-caption tabular-nums text-muted-foreground/70">{formatDuration(now - startedAtMs)}</span>
}
