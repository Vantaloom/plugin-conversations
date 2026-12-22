// 计划的几件共用积木：进度圆环、「◯ 步骤 x/y」、步骤列表（组头下的任务卡、轨迹里计划的详情都用它）。

import * as React from "react"
import { CircleCheckIcon, CircleDotIcon, CircleIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"
import type { AgentConversationFlowEvent, AgentConversationFlowGoal } from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { goalRingModel, type GoalRingMotion, type GoalRingTone } from "./goal-ring-model"
import { NS } from "./i18n"

export type PlanStep = NonNullable<AgentConversationFlowEvent["planSteps"]>[number]

export function planProgress(steps: readonly PlanStep[]): { done: number; total: number; complete: boolean } {
  const done = steps.filter((s) => s.status === "completed").length
  return { done, total: steps.length, complete: steps.length > 0 && done === steps.length }
}

const RING_TONE_CLASS: Record<GoalRingTone, string> = {
  info: "text-info-ink",
  warning: "text-warning-ink",
  success: "text-success-ink",
  muted: "text-muted-foreground",
}

const RING_MOTION_CLASS: Record<GoalRingMotion, string> = {
  none: "",
  breathe: "vtl-goal-ring-breathe",
  pop: "vtl-pop-in",
}

/**
 * 进度圆环：底圈淡、已完成的那一段实线（currentColor）。目标行（L81）用同一个环，只多三样：tone（颜色，不给 = 跟着这一行）、
 * motion（进行中呼吸 / 完成时弹一下）、dashed（待确认的虚线底圈）。
 */
export function ProgressRing({
  done,
  total,
  className,
  tone,
  motion = "none",
  dashed = false,
}: {
  done: number
  total: number
  className?: string
  tone?: GoalRingTone
  motion?: GoalRingMotion
  dashed?: boolean
}) {
  const r = 5.25
  const c = 2 * Math.PI * r
  const ratio = total > 0 ? Math.min(1, done / total) : 0
  return (
    <svg
      viewBox="0 0 14 14"
      aria-hidden
      className={cn("size-3.5 shrink-0 -rotate-90", tone && RING_TONE_CLASS[tone], RING_MOTION_CLASS[motion], className)}
    >
      <circle
        cx="7"
        cy="7"
        r={r}
        fill="none"
        stroke="currentColor"
        strokeOpacity={dashed ? 0.6 : 0.25}
        strokeWidth={1.75}
        strokeDasharray={dashed ? "1.6 1.9" : undefined}
      />
      {ratio > 0 ? (
        <circle
          cx="7"
          cy="7"
          r={r}
          fill="none"
          stroke="currentColor"
          strokeWidth={1.75}
          strokeLinecap="round"
          strokeDasharray={`${c * ratio} ${c}`}
        />
      ) : null}
    </svg>
  )
}

/** 「◯ 步骤 x/y」：不倾斜，圆环在前。 */
export function PlanStepsBadge({ steps, goal }: { steps: readonly PlanStep[]; goal?: AgentConversationFlowGoal }) {
  const _t = useT(NS)
  const { done, total } = planProgress(steps)
  if (total === 0) return <span className="shrink-0">{_t("steps.cleared")}</span>
  // 有目标（组头，12-17 用户定）：圆环还是步骤进度，颜色与微动效换成目标的，字是「任务模式 步骤 x/y」。
  const ring = goal ? goalRingModel(goal) : undefined
  return (
    // 行内排：和同一行的文字共用基线，悬停下划线才在一条线上（inline-flex 会把文字按圆环居中、错开基线）。
    <span className="shrink-0 whitespace-nowrap tabular-nums">
      <ProgressRing
        done={done}
        total={total}
        tone={ring?.tone}
        motion={ring?.motion}
        className="mr-1.5 inline-block align-middle"
      />
      {_t(goal ? "steps.progressTaskMode" : "steps.progress", { done, total })}
    </span>
  )
}

/** 「◯ 进行中」：目标行的圆环与状态词（goal-ring-model.ts），排版与「◯ 步骤 x/y」一样，颜色跟着状态走。 */
export function GoalBadge({ goal }: { goal: AgentConversationFlowGoal }) {
  const _t = useT(NS)
  const model = goalRingModel(goal)
  const word = model.statusKey ? _t(`goal.status.${model.statusKey}`) : (model.rawStatus ?? "")
  return (
    <span className="vtl-goal-badge shrink-0 whitespace-nowrap tabular-nums" data-tone={model.tone}>
      <ProgressRing
        done={model.ratio}
        total={1}
        tone={model.tone}
        motion={model.motion}
        dashed={model.dashed}
        className="mr-1.5 inline-block align-middle"
      />
      {word}
    </span>
  )
}

/** 步骤列表：完成的打勾、进行中的实心点、没做的空圈；条目多时在容器里滚（容器给高度上限）。 */
export function PlanStepList({ steps, className }: { steps: readonly PlanStep[]; className?: string }) {
  return (
    <ol className={cn("flex flex-col", className)}>
      {steps.map((step, index) => (
        <li key={`${index}-${step.text}`} className="flex min-w-0 items-start gap-2 px-2 py-1 text-reading leading-6">
          <span className="grid h-6 shrink-0 place-items-center">
            {step.status === "completed" ? (
              <CircleCheckIcon className="size-4 text-success-ink" />
            ) : step.status === "in_progress" ? (
              <CircleDotIcon className="size-4 text-info-ink" />
            ) : (
              <CircleIcon className="size-4 text-muted-foreground/60" />
            )}
          </span>
          <span
            className={cn(
              "min-w-0 flex-1 break-words",
              step.status === "completed" ? "text-muted-foreground" : "text-foreground/90"
            )}
          >
            {step.text}
          </span>
        </li>
      ))}
    </ol>
  )
}
