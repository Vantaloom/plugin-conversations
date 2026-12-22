// 挂起的跳转（#199）：scrollToEvent 的目标行还没进虚拟模型时（宿主刚把那段历史补进来、
// 那次提交还没落地），记下目标，行一出现就落过去；等太久就作废，免得很久以后突然跳走。

/** 目标行还没进模型时最多等这么久（宿主补历史 + 一次大提交）。 */
export const PENDING_JUMP_MS = 4000

/** at：落在视口顶边（top，默认）还是阅读线上（reading，时间轴点过来的）。 */
export type PendingJump = { eventId: string; expiresAt: number; at?: "top" | "reading" }

export function startPendingJump(eventId: string, now: number, at?: "top" | "reading"): PendingJump {
  return at ? { eventId, expiresAt: now + PENDING_JUMP_MS, at } : { eventId, expiresAt: now + PENDING_JUMP_MS }
}

/** 这次提交该拿挂起的跳转怎么办：落过去 / 接着等 / 作废。 */
export function settlePendingJump(
  pending: PendingJump | null,
  hasRow: (eventId: string) => boolean,
  now: number
): "none" | "land" | "wait" | "expire" {
  if (!pending) return "none"
  if (now > pending.expiresAt) return "expire"
  return hasRow(pending.eventId) ? "land" : "wait"
}
