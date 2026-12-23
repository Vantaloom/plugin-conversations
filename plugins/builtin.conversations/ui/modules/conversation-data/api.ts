// 会话数据服务的契约（Cordis 服务 `conversations`）。
//
// 界面插件只认这份契约：`ctx.conversations` / `useConversation(id)`。
// - 数据经 `ConversationsService` 取，提供轮骨架分页、定长 `rounds.idx` 时间轴、
//   按需组展开、Packfile 大输出按段读取、多机合并会话目录与产物真源。

import type { AgentConversationFlowEvent, ShellOutputReader } from "../conversation-flow/api"

/**
 * 子代理会话的状态（宿主维护）：进行中 / 等待中（本轮结束了，但还有它起的后台命令等会叫醒它）/ 完成 / 出错 /
 * 被停止。只有进行中与等待中算「还活着」：侧栏只挂这些子会话，输入框上方的「子代理」只数这些。
 */
export type SubagentStatus = "running" | "waiting" | "finished" | "failed" | "stopped"

export const CONVERSATIONS_SERVICE = "conversations"

export type ConversationLoadPhase = "connecting" | "loading" | "ready" | "error"
export type ConversationTrackMode = "official" | "direct" | "custom"
export type ConversationForkStatus = "" | "running" | "failed" | "corrupted"
export type ConversationRecoveryAction = "retry_fork" | "salvage_minimal" | "force_delete"
export type ForkHandoffDepth = "link_only" | "standard" | "deep"

/** L96：跨机器与跨操作系统工作区挂载记录。 */
export interface RemoteWorkspaceMount {
  nodeId: string
  path: string
  label?: string
  readOnly?: boolean
}

export interface ForkConversationOptions {
  targetRuntime?: string
  targetRuntimeName?: string
  targetTrackMode?: ConversationTrackMode
  targetConnectionPoolKey?: string
  targetLaunchConfigJson?: string
  retainContext?: boolean
  keepLastNRounds?: number
  handoffDepth?: ForkHandoffDepth
  retainAllowedModels?: boolean
  targetModelId?: string
  targetAllowedModelIds?: readonly string[]
  asyncExecution?: boolean
}

export interface ConversationRecord {
  id: string
  title: string
  projectId?: string
  projectTitle?: string
  /** 用哪个自定义智能体开的（没有 = 默认智能体）。 */
  preset?: string
  /** 哪个 agent 运行时在跑它（ACP 插件给的 id；没有 = Vantaloom 自己）。 */
  runtime?: string
  runtimeName?: string
  /** 关联的 PR 号（顶栏小件显示个数，点了打开第一个）。 */
  pullRequests?: readonly number[]
  branch?: string
  /** 跑在哪台机器上（本机为空）。右侧卡片（轨迹 / 文件 / Git / 看板）跟着它走。 */
  machine?: string
  /** L96：授权该会话智能体跨机访问的其他机器 nodeId 清单。 */
  accessibleMachineIds?: string[]
  /** L96：绑定的跨机器工作区挂载。 */
  remoteWorkspaces?: RemoteWorkspaceMount[]
  /** L96：跨机器派生的子代理会话记录父会话所在机器 nodeId。 */
  parentNodeId?: string
  /** 标记完成了（顶栏「…」里的「标记完成」，Ctrl+Shift+E）。 */
  done?: boolean
  pinned?: boolean
  archived?: boolean
  unread?: boolean
  running?: boolean
  pendingApproval?: boolean
  automation?: string
  peer?: boolean
  parentConversationId?: string
  /** 子代理会话：父会话里派它出来的那一行（「分发子代理」那次调用的事件 id）。 */
  parentEventId?: string
  /** 只读：外部智能体进程内部子代理的转写镜像，不能发消息（不显示输入框）。 */
  readOnly?: boolean
  /** 子代理会话的状态（宿主维护，见 subagentAlive）。 */
  subagentStatus?: SubagentStatus
  workspaceRoots?: string[]
  /** 所在的会话文件夹（侧栏「会话」里的文件夹 id）；没有 = 不在任何文件夹里。 */
  folderId?: string
  /** 手动拖拽排序权重（越小越靠前；0 或未设表示未自定义）。 */
  sortOrder?: number
  /** 标签（属性面板里勾）。 */
  tags?: string[]
  /** 谁开的这个会话（属性面板「创建者」）。 */
  createdBy?: string
  createdAt?: number
  updatedAt?: number
  roundCount?: number
  eventCount?: number
  /** 会话在磁盘/事件流上占用的字节体积（来自 ConversationItem.total_volume）。 */
  totalVolume?: number
  /** 订阅了这个会话动态的人（属性面板「订阅者」）。 */
  subscribers?: string[]
  /** 会话锁定的连接轨道与模型池（会话中途禁止跨池切换，仅允许经 Fork 会话切换）。 */
  trackMode?: ConversationTrackMode
  connectionPoolKey?: string
  allowedModelIds?: string[]
  /** E6：这个会话已经有自己的一份可用模型（空的也算）。 */
  allowedModelsInitialized?: boolean
  /** 可作为子代理模型的（allowedModelIds 的子集，按会话）。 */
  subagentModelIds?: string[]
  /** 关掉了「子代理可继承主代理模型」（默认可以继承）。 */
  subagentInheritDisabled?: boolean
  /** 智能体自己的具名子代理槽位 → 模型。 */
  subagentModelSlots?: Record<string, string>
  /** 最近一轮开始时交给智能体的模型 / 思考强度 / 权限模式。 */
  activeModelId?: string
  activeEffort?: string
  activeModeId?: string
  /** 异步 Fork 进度与异常会话隔离状态（running 时侧边栏展示内联进度条且禁止选中）。 */
  forkStatus?: ConversationForkStatus
  forkProgressPct?: number
  forkStageLabel?: string
  forkErrorMessage?: string
  forkSpecJson?: string
  /** 会话创建或 Fork 时刻固化的启动参数快照 JSON。 */
  launchConfigJson?: string
  /** 真实测量的当前上下文已用 Token 数、模型窗口大小与分段拆解 JSON。 */
  contextUsedTokens?: number
  contextWindowTokens?: number
  contextSegmentsJson?: string
  /** 临时会话（L65）：用户多久不发提示词就被整个清理掉。 */
  temporary?: boolean
  /** 用户最后一次发提示词的时刻（所有会话都记）；没发过没有。 */
  lastUserPromptAt?: number
  /** 成为临时会话的时刻。 */
  temporarySince?: number
  /** 到期了但没清理成功的原因。 */
  temporaryCleanupError?: string
}

