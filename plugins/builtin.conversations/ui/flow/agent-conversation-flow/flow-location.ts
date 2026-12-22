import * as React from "react"

/**
 * 这条对话流画的是哪个会话、在哪个标签页组里（宿主提供；没有宿主时为 null）。行要发跨插件的动作（「打开这份计划」）时
 * 带上它，接动作的插件才知道往哪个会话 / 哪组标签页里开——不必让宿主为每一种动作逐层穿一个回调。
 */
export interface FlowLocation {
  conversationId: string
  /** 标签页组（发 CONVERSATION_EVENTS 时用；窄版旁问与主对话不同）。 */
  groupId: string
}

export const FlowLocationContext = React.createContext<FlowLocation | null>(null)
