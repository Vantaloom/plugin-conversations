// 会话与工程两块面板对插件开放的全部扩展点。
//
// · 缝（Seam）：ctx.ui.wrap(id, …) 包一层 / ctx.ui.override(id, …) 整块替换，停用即还原；
// · 插槽（Slot）：ctx.ui.contributeSlot(id, { id, order, render }) 往固定位置加一段界面；
// · 贡献列表：ctx.ui.contribute(listId, entry) 加一条数据。
//
// id 一律从这里引用——拼错的 id 不会报编译错误，只会让那个扩展静默失效。

import type * as React from "react"

import type { ConversationRecord } from "../conversation-data/api"
import type { WorkbenchDragPayload } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"

import type { SidebarConversation, SidebarProject } from "./contract"

export type { SidebarConversation, SidebarProject }

export const CONVERSATION_LIST_SEAMS = {
  /** 面板整块（override 即可换掉一整块面板）。 */
  conversationsPanel: "sidebar.panel.conversations",
  projectsPanel: "sidebar.panel.projects",
  /** 会话行（会话面板与工程里的会话共用）。props: ConversationRowProps */
  conversationRow: "sidebar.conversation.row",
  /**
   * 「新建对话」「新建自定义智能体」两个加号点开的下拉菜单的内容。props: NewConversationMenuProps
   * 默认：能连别的机器时「选机器 ▸ 那台的运行时」，否则直接列本机的 agent 运行时（缝 agentRuntimeItems）。
   */
  newConversationMenu: "sidebar.new-conversation.menu",
  /**
   * 一台机器上能选的 agent 运行时（一项项 DropdownMenuItem），选了调 pick。props: AgentRuntimeItemsProps
   * 默认只有 Vantaloom 自己；ACP 插件把它换成 Vantaloom + 那台机器上经 ACP 接的（Claude Code / Codex …）。
   */
  agentRuntimeItems: "sidebar.new-conversation.runtimes",
} as const

/** 会话面板在左轨上的按钮 id（内核 shell 的 activePanelRailId / hoveredRailId 是它时，内侧栏正显示会话面板）。 */
export const CONVERSATIONS_RAIL_ID = "home"

export const CONVERSATION_LIST_SLOTS = {
  /** 会话面板标题「会话」右边紧挨着的小图标按钮（收件箱）。用 HeaderIconButton。context: void */
  conversationsHeaderTitle: "sidebar.conversations.header-title",
  /** 会话面板标题行右侧的图标按钮（核心：新建自定义智能体 / 新建对话）。用 HeaderIconButton。context: void */
  conversationsHeaderActions: "sidebar.conversations.header-actions",
  /** 会话面板「…」视图菜单里「操作」一节的附加项（DropdownMenuItem）。context: void */
  conversationsViewMenu: "sidebar.conversations.view-menu",
  /** 工程面板标题行右侧的图标按钮（builtin.projects：新建工程）。用 HeaderIconButton。context: void */
  projectsHeaderActions: "sidebar.projects.header-actions",
  /** 工程面板「…」视图菜单里「操作」一节的附加项（DropdownMenuItem）。context: void */
  projectsViewMenu: "sidebar.projects.view-menu",
  /** 工程面板空白处右键菜单最前面的项（builtin.projects：新建工程）。context: ProjectsPanelMenuContext */
  projectsPanelMenu: "sidebar.projects.panel-menu",
  /** 工程行右侧、鼠标悬停才出现的按钮（builtin.projects：工程名右边的「+」在工程里新建会话）。
   *  用 RowHoverButton。context: ProjectContext */
  projectActions: "sidebar.project.actions",
  /** 工程的菜单（行尾悬停的 ··· 与右键菜单共用一份；builtin.projects：工程设置、删除工程）。
   *  context: ProjectMenuContext（用里面的 Item / Separator 写菜单项） */
  projectMenu: "sidebar.project.menu",
  /** 会话行的 ··· 菜单与右键菜单（两处共用一份）。context: ConversationMenuContext */
  conversationMenu: "sidebar.conversation.menu",
  /** 会话行里紧跟在会话名后面的小标（与字同高，例如占用很高的提醒图标）。context: ConversationTitleAfterContext */
  conversationTitleAfter: "sidebar.conversation.title-after",
  /**
   * 新建会话菜单里一个智能体项的右键菜单（例如「新建临时会话」）。只有「新建对话」那个加号的菜单带（NewConversationButton
   * 的 runtimeItemMenu）；没有贡献时智能体项不带右键菜单。context: AgentRuntimeItemMenuContext
   */
  agentRuntimeItemMenu: "sidebar.new-conversation.runtime-item-menu",
} as const

/**
 * 贡献列表：会话面板里另列一栏的一类会话（L65 临时会话）。命中的会话不进「正在运行 / 置顶 / 最近」，在自己的一栏里按文件夹树 + 散放列出
 * （没归档的；归档的照旧只在「已归档」里）；子会话跟着父会话。各栏排在「最近」之后、「已归档」之前，没有会话时不出现。
 * 文件夹里有某一栏的会话就在那一栏出现；「最近」只列有普通会话或一个会话都没有的文件夹。entry: ConversationCategoryEntry
 */
