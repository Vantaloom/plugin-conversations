// 回复里的会话链接（L55 should 7，照 Codex 的 codex://threads/<id>）：`[文字](vantaloom://sessions/<会话id>)` 与
// `[文字](vantaloom://sessions/<会话id>/rounds/<轮id>)` 画成会话 token（智能体图标 + 会话当前标题，带轮次的跟「第 N 轮」）。
// 纯函数：markdown.tsx 按它画、row-layout 按它算宽，两边同一份结果。
//
// 只认这两种精确形状：多余路径、查询串、片段、尾斜杠、编码过的字、空 id、大写的协议名一律不认（当普通链接）。
// id 是字母或数字开头，后面字母、数字、`.` `_` `:` `-`（会话 id `conv-…` / `c-…` / `side:…`，轮 id 是事件 id）。
// 后端写链接的地方：plugins/orchestration/service/session_links.go。

export interface SessionLink {
  /** 链接原文（悬停提示、「复制链接」都用它）。 */
  href: string
  conversationId: string
  /** 跨机会话链接（`vantaloom://machines/<机器id>/sessions/...`）：目标机器的 nodeId。 */
  machineId?: string
  /** 带轮次的链接：那一轮的 id。 */
  roundId?: string
}

const ID = "[A-Za-z0-9][A-Za-z0-9._:-]{0,199}"
const SESSION_LINK = new RegExp(`^vantaloom://(?:machines/(${ID})/)?sessions/(${ID})(?:/rounds/(${ID}))?$`)

/** 链接目标是不是会话链接（精确形状），是就拆出机器 id（可选）、会话 id 与轮 id。 */
export function parseSessionLink(target: string): SessionLink | null {
  const m = SESSION_LINK.exec(target)
  if (!m) return null
  const machineId = m[1]
  const conversationId = m[2]!
  const roundId = m[3]
  return {
    href: target,
    ...(machineId ? { machineId } : {}),
    conversationId,
    ...(roundId ? { roundId } : {}),
  }
}

/**
 * token 上显示的字：宿主给的（会话当前标题，带轮次的已接上「第 N 轮」）；会话不在前端的会话记录里时没有当前标题，
 * 用作者写的链接文字，那也是空的就用会话 id。渲染与行高都用它，宽度才对得上。
 */
export function sessionLinkText(resolved: string | null | undefined, authored: string, link: SessionLink): string {
  return resolved?.trim() || authored.trim() || link.conversationId
}
