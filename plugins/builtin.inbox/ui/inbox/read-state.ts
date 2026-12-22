// 收件箱的已读 / 静音 / 排序（纯函数，单测在 read-state.test.ts）。

import type { InboxItem } from "../modules/inbox/extension-points"

/** 已读记录最多留这么多条（清单没到手、没法按「还在不在」清理时，也不会无限长）。 */
export const MAX_READ_IDS = 500

/** 把 ids 记为已读（追加在后面，超出上限丢最早的）。没变时给回原数组。 */
export function addReadIds(read: readonly string[], ids: readonly string[]): readonly string[] {
  const have = new Set(read)
  const fresh = ids.filter((id, i) => !have.has(id) && ids.indexOf(id) === i)
  if (fresh.length === 0) return read
  const next = [...read, ...fresh]
  return next.length > MAX_READ_IDS ? next.slice(next.length - MAX_READ_IDS) : next
}

/** 清单到手后，只留还在的条目的已读记录。没变时给回原数组。 */
export function pruneReadIds(read: readonly string[], liveIds: ReadonlySet<string>): readonly string[] {
  const next = read.filter((id) => liveIds.has(id))
  return next.length === read.length ? read : next
}

/** 静音只留还存在的会话。没变时给回原数组。 */
export function pruneMuted(muted: readonly string[], existing: ReadonlySet<string>): readonly string[] {
  const next = muted.filter((id) => existing.has(id))
  return next.length === muted.length ? muted : next
}

/** 静音按会话算，连它的子代理会话一起：这条所在的会话或它上面任何一层被静音了。 */
export function isItemMuted(
  item: Pick<InboxItem, "conversationId">,
  muted: ReadonlySet<string>,
  parentOf: ReadonlyMap<string, string | undefined>
): boolean {
  const visited = new Set<string>()
  let cur: string | undefined = item.conversationId
  while (cur && !visited.has(cur)) {
    if (muted.has(cur)) return true
    visited.add(cur)
    cur = parentOf.get(cur)
  }
  return false
}

/** 新的在上；同一时刻按 id，顺序稳定。 */
export function orderItems(items: readonly InboxItem[]): InboxItem[] {
  return [...items].sort((a, b) => (b.createdAt ?? 0) - (a.createdAt ?? 0) || a.id.localeCompare(b.id))
}

/** 入口小标上的数：未读且没静音的。 */
export function unreadCount(
  items: readonly InboxItem[],
  read: ReadonlySet<string>,
  muted: ReadonlySet<string>,
  parentOf: ReadonlyMap<string, string | undefined>
): number {
  let n = 0
  for (const item of items) {
    if (!read.has(item.id) && !isItemMuted(item, muted, parentOf)) n++
  }
  return n
}

/** 小标上的字：超过 99 写 99+。 */
export function badgeText(count: number): string {
  return count > 99 ? "99+" : String(count)
}

/** 路由 → 正打开着的会话 id（不是会话页时为 null）。 */
export function conversationOfRoute(route: string): string | null {
  const m = /^\/conversations\/([^/?#]+)/.exec(route)
  return m ? decodeURIComponent(m[1]!) : null
}

/** 当前打开着的会话里已经在眼前的条目（shownIn 里有它；没给 shownIn 就看 conversationId）。 */
export function itemsShownIn(items: readonly InboxItem[], conversationId: string | null): string[] {
  if (!conversationId) return []
  return items
    .filter((item) => (item.shownIn ?? [item.conversationId]).includes(conversationId))
    .map((item) => item.id)
}

/** 相对时间：刚刚 / 5 分钟 / 3 小时 / 2 天（给 i18n 的键与数）。 */
export function relativeAge(createdAt: number | undefined, now: number): { key: "justNow" | "minutes" | "hours" | "days"; n: number } {
  const minutes = createdAt ? Math.max(0, Math.floor((now - createdAt) / 60_000)) : 0
  if (minutes < 1) return { key: "justNow", n: 0 }
  if (minutes < 60) return { key: "minutes", n: minutes }
  if (minutes < 60 * 24) return { key: "hours", n: Math.floor(minutes / 60) }
  return { key: "days", n: Math.floor(minutes / (60 * 24)) }
}
