// 输入框上方芯片条里的「子代理」：这个会话有进行中的子代理时才出现，带个数与呼吸点；点一下开 / 关停靠卡片。

import { BotIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import { CONTEXT_CHIP_CLASS } from "../../../builtin.conversations/ui/modules/composer/api"
import type { ComposerSlotContext } from "../../../builtin.conversations/ui/modules/conversation/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { type SubagentPanelStore, useSubagentPanelOpen } from "./subagent-panel-store"
import { useRunningSubagents } from "./use-running-subagents"

export function SubagentChip({ store, context }: { store: SubagentPanelStore; context: ComposerSlotContext }) {
  const _t = useT(NS)
  const conversationId = context.conversation.id
  const running = useRunningSubagents(conversationId)
  const open = useSubagentPanelOpen(store, conversationId)
  if (running.length === 0) return null
  return (
    <Hint label={_t("chip.hint")} side="top">
      <button
        type="button"
        className={cn(CONTEXT_CHIP_CLASS, "vtl-chip-in", open && "bg-muted/50")}
        aria-label={_t("chip.hint")}
        aria-expanded={open}
        onClick={() => store.setOpen(conversationId, !open)}
      >
        <BotIcon />
        <span>{_t("chip.label")}</span>
        <span className="flex items-center gap-1 tabular-nums text-muted-foreground">
          <span className="size-1.5 animate-pulse rounded-full bg-success" />
          {running.length}
        </span>
      </button>
    </Hint>
  )
}
