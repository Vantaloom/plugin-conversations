// 对话这一族插件对外开放的全部扩展点（D-06：核心视图都挂在具名能力缝上）。
//
// 对话视图、对话流、输入框、顶栏、会话面板是同一个插件里的几块，和别的插件一样只经这里与各自 extension-points.ts 的 id 说话。
//
// · 缝：ctx.ui.wrap(id, …) 包一层 / ctx.ui.override(id, …) 整块替换，停用即还原；
// · 插槽：ctx.ui.contributeSlot(id, { id, order, render }) 往固定位置加一段界面；
// · 贡献列表：ctx.ui.contribute(listId, entry) 加一条数据；
// · 事件：ctx.emit(CONVERSATION_EVENTS.x, …) 发、ctx.on(…) 接（「在侧边打开」这类跨插件动作）。
//
// id 一律从这里引用——拼错的 id 不会报编译错误，只会让那个扩展静默失效。

import type * as React from "react"
import type { Context, LabelText } from "@vantaloom/workbench-kernel"

import type { ConversationRecord, ConversationSnapshot } from "../conversation-data/api"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowFile,
  AgentDeliverableContext,
  ConversationEventProps,
} from "../conversation-flow/api"
import type { PromptCommandItem } from "../composer/api"

/* -------------------------------------------------------------------------- */
/* 缝 / 插槽                                                                     */
/* -------------------------------------------------------------------------- */

export const CONVERSATION_SEAMS = {
  /** 整个主画布视图（对话 + 分隔线 + 标签页区）。props: ConversationViewProps */
  view: "conversation.view",
  /** 对话这半边的顶栏。props: ConversationPaneProps */
  header: "conversation.header",
  /** 顶栏左边的标题（默认：单击就地改名）。props: ConversationTitleProps */
  title: "conversation.header.title",
  /** 对话流 + 输入框（旧版拼装层）。props: ConversationPaneProps */
  panel: "conversation.panel",
  /** 对话流本身（默认 = 旧版 AgentConversationFlow）。props: 它自己的 props（含 ref） */
  flow: "conversation.flow",
  /** 对话流里的一行（默认 = 按登记表 FLOW_ROWS 挑行来画）。props: ConversationEventProps */
  row: "conversation.row",
  /** 输入框（默认 = 旧版 AgentInputComposer）。props: 它自己的 props */
  composer: "conversation.composer",
} as const

export interface ConversationFileMenuContext {
  conversationId: string
  path: string
  machineId?: string
}

export const CONVERSATION_SLOTS = {
  /** 文件引用、交付物和工具行的文件右键操作。context: ConversationFileMenuContext */
  fileMenu: "conversation.file.menu",
  /** 顶栏标题紧后面的小标（默认：「已完成」）。context: ConversationHeaderContext */
  headerBadges: "conversation.header.badges",
  /** 顶栏标题后面的小件（关联 PR、分支…）。context: ConversationPaneProps */
  headerMeta: "conversation.header.meta",
  /** 顶栏右侧的图标按钮（属性 / 「…」之前）。用 shared/pane-icon-button。context: ConversationPaneProps */
  headerActions: "conversation.header.actions",
  /** 「…」菜单「更多」里的附加项（DropdownMenuItem）。context: ConversationPaneProps */
  headerMenu: "conversation.header.menu",
  /** 属性菜单里的一行（DropdownMenuItem / DropdownMenuSub）。context: ConversationHeaderContext */
  headerProperties: "conversation.header.properties",
  /** 输入框上方的芯片条（默认：旧版的「本机 / workspace / 加文件夹」）。context: ComposerSlotContext */
  composerContextBar: "conversation.composer.context-bar",
  /** 输入框右上角的浮层（默认：旧版的桌宠）。context: ComposerSlotContext */
  composerCorner: "conversation.composer.corner",
  /**
   * 停靠在输入框正上方的卡片（需要用户回应的请求、后台命令面板……）：贴着输入框、宽度同输入框，多个时按 order 从上往下叠；
   * 卡片自己负责进出场（DockPop）。旁问的窄版输入框上方也有。context: ComposerSlotContext
   */
  composerDock: "conversation.composer.dock",
  /** 输入框工具栏的附加按钮（旧版是插件命令的位置）。context: ComposerSlotContext */
  composerToolbar: "conversation.composer.toolbar",
  /**
   * 盖在对话流上的浮层（默认：右侧的轮次时间轴）：贴着对话这一块、不随内容滚动，下边让开输入框；浮层本身不接
   * 指针事件，里面要点的部分自己打开 pointer-events。窄版（旁问）不画。context: FlowOverlayContext
   */
  flowOverlay: "conversation.flow.overlay",
  /**
   * 对话流最下面、跟着内容滚动的一块（默认：收件箱里还没交给智能体的插话、条件发送的消息、通知）。
   * context: FlowFooterContext
   */
  flowFooter: "conversation.flow.footer",
} as const

