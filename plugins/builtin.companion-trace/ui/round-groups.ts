// 轨迹把折起来的轮展开成一行行调用。纯函数（只用类型），node 单测直接加载。

import type { AgentConversationFlowEvent } from "../../builtin.conversations/ui/modules/conversation-flow/api"

/**
 * 折起来的「工作了」组换成组里的事件（组本身不出行，组里的每次调用都要进轨迹）。一轮的置顶事件（出错行、最后的回复）在组外
 * 也有一份，组展开后同一个事件出现两次：按 id 只留第一次（组里那份，在它真正的位置上），否则两行同 key。
 */
export function flattenRoundGroups(events: readonly AgentConversationFlowEvent[]): AgentConversationFlowEvent[] {
  if (!events.some((e) => e.kind === "roundgroup")) return events as AgentConversationFlowEvent[]
  const out: AgentConversationFlowEvent[] = []
  const seen = new Set<string>()
  const add = (list: readonly AgentConversationFlowEvent[]) => {
    for (const event of list) {
      if (event.kind === "roundgroup") {
        add(event.groupedEvents ?? [])
        continue
      }
      if (seen.has(event.id)) continue
      seen.add(event.id)
      out.push(event)
    }
  }
  add(events)
  return out
}

/** 最新一个折起来的轮（里面的调用要另外取，不管取没取过）；没有就是 undefined。 */
export function newestFoldedRound(events: readonly AgentConversationFlowEvent[]): string | undefined {
  return events.findLast((event) => event.kind === "roundgroup" && event.lazyRoundId)?.lazyRoundId
}
