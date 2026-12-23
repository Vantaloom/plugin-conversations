import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { cn } from "@vantaloom/ui/lib/utils"

import { NS } from "../../i18n"
import type { AgentConversationFlowEvent } from "../types/event-types"
import { approvalLine } from "./approval-line"

/** 一条命令的审批经过，写全文：轨迹详情和展开的命令卡片共用。没让它跑的标红。 */
export function ApprovalText({ event, awaiting, className }: { event: AgentConversationFlowEvent; awaiting?: boolean; className?: string }) {
  useT(NS) // 切换界面语言时重画
  const { text, rejected } = approvalLine(event, awaiting)
  return (
    <p data-slot="approval-text" className={cn("whitespace-pre-wrap [overflow-wrap:anywhere]", rejected ? "text-destructive" : "text-foreground", className)}>
      {text}
    </p>
  )
}