/** 对话流底部插槽的上下文。 */
export interface FlowFooterContext {
  conversationId: string
  running: boolean
  /** 消息附件图片的读取（会话 downloads 里的文件 → blob URL），和对话流里的用户消息同一份。 */
  deliverable?: AgentDeliverableContext
}

/* -------------------------------------------------------------------------- */
/* 贡献列表                                                                      */
/* -------------------------------------------------------------------------- */

export const CONVERSATION_LISTS = {
  /** 输入框能选的模型（第一项是新会话的默认）。entry: ComposerOptionEntry */
  models: "conversation.models",
  /** 输入框的思考强度档位。entry: ComposerOptionEntry */
  efforts: "conversation.efforts",
  /** 输入框的权限模式（审批 / 自动 / 危险……，由提供会话数据的插件登记）。entry: PermissionModeEntry */
  permissionModes: "conversation.permission-modes",
  /** 输入框里「/」「@」弹出的补全从哪来（技能、文件、会话……各插件一条）；一条都没有时不弹。entry: ComposerCommandSource */
  commandSources: "conversation.command-sources",
  /** 每条回复挂的头像与名字颜色（取第一个）。entry: ConversationIdentityEntry */
  identity: "conversation.identity",
  /** 「…」会话菜单的分区（平铺一段 / 一个二级菜单）。entry: SessionMenuSectionEntry */
  sessionSections: "conversation.session-sections",
  /** 「…」会话菜单的条目（按 section 归到分区里，能被菜单顶上的搜索搜到；同 id 后登记的取代先登记的）。entry: SessionActionEntry */
  sessionActions: "conversation.session-actions",
  /** 「…」会话菜单最底下的统计行。entry: SessionStatEntry */
  sessionStats: "conversation.session-stats",
  /**
   * 「…」按钮右上角的提醒红点（资源占用很高之类）：外部存储，哪个会话该亮、提示气泡里写什么；任何一条亮就画红点，
   * 各条的提示依次接在按钮名字后面。entry: SessionMenuBadgeEntry
   */
  sessionMenuBadges: "conversation.session-menu-badges",
  /**
   * 用户消息「回退」菜单里的动作（点回退按钮弹出、每项长按确认）。内置「回退上下文」；经 Git 回退、经快照引擎同时回退
   * 文件之类由各自的插件登记。entry: RollbackActionEntry
   */
  rollbackActions: "conversation.rollback-actions",
  /**
   * 谁能把输入框锁上（锁着时不能输入、不能发送、不能加附件；草稿原样留着）。智能体在等这个会话回答提问时由
   * 「需要你的输入」锁上（H3）。entry: ComposerLockEntry
   */
  composerLocks: "conversation.composer-locks",
  /**
   * 对话流行内图片（![alt](target) / 图片链接）指向本机或工作区 / 智能体目录路径时的异步读取器（L88）。
   * entry: LocalImageLoaderEntry
   */
  localImageLoaders: "conversation.local-image-loaders",
} as const

export interface LocalImageLoaderEntry {
  id: string
  order?: number
  load: (conversationId: string, target: string) => Promise<string | undefined>
}

/** 一个能锁输入框的来源：外部存储，会话的锁变了就通知。 */
export interface ComposerLockEntry {
  id: string
  subscribe(listener: () => void): () => void
  isLocked(conversationId: string): boolean
}

export interface RollbackActionContext {
  openPreview: () => void
  conversationId: string
  /** 回退到哪条用户消息之前（这条消息连同之后的都回退掉）。 */
  event: AgentConversationFlowEvent
  /**
   * 把一条消息放回输入框（回退上下文时把那条消息原样还给用户）：文字连同它的附件（正文里的 [pic_1] 有对应的附件），
   * 替换输入框里原来的草稿。
   */
  restoreDraft: (message: { text: string; attachments?: AgentConversationFlowEvent["attachments"] }) => void
}

export interface RollbackActionEntry {
  /** 同 id 后登记的取代先登记的。 */
  id: string
  order?: number
  label: LabelText
  icon: React.ComponentType<{ className?: string }>
  /** 智能体在干活时也能做（默认不能：回退要等它停下）。 */
  allowWhileRunning?: boolean
  /** 失败时抛错（宿主弹提示）。 */
  run: (context: RollbackActionContext) => Promise<void>
}

// 对话流里每一行怎么画：由插件往 conversation-flow 的贡献列表 FLOW_ROWS 里登记（见 conversation-flow/extension-points.ts）。

export interface ComposerOptionEntry {
  id: string
  order?: number
  label: LabelText
  description?: string
  disabled?: boolean
}