/** 收件箱条目种类：条件触发的待发送消息 / 干活时直接发出的插话（等智能体读）/ 插件与后台命令的通知。 */
export type InboxItemKind = "scheduled" | "interjection" | "notice"

/** 条件触发：delay = 参照时刻之后过 delayMs（0 = 参照时刻一到）；output_match = 智能体输出里出现 pattern。 */
export interface SendTrigger {
  kind: "delay" | "output_match"
  delayMs?: number
  /** delay 的参照：set（设条件时）/ last_sent（上一条发出去的消息）/ agent_done（智能体这一轮做完）。 */
  anchor?: "set" | "last_sent" | "agent_done"
  pattern?: string
  /** 参照时刻（已确定时）；到点 = armedAt + delayMs。 */
  armedAt?: number
}

/** 会话收件箱里还没交给智能体的一条（落盘在会话里，显示在对话流最下面）。 */
export interface QueuedMessage {
  /** 随这条消息发的附件（对话流里的样子）。 */
  attachments?: AgentConversationFlowEvent["attachments"]
  id: string
  content: string
  kind: InboxItemKind
  /** scheduled 的条件；没有 = 不会发。 */
  trigger?: SendTrigger
  /** notice 的来源与给人看的名字。 */
  source?: string
  sourceLabel?: string
  createdAt?: number
}

export interface ConversationTimelineTick {
  id: string
  startedAt: number
  volume: number
  previewText?: string
  attachments?: AgentConversationFlowEvent["attachments"]
}

/** 会话产物（L68：智能体用 vantaloom_deliver_artifact 交付的文件快照；台账归 conversations）。 */
export interface ConversationArtifact {
  id: string
  conversationId: string
  /** 文件名（同名再交付 = 同一个产物的新版本）。 */
  name: string
  kind: "report" | "image" | "html" | "code" | "table" | "text" | "video" | "file"
  summary: string
  mimeType?: string
  /** 交付（最新一版）的那一轮 = 那一轮用户消息的事件 id。 */
  roundId?: string
  /** 第几版（从 1 起）。 */
  version: number
  /** 交付时读的源文件（绝对路径）。 */
  sourcePath?: string
  /** L96：产物源文件所在的机器 nodeId（空表示会话所在机器）。 */
  sourceNodeId?: string
  /** 快照的字节数。 */
  byteLength: number
  /** 图片 / SVG 的原始宽高（量不出来时没有）。 */
  width?: number
  height?: number
  createdAt: number
  updatedAt: number
}

