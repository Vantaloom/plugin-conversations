import * as React from "react"

import type { AgentConversationFlowEvent } from "../types"

/**
 * 甩动中还没换成真内容的一行（fling-rows.ts）：和真行一样高、一样的位置，里面几条淡色横条，形状大致像那一行
 * （用户消息是靠右的一块，回复是几行字，折叠组和工具调用是一条短线）。不量高度、不响应任何交互。
 */
export const FlowRowPlaceholder = React.memo(function FlowRowPlaceholder({
  event,
  offset,
  height,
}: {
  event: AgentConversationFlowEvent
  offset: number
  height: number
}) {
  const room = Math.max(0, height - 12)
  return (
    <div
      aria-hidden
      data-index={event.id}
      data-placeholder=""
      className="pointer-events-none absolute inset-x-0 top-0 overflow-hidden pt-1.5"
      style={{ transform: `translateY(${offset}px)`, height }}
    >
      {event.kind === "user" ? (
        <div className="ml-auto w-1/2 rounded-xl bg-muted/40" style={{ height: Math.min(room, 44) }} />
      ) : event.kind === "assistant" || event.kind === "done" ? (
        <div className="space-y-2 pt-1">
          {[0.92, 0.78, 0.55].slice(0, Math.max(1, Math.floor(room / 18))).map((width) => (
            <div key={width} className="h-2.5 rounded-full bg-muted/40" style={{ width: `${width * 100}%` }} />
          ))}
        </div>
      ) : room >= 10 ? (
        <div className="mt-1 h-2.5 w-1/3 rounded-full bg-muted/30" />
      ) : null}
    </div>
  )
})
