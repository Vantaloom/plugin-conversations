import type * as React from "react"

import type {
  AgentConversationFlowApprovalRequest,
  AgentConversationFlowApprovalTrail,
  AgentConversationFlowFile,
  AgentConversationFlowShellMeta,
  AgentConversationFlowToolDiagnostics,
} from "./tool-and-approval-meta"

export type AgentConversationFlowEventKind =
  | "user"
  | "assistant"
  | "thought"
  | "tool"
  | "change"
  | "read"
  | "search"
  | "verify"
  | "subagent"
  | "error"
  | "done"
  | "approval"
  | "limit"
  | "compression"
  | "context-inherited"
  | "quota-wait"
  | "plan"
  | "plan-task"
  | "plan-question"
  | "question"
  | "plan-approval"
  | "plan-compact"
  | "plan-answer"
  | "plan-decision"
  | "task"
  | "browser"
  | "skill"
  | "memory"
  | "agent"
  | "system-note"
  | "roundgroup"
  | "roundstatus"
  | "artifacts"
  | "report"
  | "view"
  | "plugin-call"
  | `plugin:${string}`

export type AgentConversationFlowSubagent = {
  background?: boolean
  id: string
  title: string
  /** 后端按入参定的动作（一个工具名多个动作时，L81）：stop / list / orchestrate / manage。 */
  action?: string
  subagentType?: string
  name?: string
  model?: string
  modelLabel?: string
  effortLabel?: string
  ownerMachineId?: string
  activity?: string
  toolActivities?: string[]
  detail?: string
  status?: string
  result?: string
  isRunning?: boolean
  isStreaming?: boolean
  events?: AgentConversationFlowEvent[]
  inline?: boolean
  tokens?: number
  contextTokens?: number
  toolCount?: number
  runtimeMs?: number
}

export type AgentConversationFlowNoteEntry = {
  kind?: string
  from?: string
  fromTitle?: string
  body: string
}

export type AgentConversationFlowPlanStep = {
  text: string
  status: "pending" | "in_progress" | "completed"
}

/**
 * 智能体的目标（L81，Codex Goals / Claude Code /goal）：kind 为 plan、带这个快照的一行（不带 planSteps，组头的
 * 「步骤 x/y」与任务卡不受它影响）。字段对齐后端 acp.GoalSnapshot。
 */
export type AgentConversationFlowGoal = {
  objective: string
  status: "proposed" | "active" | "paused" | "blocked" | "budget_limited" | "usage_limited" | "complete" | "cleared" | (string & {})
  iterations?: number
  lastReason?: string
  tokenBudget?: number
  tokensUsed?: number
  timeUsedSeconds?: number
}

export type AgentConversationFlowPlanQuestion = {
  id: string
  text: string
  options?: string[]
}

export type AgentConversationFlowAttachment = {
  kind: "image" | "file" | "card" | "workspace"
  name: string
  mimeType?: string
  url?: string
  ref?: string
  ext?: string
  cardKind?: string
  label?: string
  path?: string
  fileCount?: number
  totalBytes?: number
  note?: string
  width?: number
  height?: number
}

export type AgentConversationFlowQuote = {
  label: string
  text: string
  source?: string
}

export type AgentConversationFlowDesignChange = {
  selector: string
  elementLabel: string
  text?: string
  props: Array<{ prop: string; from?: string; to: string }>
}

/** 对话流里的一个会话产物（L68：智能体交付的文件快照；卡片行与产物 token 用）。 */
export type FlowArtifact = {
  id: string
  name: string
  kind: string
  mimeType?: string
  /** 交付（最新一版）的那一轮。 */
  roundId?: string
  /** 图片 / SVG 的原始宽高。 */
  width?: number
  height?: number
  /** 最新一版的时间：内容缓存按它认版本。 */
  updatedAt: number
}

