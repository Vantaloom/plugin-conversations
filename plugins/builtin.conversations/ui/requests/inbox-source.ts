// 收件箱的一路来源：所有会话里在等用户的请求（审批、提问、计划确认……任何登记过的输入来源）各是一条通知。
// 点了跳到能处理它的会话——子代理会话的请求跳到最上层的主会话（主会话的卡里能直接处理），卡停在这一条上。

import * as React from "react"

import type { Context } from "@vantaloom/workbench-kernel"
import { useConversationList } from "../modules/conversation-data/api"
import type { InboxItem, InboxSource } from "../../../builtin.inbox/ui/modules/inbox/extension-points"

import { usePendingFeedsReady, usePendingRequests } from "./pending-requests"
import { ancestorsOf, describeRequest, parentMapOf, rootConversationOf } from "./pending-select"
import type { RequestFocus } from "./request-focus"

export function createInputRequestInboxSource(ctx: Context, focus: RequestFocus): InboxSource {
  const shell = ctx.shell
  return {
    id: "input-requests",
    order: 10,
    useItems() {
      const pending = usePendingRequests()
      const records = useConversationList()
      return React.useMemo<InboxItem[]>(() => {
        const parentOf = parentMapOf(records)
        return pending.map((p) => {
          const d = describeRequest(p.source, p.request)
          return {
            id: p.key,
            conversationId: p.conversationId,
            icon: d.icon,
            status: d.status,
            summary: d.summary,
            createdAt: p.createdAt,
            // 它所在的会话和上面每一层主会话的卡里都排着它：其中哪个打开着，它就已经在眼前了。
            shownIn: [p.conversationId, ...ancestorsOf(p.conversationId, parentOf)],
            open: () => {
              const target = rootConversationOf(p.conversationId, parentOf)
              focus.request(target, p.key)
              shell.navigate(`/conversations/${target}`)
            },
          }
        })
      }, [pending, records])
    },
    useReady: usePendingFeedsReady,
  }
}
