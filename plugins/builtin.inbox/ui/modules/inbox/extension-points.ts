// 收件箱（builtin.inbox）对外开放的扩展点。
//
// 收件箱收一切需要用户决策的事：每一种事由一路来源登记进 INBOX_LISTS.sources。对话里在等用户回应的请求（审批、提问、
// 计划确认……）由 输入请求 登记一路；以后不在对话里的（MCP 安装请求等）由各自的插件直接登记。
// 已读 / 静音由收件箱自己记（本机），来源只管给出现在还需要用户决策的条目——处理掉了就不再给。

import type * as React from "react"

export const INBOX_LISTS = {
  /** 通知从哪来。entry: InboxSource */
  sources: "inbox.sources",
} as const

/** 一条通知。 */
export interface InboxItem {
  /** 稳定 id（已读按它记；刷新后同一件事还是这个 id），在所有来源里唯一。 */
  id: string
  /** 属于哪个会话：标题、静音按它算（子代理会话的标题前面带主会话）。 */
  conversationId: string
  icon: React.ComponentType<{ className?: string }>
  /** 状态短语（「等待审批」「等待回答」）。 */
  status: string
  /** 一行摘要（命令、问题……）。 */
  summary: string
  createdAt?: number
  /** 这些会话打开着时，这条已经在眼前（记为已读）。不给 = 只有 conversationId 那个。 */
  shownIn?: readonly string[]
  /** 点了去哪；不给 = 打开 conversationId 那个会话。 */
  open?: () => void
}

/** 一路通知来源。 */
export interface InboxSource {
  id: string
  order?: number
  /**
   * 这路来源现在的通知（React 钩子：每路来源挂在自己的组件里调用，里面可以用别的钩子）。没变时给同一个数组。
   * 收件箱插件开着就一直挂着（入口上的未读数要用），不只在面板打开时。
   */
  useItems(): readonly InboxItem[]
  /** 第一份完整数据到手了没有（到手前不清理已读记录）。不给 = 一直算到手。 */
  useReady?(): boolean
}
