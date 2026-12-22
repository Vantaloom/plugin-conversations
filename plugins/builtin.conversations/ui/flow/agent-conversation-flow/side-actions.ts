import * as React from "react"

import type { AgentConversationFlowEvent } from "./types"

/**
 * 对话流里「在侧边打开」一类动作的出口（宿主提供；没提供就不显示对应按钮）。用 Context 而不是逐层
 * prop：命令行会出现在「工作了」组、工具折叠组的子事件里，逐层穿要碰到每一层组组件。
 */
export interface FlowSideActions {
  /** 把一条命令（连同它的输出）放到侧边标签页里看。 */
  openCommand?: (event: AgentConversationFlowEvent) => void
  /** 「探索」行里点了文件夹：到右侧的文件目录里看它（今天宿主只打开「文件」卡片，定位后面再做）。 */
  openFolder?: (path: string) => void
  /** 打开右侧「轨迹」并选中这一条（没有下拉的行——比如计划调用——点了就看它在轨迹里的详情）。 */
  openTrace?: (event: AgentConversationFlowEvent) => void
}

export const FlowSideActionsContext = React.createContext<FlowSideActions>({})
