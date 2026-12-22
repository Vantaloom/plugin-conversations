import type * as React from "react"

import type { AgentConversationFlowEvent } from "./event-types"

/**
 * 用户消息「回退」菜单里的一项（会话插件按 rollbackActions 贡献列表绑好）：长按确认后对这条消息执行。
 * 现在只有「回退上下文」；经 Git 回退、经快照同时回退文件之类由别的插件往同一个列表里加。
 */
export interface FlowRollbackAction {
  id: string
  label: string
  icon: React.ComponentType<{ className?: string }>
  /** 现在不能用（比如智能体在干活）：右边写这个短状态，项置灰。 */
  disabledReason?: string
  run: (event: AgentConversationFlowEvent) => void
}
