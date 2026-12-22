// 产物卡片行插在哪（L68 第 3、16 条）：一轮交付的产物，单独一行挂在这一轮最后一行（通常是最后一段回复）的下面。
// 纯函数：对话流的显示管线在折叠完之后调它。产物按台账里的 round id 归到轮（round id = 那一轮用户消息的事件 id）；
// 这一轮不在当前载入的事件里就不画。卡片行是对话流自己造的事件（kind "artifacts"）：同一轮的产物没变时给同一个
// 对象（行高缓存与 memo 都按对象身份认），变了才换新的。

import type { AgentConversationFlowEvent, FlowArtifact } from "./types"

export type ArtifactRowCache = Map<string, { key: string; event: AgentConversationFlowEvent }>

function roundOf(event: AgentConversationFlowEvent): string | undefined {
  if (event.roundId) return event.roundId
  return event.groupedEvents?.find((child) => child.roundId)?.roundId
}

export function artifactRowKey(roundId: string): string {
  return `artifacts:${roundId}`
}

/** 在每一轮的最后一行后面插这一轮的产物卡片行（没有产物原样返回同一个数组）。 */
export function withArtifactRows(
  events: AgentConversationFlowEvent[],
  artifacts: readonly FlowArtifact[] | undefined,
  cache: ArtifactRowCache
): AgentConversationFlowEvent[] {
  if (!artifacts?.length) {
    cache.clear()
    return events
  }
  const byRound = new Map<string, FlowArtifact[]>()
  for (const artifact of artifacts) {
    if (!artifact.roundId) continue
    const list = byRound.get(artifact.roundId)
    if (list) list.push(artifact)
    else byRound.set(artifact.roundId, [artifact])
  }
  if (byRound.size === 0) return events

  const lastIndex = new Map<string, number>()
  events.forEach((event, index) => {
    const round = roundOf(event)
    if (round && byRound.has(round)) lastIndex.set(round, index)
  })
  if (lastIndex.size === 0) return events

  const used = new Set<string>()
  const out: AgentConversationFlowEvent[] = []
  events.forEach((event, index) => {
    out.push(event)
    const round = roundOf(event)
    if (!round || lastIndex.get(round) !== index) return
    // 交付顺序（同名再交付的按新版本的时间）。
    const list = [...byRound.get(round)!].sort((a, b) => a.updatedAt - b.updatedAt || (a.id < b.id ? -1 : 1))
    const key = list.map((a) => `${a.id}@${a.updatedAt}@${a.name}@${a.width ?? 0}x${a.height ?? 0}`).join("|")
    const hit = cache.get(round)
    let row = hit?.key === key ? hit.event : undefined
    if (!row) {
      row = { id: artifactRowKey(round), rowKey: artifactRowKey(round), kind: "artifacts", title: "", roundId: round, artifacts: list }
      cache.set(round, { key, event: row })
    }
    used.add(round)
    out.push(row)
  })
  for (const round of cache.keys()) if (!used.has(round)) cache.delete(round)
  return out
}
