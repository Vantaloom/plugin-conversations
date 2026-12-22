// 计划调用那一行：「计划 · 正在做的那一步 ◯ 步骤 x/y」。没有下拉——点了打开右侧「轨迹」并选中这一次调用，
// 完整的步骤在那里看（组头下面也有一张随时可看的任务卡）。

import * as React from "react"

import {
  type AgentConversationFlowEvent,
  FlowLineButton,
  FlowSideActionsContext,
} from "../../modules/conversation-flow/api"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { GoalBadge, PlanStepsBadge } from "./plan-progress"

export function PlanStepsLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const { openTrace } = React.useContext(FlowSideActionsContext)
  // 目标行（L81）：「目标 · 目标原文 ◯ 进行中」——同一个圆环换颜色与微动效（goal-ring-model.ts），同样点了开轨迹。
  const goal = event.goal
  if (goal) {
    const objective = goal.objective.trim() || event.title?.trim()
    return (
      <article className="vtl-agent-event-row" data-kind={event.kind}>
        <FlowLineButton expandable={false} onActivate={openTrace ? () => openTrace(event) : undefined}>
          <span>{_t("goal.verb")}</span>
          {objective ? <>{objective} </> : null}
          <GoalBadge goal={goal} />
        </FlowLineButton>
      </article>
    )
  }
  const steps = event.planSteps
  // 有步骤：写正在做的那一步；没有步骤（进出计划模式之类）：写这次调用的标题；步骤是空表：计划被清除了。
  const active = steps
    ? (steps.find((s) => s.status === "in_progress")?.text ?? steps.find((s) => s.status !== "completed")?.text)
    : event.title?.trim()
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton expandable={false} onActivate={openTrace ? () => openTrace(event) : undefined}>
        <span>{event.actionLabel ? tl(event.actionLabel) : _t("steps.verb")}</span>
        {active ? <>{active} </> : null}
        {steps ? (
          <span className="vtl-plan-steps-badge">
            <PlanStepsBadge steps={steps} />
          </span>
        ) : null}
      </FlowLineButton>
    </article>
  )
}
