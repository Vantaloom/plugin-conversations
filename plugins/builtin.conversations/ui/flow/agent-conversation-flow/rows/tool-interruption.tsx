import { CircleHelpIcon, PauseCircleIcon } from "lucide-react"

import type { AgentConversationFlowEvent } from "../types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"

// 被运行时重启打断的工具卡（#88）。后端收尾时给事件带上 interruption：
//   - unknown：已经开始执行，结果没落盘，副作用可能已发生——不是成功也不是失败；
//   - aborted：被打断，但它本身没有副作用（读文件 / 搜索）。
// 与子代理卡的「已中断」同一种警示色（中断 ≠ 完成，绿钩会让死掉的调用看起来像
// 正常收尾）。
export function ToolInterruptionBadge({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const phaseLabels: Record<string, string> = {
    preparing: _t("tool.preparingArgs"),
    queued: _t("tool.queued"),
    approving: _t("tool.awaitingApproval"),
    stopped: _t("tool.stopped"),
  }
  const phaseLabel = event.toolPhase && phaseLabels[event.toolPhase]
  if (phaseLabel && !event.interruption) {
    return <span className="ml-1.5 shrink-0 text-caption text-muted-foreground">{phaseLabel}</span>
  }
  if (event.interruption === "unknown") {
    return (
      <Hint label={_t("tool.interruptedUnknownTip")} side="top">
        <span className="ml-1.5 inline-flex shrink-0 items-center gap-1 text-caption text-warning-ink">
          <CircleHelpIcon className="size-3" />
          {_t("tool.interruptedUnknown")}</span>
      </Hint>
    )
  }
  if (event.interruption === "aborted") {
    return (
      <Hint label={_t("tool.interruptedReadonlyTip")} side="top">
        <span className="ml-1.5 inline-flex shrink-0 items-center gap-1 text-caption text-muted-foreground">
          <PauseCircleIcon className="size-3" />
          {_t("tool.interruptedReadonly")}</span>
      </Hint>
    )
  }
  return null
}
