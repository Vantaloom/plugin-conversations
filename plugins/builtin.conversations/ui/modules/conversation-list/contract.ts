// 会话 / 工程列表里的条目长什么样（纯类型与纯函数）。

import type { PrStatus } from "@vantaloom/plugin-sdk/shared/pr-status"

export interface SidebarConversation {
  id: string
  title: string
  /** 距现在多少分钟前最后活跃。 */
  minutesAgo: number
  /** 手动拖拽排序权重（越小越靠前；0 或未设时按更新时间降序）。 */
  sortOrder?: number
  running?: boolean
  pendingApproval?: boolean
  unread?: boolean
  pinned?: boolean
  archived?: boolean
  folderId?: string
  /** 会话在顶栏「属性」中打上的标签列表。 */
  tags?: readonly string[]
  /** 用自定义智能体开的会话：智能体名。 */
  preset?: string
  /** 这个会话关联的审查 / PR 状态。 */
  pr?: PrStatus
  /** 由哪个自动化创建（手动开的没有）。 */
  automation?: string
  /** 在哪台机器上；本机的会话不带这个字段。 */
  machine?: string
  runtime?: string
  runtimeName?: string
  trackMode?: "official" | "direct" | "custom"
  /** 异步 Fork 状态与进度（running 时侧边栏行内显示进度条且锁定不可选中）。 */
  forkStatus?: "" | "running" | "failed" | "corrupted"
  forkProgressPct?: number
  forkStageLabel?: string
  forkErrorMessage?: string
  /**
   * 另列一栏的分类（会话面板的分类栏，扩展点 CONVERSATION_CATEGORIES 的 id，例如临时会话）；
   * 没有 = 普通会话。子会话跟着父会话。
   */
  category?: string
  /** 分支 / 子会话挂在父会话下面，用左侧引导线缩进。 */
  children?: SidebarConversation[]
  /** 下面某个子会话（任意深度）在跑且在等用户回应：父会话行也标出来。 */
  childNeedsInput?: boolean
  /** 仅用于侧栏分组，不改变会话自身的运行状态。 */
  childRunning?: boolean
}

/** 会话在跑、且在等用户回应（审批 / 提问 / 计划确认）。停下的会话残留的旗标不算。 */
export function conversationNeedsInput(c: Pick<SidebarConversation, "running" | "pendingApproval">): boolean {
  return Boolean(c.running && c.pendingApproval)
}

export interface SidebarFolder {
  id: string
  name: string
}

export interface SidebarProject {
  id: string
  title: string
  approvalCount?: number
  mailUnread?: boolean
  machine?: string
  pinned?: boolean
  folders?: SidebarFolder[]
  conversations: SidebarConversation[]
}

export const EMPTY_PROJECTS: readonly SidebarProject[] = Object.freeze([])

/** 从工程里的会话推算排序 / 筛选要用的几项。 */
export function projectStats(project: SidebarProject) {
  const all: SidebarConversation[] = []
  const walk = (list: SidebarConversation[]) => {
    for (const c of list) {
      all.push(c)
      if (c.children) walk(c.children)
    }
  }
  walk(project.conversations.filter((c) => !c.archived))
  return {
    minutesAgo: all.length
      ? Math.min(...all.map((c) => c.minutesAgo))
      : Number.POSITIVE_INFINITY,
    running: all.some((c) => c.running),
    unread: all.some((c) => c.unread),
    approvals: project.approvalCount ?? 0,
  }
}
