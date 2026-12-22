// 错误事件（kind:"error"）的两条派生属性（A7，0.17.14）：
//
//   · `isTailError`  —— 这条错误**结束了最近一次运行**：它之后没有新的用户消息 /
//                      助手输出，只可能跟着系统提醒行。只有它才配一个「重试」按钮
//                      （retryChatRun 是「从现在起重跑会话」，对几小时前的旧错误
//                      按重试语义是错的）；其余历史错误一律降级为紧凑行。
//   · `repeatCount`  —— 相邻的同类错误（status + meta + title + detail 相同，中间
//                      只隔系统提醒行）折叠成**最后那一张**，标注「× N」。连续四次
//                      `403 account is disabled` 不再各占一张大卡。
//
// 判据放在数据层（renderedEvents 那一步），行组件只读属性、不各自猜。
//
// 不变量：没有错误事件时**原样返回输入数组**（引用不变，下游 memo 不重算）；
// 非错误事件一律按引用透传；只有被标注的错误事件是新对象。

import type { AgentConversationFlowEvent } from "./types"

/** 折叠键：四个字段任一不同就不是「同一个错误」。 */
function errorFoldKey(event: AgentConversationFlowEvent): string {
  return JSON.stringify([
    event.status ?? "",
    event.meta ?? "",
    event.title,
    event.detail ?? "",
  ])
}

/**
 * 相邻同类错误折叠 + 尾错误标注。输入应当已经过 shouldRenderConversationEvent
 * （`status:"retried"` 的错误不在其中，它们只驱动红色重试尾巴）。
 */
export function annotateErrorEvents(
  events: readonly AgentConversationFlowEvent[]
): AgentConversationFlowEvent[] {
  let hasError = false
  for (const event of events) {
    if (event.kind === "error") {
      hasError = true
      break
    }
  }
  if (!hasError) {
    return events as AgentConversationFlowEvent[]
  }

  const out: AgentConversationFlowEvent[] = []
  // 「上一张仍可与之合并的错误」在 out 里的下标 + 它已累计的次数。任何非
  // system-note 事件都会切断合并链。
  let openIndex = -1
  let openKey = ""
  let openCount = 0

  for (const event of events) {
    if (event.kind === "error") {
      const key = errorFoldKey(event)
      if (openIndex >= 0 && openKey === key) {
        // 同一个错误再来一次：把前一张抽掉，这一张接过计数。
        out.splice(openIndex, 1)
        openCount += 1
      } else {
        openCount = 1
      }
      openKey = key
      openIndex = out.length
      out.push(
        openCount > 1 ? { ...event, repeatCount: openCount } : event
      )
      continue
    }
    if (event.kind !== "system-note") {
      openIndex = -1
      openKey = ""
      openCount = 0
    }
    out.push(event)
  }

  // 尾错误：最后一张错误之后只有 system-note。
  let tailIndex = -1
  for (let index = out.length - 1; index >= 0; index -= 1) {
    const kind = out[index]?.kind
    if (kind === "error") {
      tailIndex = index
      break
    }
    if (kind !== "system-note") {
      break
    }
  }
  if (tailIndex >= 0) {
    const tail = out[tailIndex] as AgentConversationFlowEvent
    out[tailIndex] = { ...tail, isTailError: true }
  }
  return out
}
