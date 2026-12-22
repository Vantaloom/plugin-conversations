// 计划行插件开放的扩展点。
//
//   · 贡献列表 PLAN_VIEWERS：能显示计划文档 / 规格 / 任务清单的插件往这里登记。计划提问行展开后的「查看计划 / 查看规格」、
//     任务行整行点开，都只在有人登记了对应的那一种时才出现；点了交给第一个登记了这一种的查看器（按 order）。
//     查看器拿到被点的那一行、文件路径与这条对话流的位置（会话 id、标签页组），自己决定在哪里开。插件停用 → 条目撤下、入口消失。

import type { AgentConversationFlowEvent } from "../conversation-flow/api"

export const PLAN_VIEWERS = "flow-rows-plan.viewers"

/** plan = 计划文档；spec = 规格文件；tasks = 任务清单。 */
export type PlanViewKind = "plan" | "spec" | "tasks"

export interface PlanViewRequest {
  kind: PlanViewKind
  /** 被点的那一行。 */
  event: AgentConversationFlowEvent
  /** spec：规格文件路径（event.specPath）；plan：计划文档路径（event.planDocPath，可能没有）。 */
  path?: string
  conversationId: string
  /** 标签页组（发 CONVERSATION_EVENTS 时用）。 */
  groupId: string
}

export interface PlanViewerEntry {
  /** 同 id 后登记的取代先登记的。 */
  id: string
  order?: number
  /** 能打开哪几种。 */
  opens: readonly PlanViewKind[]
  open: (request: PlanViewRequest) => void
}
