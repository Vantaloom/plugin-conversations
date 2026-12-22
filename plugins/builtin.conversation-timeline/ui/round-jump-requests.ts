// 别的插件请时间轴把某个会话滚到某一轮（L55 会话链接）：会话已经开着，它的时间轴马上滚；还没开（调用方刚请壳子导航
// 过去），就等那个会话的时间轴挂上来再滚。只记最后一次请求；等太久作废，免得很久以后突然跳走。
// 滚的办法就是点时间轴那一下（timeline.tsx 的 onJumpRound：先把那一轮载进来，再让对话流把它放到阅读线上）。

/** 目标会话的时间轴最多等这么久（导航 + 会话载入）。 */
export const ROUND_JUMP_WAIT_MS = 10_000

type PendingRoundJump = { conversationId: string; roundId: string; expiresAt: number }

let pending: PendingRoundJump | null = null
const listeners = new Set<() => void>()

/** 请时间轴把 conversationId 滚到 roundId 那一轮（取代之前还没落下的请求）。 */
export function requestRoundJump(conversationId: string, roundId: string, now = Date.now()): void {
  pending = { conversationId, roundId, expiresAt: now + ROUND_JUMP_WAIT_MS }
  for (const listener of [...listeners]) listener()
}

/** 时间轴取走给自己会话的请求（取了就没了）；不是给它的、或者过期了给 null（过期的顺手扔掉）。 */
export function takeRoundJump(conversationId: string, now = Date.now()): string | null {
  if (!pending) return null
  if (now > pending.expiresAt) {
    pending = null
    return null
  }
  if (pending.conversationId !== conversationId) return null
  const { roundId } = pending
  pending = null
  return roundId
}

export function subscribeRoundJumps(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}
