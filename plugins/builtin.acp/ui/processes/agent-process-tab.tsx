// 后台命令的标签页（右侧多标签页的一种）：顶栏是目的 / 命令、工作目录、状态与「结束」；下面是命令原文与实时输出
// （跑着时每秒重读一次，退出后读最后一次就停）。两种来源同一个样子（agent-tab-source.ts）：Vantaloom 监管的进程，
// 或智能体自己的后台任务（H8）。进程已被监管器淘汰、输出读不到时说清楚原因，不留空白、不编。

import * as React from "react"
import { CheckIcon, CopyIcon, SquareIcon } from "lucide-react"

import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import type { TabRenderProps } from "@vantaloom/workbench-kernel"
import { ShellCommandText, ShellOutputView } from "../../../builtin.conversations/ui/modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { TabHeader, TabHeaderButton, TabHeaderLead, TabHeaderSpacer } from "@vantaloom/plugin-sdk/shared/tab-header"

import type { AgentProcessClient } from "./agent-process-client"
import type { AgentTaskClient } from "./agent-task-client"
import { processReader, taskReader, type TabSnapshot } from "./agent-tab-source"
import { NS } from "./i18n"

const OUTPUT_POLL_MS = 1000

/** 进程（vantaloom_exec）带 shellId；智能体自己的后台任务带 taskId。 */
export type AgentProcessTabParams =
  | { shellId: string; conversationId: string; nodeId: string; title: string }
  | { taskId: string; conversationId: string; nodeId: string; title: string }

export function agentProcessTabParams(tab: TabRenderProps["tab"]): AgentProcessTabParams | null {
  const p = tab.params ?? {}
  if (typeof p.conversationId !== "string") return null
  const nodeId = typeof p.nodeId === "string" ? p.nodeId : "local"
  if (typeof p.taskId === "string") {
    return { taskId: p.taskId, conversationId: p.conversationId, nodeId, title: typeof p.title === "string" ? p.title : p.taskId }
  }
  if (typeof p.shellId === "string") {
    return { shellId: p.shellId, conversationId: p.conversationId, nodeId, title: typeof p.title === "string" ? p.title : p.shellId }
  }
  return null
}

/** 标签页的 key：同一条命令只开一个。 */
export function agentProcessTabKey(params: AgentProcessTabParams): string {
  return "taskId" in params ? `task:${params.taskId}` : params.shellId
}

export function AgentProcessTabView({
  tab,
  client,
  taskClient,
}: TabRenderProps & { client: AgentProcessClient; taskClient: AgentTaskClient }) {
  const _t = useT(NS)
  const params = agentProcessTabParams(tab)
  const key = params ? agentProcessTabKey(params) : ""
  const reader = React.useMemo(() => {
    if (!params) return null
    return "taskId" in params
      ? taskReader(taskClient, params.conversationId, params.taskId, params.nodeId)
      : processReader(client, params.conversationId, params.shellId, params.nodeId)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- one reader per command (key) and conversation
  }, [client, taskClient, key, params?.conversationId, params?.nodeId])
  const [snapshot, setSnapshot] = React.useState<TabSnapshot | undefined>()
  const [output, setOutput] = React.useState<string | null>(null)
  const [error, setError] = React.useState<string | null>(null)
  const [copied, setCopied] = React.useState(false)
  const [pulls, setPulls] = React.useState(0)
  const running = snapshot?.running ?? true

  React.useEffect(() => {
    if (!reader) return
    let disposed = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const pull = () => {
      reader
        .read()
        .then((res) => {
          if (disposed) return
          setSnapshot(res.snapshot)
          setOutput(res.output)
          setError(res.outputError ?? null)
          if (res.snapshot?.running) timer = setTimeout(pull, OUTPUT_POLL_MS)
        })
        .catch((err: unknown) => {
          if (!disposed) setError(err instanceof Error ? err.message : String(err))
        })
    }
    pull()
    return () => {
      disposed = true
      if (timer) clearTimeout(timer)
    }
  }, [reader, pulls])

  if (!params || !reader) return null
  const command = snapshot?.command ?? ""
  const title = snapshot?.purpose || snapshot?.command || params.title
  const stop = () => {
    reader
      .stop()
      .then((next) => (next ? setSnapshot(next) : setPulls((n) => n + 1)))
      .catch((err: unknown) => toast.error(err instanceof Error ? err.message : String(err)))
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <TabHeader>
        <TabHeaderLead title={title} subtitle={snapshot?.cwd || undefined} />
        <span className="shrink-0 pl-1">{statusLabel(_t, snapshot)}</span>
        <TabHeaderSpacer />
        {snapshot?.running ? (
          <TabHeaderButton label={_t("action.stop")} onClick={stop}>
            <SquareIcon />
          </TabHeaderButton>
        ) : null}
        <TabHeaderButton
          label={copied ? _t("tab.copied") : _t("tab.copyCommand")}
          disabled={!command}
          onClick={() =>
            void copyTextToClipboard(command).then((ok) => {
              if (!ok) return
              setCopied(true)
              window.setTimeout(() => setCopied(false), 1500)
            })
          }
        >
          {copied ? <CheckIcon /> : <CopyIcon />}
        </TabHeaderButton>
      </TabHeader>
      <div className="flex min-h-0 flex-1 flex-col gap-2 p-3">
        {command ? (
          <pre className="max-h-40 shrink-0 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-muted/60 px-2.5 py-1.5 font-mono text-label leading-5">
            <ShellCommandText command={command} />
          </pre>
        ) : null}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-border/60">
          <ShellOutputView
            memoryKey={`agent-process-tab:${key}`}
            fallbackOutput={output ?? ""}
            running={running && output === null && !error}
            failed={snapshot?.status === "failed"}
            diagnostic={error ?? undefined}
            fill
          />
        </div>
      </div>
    </div>
  )
}

function statusLabel(_t: (key: string, params?: Record<string, string | number>) => string, snapshot?: TabSnapshot): string {
  if (!snapshot) return ""
  switch (snapshot.status) {
    case "running":
      return _t("status.running")
    case "stopped":
      return _t("status.stopped")
    case "failed":
      return snapshot.exitCode !== undefined ? _t("status.failed", { code: snapshot.exitCode }) : _t("status.failedNoCode")
    default:
      return _t("status.exited")
  }
}
