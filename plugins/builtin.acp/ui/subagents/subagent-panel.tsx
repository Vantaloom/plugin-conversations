// 输入框上方的「进行中的子代理」停靠卡片：一行一个（名称、已跑多久）。点一行进入它的子会话（Vantaloom 的子代理能发消息，
// Claude Code 进程内部的子代理是只读转写）；没有子会话的（Codex / Antigravity 只给了这一次调用）在轨迹里打开它。
// 子代理一结束就从这里消失。

import * as React from "react"

import { XIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { DockPop } from "@vantaloom/ui/components/dock-pop"
import { cn } from "@vantaloom/ui/lib/utils"
import type { ConversationRecord } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../../../builtin.conversations/ui/modules/conversation-flow/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import type { RunningSubagent } from "./subagent-model"
import { type SubagentPanelStore, useSubagentPanelOpen } from "./subagent-panel-store"
import { useRunningSubagents } from "./use-running-subagents"

export function SubagentPanel({
  store,
  conversationId,
  onEnter,
  onTrace,
}: {
  store: SubagentPanelStore
  conversationId: string
  onEnter: (conversation: ConversationRecord) => void
  onTrace: (event: AgentConversationFlowEvent) => void
}) {
  const _t = useT(NS)
  const running = useRunningSubagents(conversationId)
  const open = useSubagentPanelOpen(store, conversationId) && running.length > 0
  return (
    <DockPop open={open}>
      <section
        aria-label={_t("panel.title")}
        className="mb-1.5 w-full rounded-2xl border border-border bg-popover p-1 shadow-float contain-inline-size"
      >
        <header className="flex items-center gap-2 pb-0.5 pl-2.5 pr-0.5 pt-0.5">
          <span className="text-label text-muted-foreground/80">{_t("panel.title")}</span>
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
          {running.map((item) => (
            <SubagentRow key={item.key} item={item} onEnter={onEnter} onTrace={onTrace} />
          ))}
        </ul>
      </section>
    </DockPop>
  )
}

function SubagentRow({
  item,
  onEnter,
  onTrace,
}: {
  item: RunningSubagent
  onEnter: (conversation: ConversationRecord) => void
  onTrace: (event: AgentConversationFlowEvent) => void
}) {
  const _t = useT(NS)
  const { conversation, event } = item
  const activate = conversation ? () => onEnter(conversation) : event ? () => onTrace(event) : undefined
  return (
    <li className="flex min-w-0 items-center rounded-xl transition-colors hover:bg-muted/50">
      <Hint label={conversation ? _t("row.enter") : _t("row.trace")} side="top">
        <button
          type="button"
          onClick={activate}
          disabled={!activate}
          className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-xl px-2.5 text-left text-body outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
        >
          <span aria-hidden className="grid size-3.5 shrink-0 place-items-center">
            <span
              className={cn(
                "size-1.5 rounded-full",
                item.status === "waiting" ? "bg-muted-foreground/50" : "animate-pulse bg-success"
              )}
            />
          </span>
          <span className="min-w-0 flex-1 truncate text-foreground/90">{item.name}</span>
          <span className="shrink-0 text-caption text-muted-foreground">{_t(`status.${item.status}`)}</span>
          <SubagentElapsed startedAtMs={item.startedAt} />
        </button>
      </Hint>
    </li>
  )
}

/** 从派出到现在，每秒走一次（和后台命令卡片同一种短写：12s · 3m 05s · 2h 07m）。 */
function SubagentElapsed({ startedAtMs }: { startedAtMs?: number }) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  if (!startedAtMs) return null
  return <span className="shrink-0 text-caption tabular-nums text-muted-foreground/70">{shortDuration(now - startedAtMs)}</span>
}

function shortDuration(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m`
  if (m > 0) return `${m}m ${String(s).padStart(2, "0")}s`
  return `${s}s`
}