export interface ComposerCommandSource {
  id: string
  order?: number
  /** 「/」还是「@」后面的补全。 */
  trigger: "slash" | "at"
  /** 按输入的字找候选（conversationId = 这个输入框所在的会话）。 */
  search: (query: string, context: { conversationId: string }) => PromptCommandItem[] | Promise<PromptCommandItem[]>
  /** 选中一条带 argProviderId 的「/」命令后，补它的参数。 */
  args?: (argProviderId: string, query: string, context: { conversationId: string }) => PromptCommandItem[] | Promise<PromptCommandItem[]>
}

export interface PermissionModeEntry extends ComposerOptionEntry {
  icon?: React.ComponentType<{ className?: string }>
  /** 提醒色：warning（琥珀）/ danger（红）。 */
  tone?: "warning" | "danger"
  /** 新会话默认用这一档（没有哪档写了就用第一档）。 */
  isDefault?: boolean
}

export interface ConversationIdentityEntry {
  id: string
  order?: number
  /** 名字颜色的色相（0–360）。 */
  hue: (conversationId: string) => number
  renderAvatar: (conversationId: string, options: { size: number; animate?: boolean }) => React.ReactNode
}

/** 「…」会话菜单的内置分区 id（插件往某个分区里加条目时用；分区本身也能加，见 sessionSections）。 */
export const SESSION_SECTIONS = {
  main: "main",
  openIn: "open-in",
  copy: "copy",
  more: "more",
  feedback: "feedback",
  insight: "insight",
} as const

/** 「…」会话菜单条目执行时拿到的东西。 */
export interface SessionActionContext {
  ctx: Context
  snapshot: ConversationSnapshot
  pane: ConversationPaneProps
  /** 打开标题的改名框。 */
  rename: () => void
}

export interface SessionMenuSectionEntry {
  id: string
  order?: number
  /** items：条目直接平铺（分区之间画分隔线）；submenu：收成一个二级菜单。 */
  kind: "items" | "submenu"
  /** 二级菜单的名字（搜索结果里写成「复制 › 会话链接」）。 */
  label?: LabelText
  icon?: React.ReactNode
  /** 二级菜单末尾再放一个插槽（「更多」放插件的 headerMenu）。 */
  slot?: string
  /** 和上一段之间画分隔线（items 段）。 */
  separatorBefore?: boolean
}

export interface SessionActionEntry {
  id: string
  order?: number
  /** 归到哪个分区（SessionMenuSectionEntry.id）。 */
  section: string
  label: string | ((c: SessionActionContext) => string)
  icon?: React.ReactNode
  /** 显示的快捷键（按键小块）。 */
  shortcut?: string
  /** 按下的键是不是它（顶栏统一监听，命中就执行）。 */
  matchKey?: (event: KeyboardEvent) => boolean
  /** 条目右边的 ⓘ 说明。 */
  info?: LabelText
  destructive?: boolean
  disabled?: (c: SessionActionContext) => boolean
  run: (c: SessionActionContext) => void
}

/** 「…」按钮上的一种提醒：外部存储，变了就通知。 */
export interface SessionMenuBadgeEntry {
  id: string
  order?: number
  subscribe(listener: () => void): () => void
  /** 这个会话该亮时给提示气泡里的几行（谁 · 哪项 · 多少）；不亮给 null。同一会话没变时返回同一个数组。 */
  badgeFor(conversationId: string): readonly string[] | null
}

export interface SessionStatEntry {
  id: string
  order?: number
  label: LabelText
  value: (snapshot: ConversationSnapshot) => React.ReactNode
}

/* -------------------------------------------------------------------------- */
/* 事件：对话里点了什么、要在侧边打开（谁接都行，没人接就什么都不发生）              */
/* -------------------------------------------------------------------------- */

export const CONVERSATION_EVENTS = {
  /** 文件名 → 右侧「文件」标签。 */
  openFile: "conversation/open-file",
  /** 编辑行的「+N −M」→ 右侧「改动」标签，选中这份文件。 */
  openDiff: "conversation/open-diff",
  /** 命令卡片的「在侧边打开」→ 一条命令一个标签。 */
  openCommand: "conversation/open-command",
  /** 探索的文件夹 → 右外栏「文件」卡片。 */
  openFolder: "conversation/open-folder",
  /** 顶栏的关联 PR → 「拉取请求」标签。 */
  openPullRequest: "conversation/open-pull-request",
  /**
   * 往这一组（= 会话）的输入框里加一段文字（接在草稿后面、隔一个空格），再把光标放到末尾。
   * 文件标签的「在对话框内引用」发 `@"路径"`（输入框认得的文件引用写法）。
   */
  insertIntoComposer: "conversation/insert-into-composer",
  /** 回复里的文件引用（L68）：点的时候才去找（工作文件夹、草稿区），找到在标签页打开（带行号跳到那一行），找不到提示。 */
  openFileRef: "conversation/open-file-ref",
  /** 文件引用 / 产物的源文件：「文件」卡片里定位（展开上层文件夹、选中）；不在工作文件夹里或找不到时提示。 */
  revealFileRef: "conversation/reveal-file-ref",
  /** 产物标记 / 产物卡片（L68）：侧边打开这个产物的预览标签页。 */
  openArtifact: "conversation/open-artifact",
} as const

