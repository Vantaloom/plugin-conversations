// 回复里的会话链接（L55 / L96 SH-7）的规则（纯函数，单测钉住）：token 上写什么、点了怎么开。
//   · 字：会话当前标题（远端机器带 `[机器名] ` 前缀），带轮次的接上「第 N 轮」（还不知道第几轮时只有标题）；会话不在记录里 → null
//     （对话流就用作者写的链接文字）。
//   · 点：会话不在本地记录里且带 machineId 时先按需拉取远端摘要；仍找不到 → 提示「找不到这个会话」，不跳；带轮次的先查这一轮在不在
//     （不在 → 「找不到这一轮」，不跳；查不了 → 照实提示），再像在侧栏点它一样打开，最后请时间轴滚到那一轮。

import type { SessionLink } from "../modules/conversation-flow/api"

/** token 上的字；会话不在会话记录里（或标题是空的）给 null。远端会话带 `[机器名] ` 前缀。 */
export function sessionLinkLabel(
  record: { title: string } | undefined,
  roundNumber: number | null | undefined,
  roundText: (n: number) => string,
  machineLabel?: string
): string | null {
  const title = record?.title.trim()
  if (!title) return null
  const cleanMachine = machineLabel?.trim()
  const baseTitle = cleanMachine ? `[${cleanMachine}] ${title}` : title
  return typeof roundNumber === "number" ? `${baseTitle} · ${roundText(roundNumber)}` : baseTitle
}

export interface SessionLinkOpenDeps<R> {
  /** 前端会话记录里的这个会话。 */
  record(id: string): R | undefined
  /** 跨机链接按需拉取远端会话摘要（不存在给 null；查不了抛错）。 */
  ensureRemoteRecord?(machineId: string, id: string): Promise<R | null>
  /** 这一轮是第几轮（没有这一轮给 null；查不了抛错）。 */
  findRound(id: string, roundId: string): Promise<number | null>
  /** 像在侧栏点它一样打开；打不开（Fork 还在复制）给 false。 */
  openConversation(record: R): boolean
  /** 请时间轴把这个会话滚到这一轮。 */
  requestRoundJump(id: string, roundId: string): void
  /** 找不到会话 / 找不到这一轮。 */
  notFound(what: "session" | "round"): void
  /** 查会话或查轮次失败（原文）。 */
  failed(message: string, what?: "session" | "round"): void
}

export type SessionLinkOpenResult = "opened" | "not-openable" | "session-missing" | "round-missing" | "failed"

export async function openSessionLink<R>(link: SessionLink, deps: SessionLinkOpenDeps<R>): Promise<SessionLinkOpenResult> {
  let record = deps.record(link.conversationId)
  if (!record && link.machineId && deps.ensureRemoteRecord) {
    try {
      record = (await deps.ensureRemoteRecord(link.machineId, link.conversationId)) ?? undefined
    } catch (err) {
      deps.failed(err instanceof Error ? err.message : String(err), "session")
      return "failed"
    }
  }
  if (!record) {
    deps.notFound("session")
    return "session-missing"
  }
  if (link.roundId) {
    let n: number | null
    try {
      n = await deps.findRound(link.conversationId, link.roundId)
    } catch (err) {
      deps.failed(err instanceof Error ? err.message : String(err), "round")
      return "failed"
    }
    if (n === null) {
      deps.notFound("round")
      return "round-missing"
    }
  }
  if (!deps.openConversation(record)) return "not-openable"
  if (link.roundId) deps.requestRoundJump(link.conversationId, link.roundId)
  return "opened"
}
