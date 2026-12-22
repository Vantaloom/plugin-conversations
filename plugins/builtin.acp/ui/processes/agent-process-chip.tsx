// 输入框上方芯片条里的「后台命令」：这个会话有后台命令时才出现，跑着的个数带呼吸点；点一下开 / 关停靠面板。
// 它也负责拉清单（芯片条一直挂着；面板只在开着时才在）。

import { SquareTerminalIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { CONTEXT_CHIP_CLASS } from "../../../builtin.conversations/ui/modules/composer/api"
import type { ComposerSlotContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { AgentProcessClient } from "./agent-process-client"
import { type AgentProcessStore, entryCount, useAgentProcessEntry, useAgentProcessPolling } from "./agent-process-store"
import type { AgentTaskClient } from "./agent-task-client"
import { NS } from "./i18n"

export function AgentProcessChip({
  client,
  taskClient,
  store,
  context,
}: {
  client: AgentProcessClient
  taskClient: AgentTaskClient
  store: AgentProcessStore
  context: ComposerSlotContext
}) {
  const _t = useT(NS)
  const conversationId = context.conversation.id
  useAgentProcessPolling(client, taskClient, store, conversationId, context.conversation.machine || "local", context.running)
  const entry = useAgentProcessEntry(store, conversationId)
  const running = entryCount(entry)
  if (running === 0) return null

  return (
    <Hint label={_t("chip.hint")} side="top">
      <button
        type="button"
        className={cn(CONTEXT_CHIP_CLASS, "vtl-chip-in", entry.open && "bg-muted/50")}
        aria-label={_t("chip.hint")}
        aria-expanded={entry.open}
        onClick={() => store.setOpen(conversationId, !entry.open)}
      >
        <SquareTerminalIcon />
        <span>{_t("chip.label")}</span>
        <span className="flex items-center gap-1 tabular-nums text-muted-foreground">
          <span className="size-1.5 animate-pulse rounded-full bg-success" />
          {running}
        </span>
      </button>
    </Hint>
  )
}