/** 一个文件引用（file-refs.ts 认出来的）：路径照原文（相对的按会话的工作文件夹找）。 */
export interface FileRefRequest {
  path: string
  line?: number
  column?: number
  folder?: boolean
}

export interface OpenArtifactRequest {
  id: string
  name: string
}

export interface OpenCommandRequest {
  groupId: string
  event: AgentConversationFlowEvent
}

declare module "cordis" {
  interface Events {
    "conversation/open-file"(groupId: string, file: AgentConversationFlowFile & { rootId?: string }): void
    "conversation/open-diff"(groupId: string, file: AgentConversationFlowFile): void
    "conversation/open-command"(request: OpenCommandRequest): void
    "conversation/open-folder"(groupId: string, path: string): void
    "conversation/open-pull-request"(groupId: string, number: number): void
    "conversation/insert-into-composer"(groupId: string, text: string): void
    "conversation/open-file-ref"(groupId: string, ref: FileRefRequest): void
    "conversation/reveal-file-ref"(groupId: string, ref: FileRefRequest): void
    "conversation/open-artifact"(groupId: string, artifact: OpenArtifactRequest): void
  }
}

/* -------------------------------------------------------------------------- */
/* props / context                                                              */
/* -------------------------------------------------------------------------- */

export interface ConversationViewProps {
  conversation: ConversationRecord
  /**
   * 换掉对话这半边顶栏下面的内容（对话流 + 输入框）；顶栏照旧。审查页「信息」那一面放拉取请求的文档——
   * 切「信息 / 对话」只换这一块，整个布局不动。
   */
  body?: React.ReactNode
  /** 换掉右边的多标签页：同样的默认宽度、同样拖分隔线改宽 / 双击恢复、同样收起 / 叠放。审查页放拉取请求的信息栏。 */
  side?: React.ReactNode
}

export interface ConversationPaneProps {
  conversation: ConversationRecord
  /** 标签页组（= 会话 id）：对话里点文件就在这组里开标签。 */
  groupId: string
  /** 输入框独立投递目标 id（不给时默认等于 groupId；在多标签页内嵌另一个会话面板时用来区分主输入框与标签页输入框）。 */
  composerId?: string
  /** 窄版（右侧卡片里的旁问）：不显示时间轴、桌宠，输入框只留发送。 */
  compact?: boolean
  /** 只读查看：不显示输入框（会话记录本身是只读的——外部智能体子代理的转写——也一样）。 */
  readOnly?: boolean
}

/** 顶栏里各块共用的上下文：会话快照 + 打开改名框。 */
export interface ConversationHeaderContext {
  pane: ConversationPaneProps
  snapshot: ConversationSnapshot
  rename: () => void
}

export interface ConversationTitleProps {
  conversationId: string
  title: string
  /** 改名框开没开（「…」里的重命名、Ctrl+Alt+R 也会打开它）。 */
  open: boolean
  onOpenChange: (open: boolean) => void
}

export interface ComposerSlotContext extends ConversationPaneProps {
  running: boolean
}

/**
 * 对话流的读位与跳转（给盖在对话流上的浮层用，比如时间轴）。轮 = 一条用户消息和它后面直到下一条用户消息之前的
 * 内容；「正在读哪一轮」的判据见 conversation-flow 的 reading-line.ts（阅读线随滚动单调扫过全部内容，往上滚只会往前、
 * 往下滚只会往后）。
 */
export interface FlowNavigator {
  /** 正在读的那一轮的用户消息 id（没有轮时 undefined）。 */
  getReading(): string | undefined
  /** 读位变了就通知（只在真变了的时候）。 */
  subscribeReading(listener: () => void): () => void
  /** 跳到某一轮：它的用户消息落在阅读线上，落下后正好判成这一轮。 */
  jumpTo(eventId: string): void
  /** 按用户滚动的方式滚对话流（滚轮落在浮层上时转过来）。 */
  scrollBy(dy: number): void
  /**
   * 请对话流在右边留够一条给浮层（32px；对话区宽、右边本来就有这么多空时什么都不动，窄到不够时才把正文让开）。返回撤销。
   */
  reserveGutter(): () => void
}

export interface FlowOverlayContext extends ConversationPaneProps {
  navigator: FlowNavigator
}

export type { ConversationEventProps }
