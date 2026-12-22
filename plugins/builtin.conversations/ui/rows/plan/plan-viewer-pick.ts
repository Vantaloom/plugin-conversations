import type { PlanViewerEntry, PlanViewKind } from "../../modules/flow-rows-plan/extension-points"

/** 列表已按 order 排好：第一个声明能打开这一种的。 */
export function pickPlanViewer(
  entries: ReadonlyArray<PlanViewerEntry>,
  kind: PlanViewKind
): PlanViewerEntry | undefined {
  return entries.find((entry) => entry.opens.includes(kind))
}