/** 一个产物的内容（按需读、按产物 id 缓存；同一份状态每次给同一个对象）。 */
export interface ArtifactContentState {
  loading: boolean
  error?: string
  /** 文字内容（文本类产物、SVG、HTML）。 */
  text?: string
  /** 二进制内容（图片、视频、其它）能直接放进 src 的 blob: 地址。 */
  url?: string
}

export interface ConversationSnapshot {
  record: ConversationRecord
  events: AgentConversationFlowEvent[]
  running: boolean
  runStartedAt?: number
  queued: QueuedMessage[]
  status?: ConversationLoadPhase
  errorMessage?: string
  hasEarlier?: boolean
  loadingEarlier?: boolean
  hasMore?: boolean
  loadingLater?: boolean
  totalRounds?: number
  loadedRounds?: number
}

export interface ConversationFolder {
  id: string
  name: string
  /** 父文件夹 id（支持文件夹嵌套；顶层为空或 undefined）。 */
  parentFolderId?: string
  /** 排序权重（越小越靠前）。 */
  sortOrder?: number
}

export interface UpsertFolderOptions {
  parentFolderId?: string
  sortOrder?: number
}

/** 新建一个会话：在哪台机器上、哪个 agent 运行时、用不用自定义智能体的预设。 */
export interface ConversationCreateOptions {
  /** 多机互联的机器 id；不给 = 本机。 */
  machine?: string
  /** L96：初始授权跨机访问的机器列表。 */
  accessibleMachineIds?: readonly string[]
  /** L96：初始绑定的跨机器工作区挂载。 */
  remoteWorkspaces?: readonly RemoteWorkspaceMount[]
  /** L96：父会话所在的机器 id。 */
  parentNodeId?: string
  runtime?: string
  runtimeName?: string
  preset?: string
  title?: string
  trackMode?: ConversationTrackMode
  connectionPoolKey?: string
  launchConfigJson?: string
  /** 建成临时会话（L65）。 */
  temporary?: boolean
  /** 建在哪个工程里（L58，工程的「+」）。 */
  projectId?: string
  projectTitle?: string
  /** 工作文件夹（L58：工程模板的可用文件夹）。 */
  workspaceRoots?: readonly string[]
  /** 这个会话自己的可用模型与子代理设置（L58：工程模板，只给网关档）。 */
  allowedModelIds?: readonly string[]
  subagentModelIds?: readonly string[]
  subagentInheritDisabled?: boolean
}

export interface ConversationSendOptions {
  modelId?: string
  modeId?: string
  effort?: string
  trackMode?: ConversationTrackMode
  /** 随消息发的附件（都已传进会话的 downloads）。 */
  attachments?: readonly SendAttachment[]
}

/** 一条消息带的附件：已上传到会话文件夹 downloads 里的文件。 */
export interface SendAttachment {
  id: string
  name: string
  mimeType: string
  size: number
  /** 正文里指向它的 token 标签（pic_1 / file_2）。 */
  label?: string
  /** 会话 downloads 里的绝对路径。 */
  path: string
  width?: number
  height?: number
  /** 发出那一刻在本页的预览（图片的 data URL）；只用于乐观显示，不发给后端。 */
  previewUrl?: string
}

export interface RollbackInput {
  action: "preview" | "page" | "preference" | "progress" | "status" | "context" | "smart" | "undo" | "recover"
  roundId?: string
  planDigest?: string
  operationId?: string
  choices?: Array<{ key: string; nodeId: string; include?: boolean; overwrite?: boolean; preference?: string }>
  query?: string
  offset?: number
  sort?: string
  signal?: AbortSignal
}

export interface ConversationService {
  rollback(id: string, input: RollbackInput): Promise<import("@vantaloom/contracts").RollbackContextResponse>
  /** 任何会话变了就通知（useSyncExternalStore 用）。 */
  subscribe(listener: () => void): () => void
  /** 一个会话的快照；没变时返回同一个对象。 */
  get(id: string): ConversationSnapshot
  /** 首页（会话面板的首页路由）显示的会话。 */
  readonly homeConversationId: string
  /** 全量会话目录（按最近更新时间降序，含归档项，由侧栏面板自行按视图筛选分组）。 */
  list(): ReadonlyArray<ConversationRecord>
  listStatus(): ConversationLoadPhase
  retryList(): void
  /** 会话能放进的文件夹、能打的标签（属性菜单用）。 */
  folders(): ReadonlyArray<ConversationFolder>
  tags(): ReadonlyArray<string>
  upsertFolder(name: string, id?: string, options?: UpsertFolderOptions): ConversationFolder
  deleteFolder(id: string): void
  upsertTag(tag: string, previousTag?: string): void
  deleteTag(tag: string): void
  truncateAfterRound(id: string, roundId: string, inclusive?: boolean): Promise<void>
  rollbackContext(id: string, roundId: string): Promise<void>
  forkConversation(
    id: string,
    upToRoundId?: string,
    newTitle?: string,
    options?: ForkConversationOptions
  ): Promise<ConversationRecord | null>
  recoverConversation?(id: string, action: ConversationRecoveryAction): Promise<void>