export const CONVERSATION_CATEGORIES = "sidebar.conversation.categories"

export interface ConversationCategoryEntry {
  id: string
  /** 几栏之间的先后（小的在前）；一个会话命中几栏时归 order 小的那栏。 */
  order: number
  label: () => string
  icon: React.ReactNode
  includes: (record: ConversationRecord) => boolean
}

/** 新建菜单选定的：哪台机器上的哪个 agent 运行时。 */
export interface NewConversationTarget {
  /** 多机互联的机器 id；本机不给。 */
  machine?: string
  machineName?: string
  runtime: string
  runtimeName: string
  trackMode?: "official" | "direct" | "custom"
  connectionPoolKey?: string
  launchConfigJson?: string
  /** 建成临时会话（L65，智能体项右键菜单里选的）。 */
  temporary?: boolean
}

export interface NewConversationMenuProps {
  pick: (target: NewConversationTarget) => void
  /** 智能体项带右键菜单（插槽 agentRuntimeItemMenu）；只有「新建对话」的菜单给。替换菜单内容的缝要原样往下传。 */
  runtimeItemMenu?: boolean
}

export interface AgentRuntimeItemsProps extends NewConversationMenuProps {
  /** 列哪台机器的运行时；不给 = 本机。 */
  machine?: { id: string; name: string; os?: string; isSelf?: boolean }
}

export interface ConversationRowActions {
  onRename?: (newTitle: string) => void
  onTogglePin?: () => void
  onToggleUnread?: () => void
  onToggleArchive?: () => void
  onDelete?: () => void
}

/** 会话行显示哪些属性（会话面板「…」→ 属性可见性）。不给就用默认值。 */
export interface ConversationRowAppearance {
  statusDot: boolean
  /** 自定义智能体 / 自动化 这些小标。 */
  badges: boolean
  pr: boolean
  lastActive: boolean
  /** 不在本机的会话，行尾标出是哪台机器。 */
  machine: boolean
}

export const DEFAULT_ROW_APPEARANCE: ConversationRowAppearance = {
  statusDot: true,
  badges: false,
  pr: false,
  lastActive: false,
  machine: true,
}

/** 从视图的 appearance（可能带面板自己的额外开关）里挑出会话行认识的那几项。 */
export function pickRowAppearance(
  appearance: Record<string, boolean>
): ConversationRowAppearance {
  const out = { ...DEFAULT_ROW_APPEARANCE }
  for (const key of Object.keys(out) as Array<
    keyof ConversationRowAppearance
  >) {
    if (typeof appearance[key] === "boolean") out[key] = appearance[key]
  }
  return out
}

export interface ConversationRowProps {
  conversation: SidebarConversation
  active: boolean
  onOpen: () => void
  actions: ConversationRowActions
  appearance?: ConversationRowAppearance
  /** 这一行在哪：会话面板，还是某个工程里。 */
  scope: { kind: "agents" } | { kind: "project"; projectId: string }
  /** 这一行属于哪个侧边栏分组（长按拖拽落位判定用）。 */
  dragSection?: "running" | "pinned" | "folder" | "loose" | "archived"
  /** 统一长按拖拽载荷构造器（仅在支持拖拽的面板传入）。 */
  buildDragPayload?: () => WorkbenchDragPayload | null
}

export type MenuItemComponent = React.ComponentType<{
  onSelect?: (event: Event) => void
  variant?: "default" | "destructive"
  className?: string
  disabled?: boolean
  children?: React.ReactNode
}>

export interface ConversationMenuContext {
  conversation: SidebarConversation
  scope: ConversationRowProps["scope"]
  /** 用它们写菜单项：同一份贡献同时出现在 ··· 下拉和右键菜单里。 */
  Item: MenuItemComponent
  Separator: React.ComponentType
}

export interface ConversationTitleAfterContext {
  conversation: SidebarConversation
}

export interface AgentRuntimeItemMenuContext {
  runtimeId: string
  runtimeName: string
  /** 哪台机器的运行时；本机不给。 */
  machine?: AgentRuntimeItemsProps["machine"]
  /** 用这个智能体新建（与左键一样建好、打开，菜单收起），extra 是附加的新建选项。 */
  pick: (extra?: Pick<NewConversationTarget, "temporary">) => void
  /** 用它写菜单项。 */
  Item: MenuItemComponent
}

export interface ProjectContext {
  project: SidebarProject
  /** 跳到一个路由并记一笔活动。 */
  go: (route: string, what: string) => void
}

export interface ProjectsPanelMenuContext {
  /** 用它写菜单项（右键菜单的项）。 */
  Item: MenuItemComponent
}

export interface ProjectMenuContext extends ProjectContext {
  /** 用它们写菜单项：同一份贡献同时出现在 ··· 下拉和右键菜单里。 */
  Item: MenuItemComponent
  Separator: React.ComponentType
}
