// 「工作中 / 工作了」组头上的计划：组头后面一个「◯ 步骤 x/y」，点了开合下面的任务卡。
// 任务卡在计划没做完时默认开着、和背景有区分（组收起时也在，点「步骤」可以收起）；做完后底色和背景一致、默认收起。
// 任务卡和组的展开内容互斥：展开组时任务卡收起，点开任务卡时组收起。
// 步骤多时卡片里滚动。开合存在行展开表里（键 `<组 id>:plan`），虚拟列表滚走再回来也记得。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { useRowOpen } from "../../modules/conversation-flow/api"
import type { RoundHeadContext } from "../../modules/conversation-flow/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { latestRoundGoal } from "./goal-ring-model"
import { PlanStepList, PlanStepsBadge, planProgress, type PlanStep } from "./plan-progress"

function latestSteps(event: RoundHeadContext["event"]): readonly PlanStep[] {
  const events = event.groupedEvents ?? []
  for (let i = events.length - 1; i >= 0; i -= 1) {
    const e = events[i]!
    if (e.kind === "plan" && e.planSteps) return e.planSteps
  }
  return []
}

function useRoundPlan({ event, live }: RoundHeadContext) {
  const steps = latestSteps(event)
  const progress = planProgress(steps)
  // 没做完且这一轮还在跑：默认开着；做完了、或这一轮已经结束：默认收起。用户点过就按用户的。
  const [planOpen, setPlanOpen] = useRowOpen(`${event.id}:plan`, live && !progress.complete)
  // 任务卡和「工作了」组的展开内容不同时开着：开一个，另一个收起。
  const [groupOpen, setGroupOpen] = useRowOpen(event.id)
  React.useEffect(() => {
    if (groupOpen && planOpen) setPlanOpen(false)
    // 只在组被展开的那一刻收起任务卡；任务卡被点开时由 setOpen 收起组。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupOpen])
  const setOpen = React.useCallback(
    (next: boolean) => {
      setPlanOpen(next)
      if (next && groupOpen) setGroupOpen(false)
    },
    [setPlanOpen, setGroupOpen, groupOpen]
  )
  return { steps, progress, open: planOpen && !groupOpen, setOpen }
}

export function RoundPlanChip(context: RoundHeadContext) {
  const _t = useT(NS)
  const { steps, open, setOpen } = useRoundPlan(context)
  if (steps.length === 0) return null
  return (
    <button
      type="button"
      aria-expanded={open}
      aria-label={_t("steps.toggle")}
      onClick={() => setOpen(!open)}
      className="flex h-6.5 shrink-0 items-center rounded-md px-1 text-reading text-foreground/56 transition-colors hover:text-foreground"
    >
      <PlanStepsBadge steps={steps} goal={latestRoundGoal(context.event.groupedEvents)} />
    </button>
  )
}

export function RoundPlanCard(context: RoundHeadContext) {
  const { steps, progress, open } = useRoundPlan(context)
  if (steps.length === 0) return null
  return (
    <div
      className={cn(
        "grid overflow-hidden transition-[grid-template-rows,opacity] duration-250 ease-smooth-out",
        open ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0"
      )}
    >
      <div className="min-h-0 overflow-hidden">
        <div
          className={cn(
            "mt-1 mb-1.5 rounded-xl border border-border/70 py-1 transition-colors duration-250",
            progress.complete ? "bg-transparent" : "bg-muted/40"
          )}
        >
          <PlanStepList steps={steps} className="max-h-60 overflow-y-auto" />
        </div>
      </div>
    </div>
  )
}