export type AgentConversationFlowEvent = {
  id: string
  kind: AgentConversationFlowEventKind
  title: string
  detail?: string
  actionLabel?: string
  meta?: string
  status?: "running" | "done" | "queued" | "failed" | "retried" | "pending"
  startedAtMs?: number
  callIds?: string[]
  roundId?: string
  /** kind = "artifacts"（对话流自己插的一行）：这一轮交付的产物，按交付顺序。 */
  artifacts?: readonly FlowArtifact[]
  runId?: string
  round?: number
  operation?: string
  toolPhase?:
    | "preparing"
    | "queued"
    | "approving"
    | "executing"
    | "completed"
    | "failed"
    | "stopped"
    | "interrupted"
    // L75 危险反思：正在反思（整行黄）、反思后放行（命令末尾一个勾）、反思后取消（红）。
    | "reflecting"
    | "reflected"
    | "reflection-cancelled"
  interruption?: "unknown" | "aborted"
  isStreaming?: boolean
  streamOmittedChars?: number
  retryable?: boolean
  isTailError?: boolean
  repeatCount?: number
  retryAttempt?: number
  retryAtMs?: number
  retryMax?: number
  httpStatus?: number
  mode?: string
  modelRef?: string
  screenshotPath?: string
  files?: AgentConversationFlowFile[]
  additions?: number
  deletions?: number
  diff?: string
  mutationId?: string
  subagents?: AgentConversationFlowSubagent[]
  shellMeta?: AgentConversationFlowShellMeta
  diagnostics?: AgentConversationFlowToolDiagnostics
  groupedEvents?: AgentConversationFlowEvent[]
  lazyRoundId?: string
  lazyInlineHistory?: boolean
  /** 历史过程尚未返回。唤醒来信等已知行可以先显示。 */
  lazyPending?: boolean
  lazyLoading?: boolean
  realTokens?: number
  rowKey?: string
  liveRound?: boolean
  liveActivity?: string
  liveStartedAt?: number
  roundMailCount?: number
  /** 过程组属于哪一轮（那一轮开头那条用户消息 / 来信的 id）。 */
  roundOwner?: string
  /** 「工作中 / 工作了」被排版插件挪去别处了，过程组的标题不再写它（round-layout.ts）。 */
  statusDetached?: boolean
  durationMs?: number
  /** 压缩上下文（kind = compression）时智能体报的：怎么触发的、压缩前后多少 token（实测）、留在上下文里的摘要。 */
  compaction?: { trigger?: string; preTokens?: number; postTokens?: number; summary?: string }
  createdAt?: number
  modelLabel?: string
  forkInherited?: boolean
  attachments?: AgentConversationFlowAttachment[]
  quotes?: AgentConversationFlowQuote[]
  designChanges?: AgentConversationFlowDesignChange[]
  planDocPath?: string
  specPath?: string
  applied?: string[]
  planSteps?: AgentConversationFlowPlanStep[]
  /** 目标行（kind 为 plan）：智能体目标的快照，见 AgentConversationFlowGoal。 */
  goal?: AgentConversationFlowGoal
  activeNodeId?: string
  questions?: AgentConversationFlowPlanQuestion[]
  approvalId?: string
  /** 审批事件：要批的是什么（命令原文、目的）与用户决定时附的话。 */
  approval?: AgentConversationFlowApprovalRequest
  /** 这次调用是怎么放行或拒绝的（轨迹里命令下面那一行）。 */
  approvalTrail?: AgentConversationFlowApprovalTrail
  /**
   * 显示层派生（helpers/lead-folding.ts）：这次调用经过用户审批的结果——审批不单独占行，结果标在调用这一行的前面。
   */
  approvalOutcome?: { decision: "approved" | "rejected"; note?: string }
  /** 显示层派生：紧挨在这次调用前面的思考（合进这一行：「思考 3s 并 运行 …」，点「思考」看内容）。 */
  leadThoughts?: AgentConversationFlowEvent[]
  /** 显示层派生：连着的几段思考并成一行时，一共几段。 */
  thoughtCount?: number
  summary?: string
  decision?: "approved" | "rejected"
  feedback?: string
  questionId?: string
  questionText?: string
  answer?: string
  keepFileRefs?: number
  tasks?: { id: string; title: string; status: string; detail?: string }[]
  peerConversationId?: string
  peerTitle?: string
  delivered?: boolean
  woke?: boolean
  issueId?: string
  askAnswers?: { question: string; answer: string }[]
  /** 送进正在跑的那一轮的用户消息（智能体两步之间读到的插话）：属于那一轮，不另起一轮。 */
  inRound?: boolean
  /** 用户消息怎么来的（payload）：interjection = 插话、scheduled = 条件发送、nudge 等。 */
  source?: string
  translation?: { title?: string; detail?: string }
  loopPause?: {
    pauseType: string
    iteration?: number
    maxIterations?: number
  }
  noteKind?: string
  noteEntries?: AgentConversationFlowNoteEntry[]
  mailChannel?: string
  mailFrom?: string
  mailFromId?: string
  mailId?: string
  wakeAnchor?: boolean
  reflection?: {
    phase: "running" | "confirmed" | "cancelled" | "undecided" | "stopped"
    toolCallId?: string
    command?: string
    reason?: string
    failure?: string
    scores?: {
      domain: string
      label: string
      probability: number
      raised?: boolean
    }[]
    rounds?: number
    elapsedMs?: number
  }
  origin?: string
  originTitle?: string
  senderUserId?: string
  senderName?: string
  senderColor?: string
  senderAtMs?: number
  senderUnattributed?: boolean
  external?: {
    deliveryId?: string
    pluginId: string
    channel?: string
    channelLabel?: string
    userId?: string
    userName?: string
    bindingKey?: string
    atMs?: number
  }
  payload?: Record<string, unknown>
}

export type AgentConversationFlowLabels = {
  assistantName?: string
  userName?: string
  recall?: string
  branch?: string
  copy?: string
  copyReply?: string
  scrollReplyToTop?: string
  more?: string
  expand?: string
  collapse?: string
  completed?: string
  thinking?: string
}

export type AgentConversationFlowHandle = {
  scrollToEvent: (eventId: string) => boolean
  scrollToReading: (eventId: string) => boolean
  scrollBy: (dy: number) => void
  scrollToBottom: () => void
}

export type AgentConversationFlowItemMenuEntry = {
  id: string
  group: string
  icon?: React.ComponentType<{ className?: string }>
  label: string
  disabled?: boolean
  onSelect: () => void
}

export type AgentConversationFlowRowActions = (
  event: AgentConversationFlowEvent,
  selection: string
) => readonly AgentConversationFlowItemMenuEntry[]

export type AgentConversationFlowContextEdit = {
  selected: ReadonlySet<string>
  edits: Readonly<Record<string, string>>
  canSelect: (event: AgentConversationFlowEvent) => boolean
  canEdit: (event: AgentConversationFlowEvent) => boolean
  onSelect: (eventId: string, mode: "toggle" | "range", orderedIds: readonly string[]) => void
  onRequestEdit: (event: AgentConversationFlowEvent) => void
  exiting?: boolean
}
