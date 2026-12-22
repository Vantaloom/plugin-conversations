// Pure state & layout models for L82 Task Mode (unit-tested in model.test.ts).

import type { AcpTrackMode } from "../../builtin.acp/ui/modules/acp/api"
import type { AgentConversationFlowEvent, AgentConversationFlowGoal } from "../../builtin.conversations/ui/modules/conversation-flow/api"

export const TASK_MODE_PLAN_TAB_KIND = "task-mode-plan"
export const TASK_MODE_PLAN_EVENT_KIND = "plugin:task-mode-plan"
export const TASK_MODE_CONTINUE_SOURCE = "task-mode-continue"

export interface ShouldItemView {
  id: string
  parentId: string
  statement: string
  origin: "user" | "agent" | string
  originNote: string
  status: "pending" | "in_progress" | "finished" | string
  evidence: string
  archived: boolean
  createdAtUnixMs: number
  updatedAtUnixMs: number
  finishedAtUnixMs: number
}

export interface ActiveShouldTreeNode {
  item: ShouldItemView
  children: ActiveShouldTreeNode[]
  /** Finished/archived direct children of this still-unfinished parent (collapsed by default per L82 §15). */
  doneChildren: ShouldItemView[]
}

export interface TaskModePlanCardData {
  objective: string
  framework: string
  decisionsAndNotes: string
  unfinishedCount: number
  doneCount: number
  status: string
}

/**
 * L82 §1 Scope Rule:
 * - Official Subscription track: NEVER uses Vantaloom Task Mode (uses vendor native /goal or Goals).
 * - Direct Endpoint track keeping native tools when the agent natively has goal (`hasNativeGoal`): uses vendor native.
 * - All other tracks (Gateway, Builtin Vantaloom, pi, Antigravity, or Direct with native tools stripped): uses Vantaloom Task Mode.
 */
export function isTaskModeApplicable(params: {
  trackMode: AcpTrackMode | string | undefined
  preserveNativeToolsInDirect?: boolean
  hasNativeGoal?: boolean
}): boolean {
  const track = (params.trackMode || "custom").trim()
  if (track === "official") return false
  if (track === "direct" && params.preserveNativeToolsInDirect !== false && params.hasNativeGoal === true) {
    return false
  }
  return true
}

export function isActiveShouldItem(item: ShouldItemView): boolean {
  return !item.archived && item.status !== "finished"
}

/**
 * Builds the active `should` hierarchy for the "当前" view:
 * - Unfinished, unarchived items form the expanded tree;
 * - Finished/archived direct children under an unfinished parent are attached in `doneChildren` so the UI renders them
 *   collapsed as a single `▸ 已完成 N 项子目标` toggle (L82 §15);
 * - Completed root branches do not clutter the active tree and appear in `buildArchivedShouldList`.
 */
export function buildActiveShouldTree(items: readonly ShouldItemView[]): ActiveShouldTreeNode[] {
  const activeById = new Map<string, ActiveShouldTreeNode>()
  for (const item of items) {
    if (isActiveShouldItem(item)) {
      activeById.set(item.id, { item, children: [], doneChildren: [] })
    }
  }
  const roots: ActiveShouldTreeNode[] = []
  for (const item of items) {
    if (isActiveShouldItem(item)) {
      const node = activeById.get(item.id)!
      const parent = item.parentId ? activeById.get(item.parentId) : undefined
      if (parent && parent !== node) {
        parent.children.push(node)
      } else {
        roots.push(node)
      }
    } else if (item.parentId) {
      const activeParent = activeById.get(item.parentId)
      if (activeParent) {
        activeParent.doneChildren.push(item)
      }
    }
  }
  return roots
}

export function buildArchivedShouldList(items: readonly ShouldItemView[]): ShouldItemView[] {
  return items
    .filter((item) => !isActiveShouldItem(item))
    .sort((a, b) => (b.finishedAtUnixMs || b.updatedAtUnixMs) - (a.finishedAtUnixMs || a.updatedAtUnixMs))
}

export function toFlowGoalSnapshot(status: string, objective: string): AgentConversationFlowGoal | undefined {
  switch (status) {
    case "active":
    case "paused":
    case "blocked":
    case "budget_limited":
    case "complete":
      return { objective, status }
    default:
      return undefined
  }
}

export function isTaskModeContinueNote(event: AgentConversationFlowEvent): boolean {
  if (event.kind !== "system-note") return false
  const raw = event as AgentConversationFlowEvent & { source?: unknown }
  return raw.source === TASK_MODE_CONTINUE_SOURCE
}

export function extractTaskModePlanCard(event: AgentConversationFlowEvent): TaskModePlanCardData {
  const raw = event as AgentConversationFlowEvent & { taskModePlan?: Partial<TaskModePlanCardData> }
  const p = raw.taskModePlan
  return {
    objective: (p?.objective || event.title || "").trim(),
    framework: (p?.framework || event.detail || "").trim(),
    decisionsAndNotes: (p?.decisionsAndNotes || "").trim(),
    unfinishedCount: typeof p?.unfinishedCount === "number" ? p.unfinishedCount : 0,
    doneCount: typeof p?.doneCount === "number" ? p.doneCount : 0,
    status: (p?.status || "active").trim(),
  }
}