  /** L96（SH-7）：按需拉取跨机深度链接指向的远端会话摘要并合并进前端目录。 */
  ensureRemoteConversationSummary?(machineId: string, convId: string): Promise<ConversationRecord | null>

  /** 新建一个空会话，给回它的记录（会话面板把它排进列表，调用方再跳过去）。 */
  create(options?: ConversationCreateOptions): ConversationRecord
  /** 这次新建的会话，先建的在前（同一份数据每次给同一个数组）。 */
  created(): ReadonlyArray<ConversationRecord>

  /** 改会话自己的属性（重命名、标记完成、置顶、归档、未读、文件夹、标签…）。 */
  update(id: string, patch: Partial<ConversationRecord>): void
  /** 删会话（删前关卡照常）。 */
  deleteConversation(id: string): Promise<boolean>
  markAllRead(): void
  /** 插一条事件（插件加的行类型也行），返回它的 id。 */
  insert(id: string, event: Omit<AgentConversationFlowEvent, "id"> & { id?: string }): string
  remove(id: string, eventId: string): void

  /** 发一条消息（干活时作为插话进收件箱）。 */
  send(id: string, text: string, options?: ConversationSendOptions): void
  /** 最后一轮失败后原地再来一次（同一轮，已做的留着）；没发出去的消息则重新发出。 */
  retryRound(id: string, roundId: string, text: string, options?: ConversationSendOptions): void
  /** 停下正在跑的。 */
  stop(id: string): void
  /** 收件箱整体改写。 */
  setQueue(id: string, queued: QueuedMessage[]): void
  /** 一条条件触发的待发送消息（Tab）。 */
  schedule(id: string, text: string, attachments?: readonly SendAttachment[]): void
  /** 设 / 清一条待发送消息的触发条件。 */
  setSendTrigger(id: string, itemId: string, trigger: SendTrigger | undefined): void
  /** 撤回收件箱里的一条。 */
  retractQueued(id: string, itemId: string): Promise<boolean>
  /** 立刻发出收件箱里的一条。 */
  nudge(id: string, messageId: string, options?: ConversationSendOptions): void
  /** 对一条待审批作出决定。 */
  decideApproval?(id: string, approvalId: string, decision: "approve" | "reject", note?: string): void
  /** 触发会话所属智能体的原生上下文压缩。 */
  compactSession?(id: string, options?: ConversationSendOptions & { commandText?: string }): Promise<boolean>

  /** 四层轮骨架供数扩展。 */
  timeline?(id: string): ReadonlyArray<ConversationTimelineTick> | null
  requestRoundPreview?(id: string, roundId: string): void
  ensureRoundLoaded?(id: string, roundId: string): Promise<void>
  roundNumber?(id: string, roundId: string): number | null | undefined
  findRoundNumber?(id: string, roundId: string): Promise<number | null>
  loadEarlierRounds?(id: string): void
  loadLaterRounds?(id: string): void
  requestRoundEvents?(id: string, roundId: string): void
  requestTraceEvents?(id: string, opts?: { maxRounds?: number; all?: boolean }): void
  readonly readShellOutput?: ShellOutputReader

  /** 会话产物。 */
  artifacts(conversationId?: string): ReadonlyArray<ConversationArtifact>
  artifactsReady?(conversationId: string): boolean
  artifactContent?(artifactId: string, conversationId?: string): ArtifactContentState
}

declare module "cordis" {
  interface Context {
    conversations: ConversationService
  }
}

export {
  useArtifactContent,
  useConversation,
  useConversationArtifacts,
  useConversationArtifactsReady,
  useConversationEvents,
  useConversationFolders,
  useConversationList,
  useConversationListStatus,
  useConversationTags,
  useConversationTimeline,
  useConversations,
  useHomeConversationId,
} from "../../data/hooks"
export { forkAndOpen, type ForkRequest } from "../../data/fork-and-open"
