// 对话插件对外的公开面。扩展点的 id 在 extension-points.ts。

import * as React from "react"

import { useShellState } from "@vantaloom/workbench-kernel"

import { useConversations, useHomeConversationId } from "../conversation-data/api"
import { machineNameOf, useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"

import { conversationIdFromRoute } from "../../view/routes"

/** 从路由认出会话：/conversations/<id>、/projects/<p>/c/<id>；会话首页显示数据服务给的首页会话。 */
export { conversationIdFromRoute }

/** 多标签页区里的「会话」标签（ctx.tabs.open 的 kind）。 */
export const CONVERSATION_TAB_KIND = "conversation"

/** 「会话」标签的参数：readOnly = 只读查看，不带输入框（已完成的子代理）。 */
export interface ConversationTabParams {
  conversationId: string
  title?: string
  readOnly?: boolean
}

/** 主画布上现在显示的会话（不是会话路由时为 null）。右侧卡片这类「跟着当前对话走」的面板用它。 */
export function useCurrentConversationId(): string | null {
  const route = useShellState().currentRoute
  const home = useHomeConversationId()
  return conversationIdFromRoute(route, home)
}

/** 主画布上现在显示的会话跑在哪台机器上（名字）；本机的会话没有。跟着当前对话走的面板写在标题后面。 */
export function useCurrentMachineName(): string | undefined {
  const conversationId = useCurrentConversationId()
  const service = useConversations()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  const get = React.useCallback(
    () => (conversationId ? service.get(conversationId).record.machine : undefined),
    [service, conversationId]
  )
  const machine = React.useSyncExternalStore(subscribe, get, get)
  const machines = useMachines()
  return machine ? machineNameOf(machines, machine) : undefined
}
