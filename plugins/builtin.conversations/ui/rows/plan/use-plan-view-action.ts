// 计划 / 规格 / 任务清单「打开」这一下交给谁：PLAN_VIEWERS 里第一个能打开这一种的查看器（见 extension-points.ts）。

import * as React from "react"
import { useContributions } from "@vantaloom/workbench-kernel"

import { type AgentConversationFlowEvent, FlowLocationContext } from "../../modules/conversation-flow/api"

import { PLAN_VIEWERS, type PlanViewerEntry, type PlanViewKind } from "../../modules/flow-rows-plan/extension-points"
import { pickPlanViewer } from "./plan-viewer-pick"

/**
 * 这一种能不能打开、打开的动作。没有查看器、或这条对话流没有宿主给位置（不知道往哪开）时是 undefined——行就不画入口。
 */
export function usePlanViewAction(
  kind: PlanViewKind
): ((event: AgentConversationFlowEvent, path?: string) => void) | undefined {
  const viewer = pickPlanViewer(useContributions<PlanViewerEntry>(PLAN_VIEWERS), kind)
  const location = React.useContext(FlowLocationContext)
  return React.useMemo(
    () =>
      viewer && location
        ? (event: AgentConversationFlowEvent, path?: string) => viewer.open({ kind, event, path, ...location })
        : undefined,
    [kind, location, viewer]
  )
}
