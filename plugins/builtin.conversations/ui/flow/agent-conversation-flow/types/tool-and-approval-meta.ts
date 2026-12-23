export type AgentConversationFlowFile = {
  id?: string
  name: string
  machineId?: string
  path?: string
  lines?: string
  meta?: string
  diff?: string
  kind?: string
  mutationId?: string
  additions?: number
  deletions?: number
}

export type AgentConversationFlowToolDiagnostics = {
  toolName?: string
  toolCallId?: string
  rawInput?: string
  rawOutput?: string
  rawOutputBytes?: number
  outputTruncated?: boolean
  timing?: {
    inputStartedAt?: number
    inputCompletedAt?: number
    approvedAt?: number
    executionStartedAt?: number
    completedAt?: number
  }
  environment?: Record<string, string>
}

export type AgentConversationFlowShellMeta = {
  command?: string
  commandId?: string
  logId?: string
  cwd?: string
  status?: string
  stopReason?: string
  exitCode?: number
  durationMs?: number
  mutationId?: string
  additions?: number
  deletions?: number
  kind?: string
  totalMs?: number
  startedAtMs?: number
  /** 智能体声明的命令目的（用户语言，≤20 字）：行上写它，不写长命令。 */
  purpose?: string
  /** 受监管进程的 id（后台命令在输入框上方的停靠面板里按它管理）。 */
  shellId?: string
  /** 调用返回后命令还在后台跑。 */
  background?: boolean
  /** vantaloom_process_* 与会话终端（vantaloom_terminal_*）的动作：看输出 / 写输入 / 结束 / 打开 / 关闭。 */
  processAction?: "output" | "input" | "kill" | "open" | "close"
  /** vantaloom_process_input 写进去的内容。 */
  input?: string
}

/** 审批事件 payload 里的审批信息（命令类审批带命令原文与目的；用户决定时附的话写回 decisionNote）。 */
export type AgentConversationFlowApprovalRequest = {
  id: string
  toolName?: string
  command?: string
  purpose?: string
  summary?: string
  /** 工具自己声明的风险级（system_exec / destructive / external_network……）。 */
  risk?: string
  /** 自动审批的分类（risky / dangerous……）；它没看过时按工具声明的风险级粗分。 */
  classification?: string
  /** 自动审批在这次调用里找到的风险因素；没有这一项 = 它没看过。 */
  riskFactors?: string[]
  decisionNote?: string
  /** 审批设置开了倒计时：到这个时刻还没回应就按 timeoutAction 自动决定。 */
  deadlineUnixMs?: number
  /** ai：到点由审批模型二次裁决（自动审批的预筛交人工卡，L75）。 */
  timeoutAction?: "approve" | "reject" | "ai"
  /** 自动审批要这张卡时写的理由（护栏窗口、预筛交人工、审批模型没打通……，L75）。 */
  gateReason?: string
  /** 是倒计时走完自动决定的。 */
  timedOut?: boolean
}

/**
 * 一次调用是怎么放行或拒绝的（后端写在调用自己的事件上，不是审批卡那一条）。
 * source：unrestricted 危险模式 / allowlist 白名单 / granted 始终允许过 / rule 策略规则（note 是规则名）/ policy 默认策略 /
 * agentAuto 智能体的自动模式自己审查 / agentSelf 智能体没有请求审批 / gate 自动审批（record 是整条记录）/ user 用户点的 /
 * timeout 审批卡到点 / unreadable 记录读不出来（note 是报错）。
 */
export type AgentConversationFlowApprovalTrail = {
  source: string
  /** executed | rejected | refused（硬拒绝或策略不许）| stopped（没等到决定，运行就停了）。 */
  outcome: string
  /** 用户附的话、规则名。 */
  note?: string
  /** 自动审批没答上来时它报的错。 */
  gateError?: string
  record?: AgentConversationFlowApprovalRecord
}

/** 自动审批的一条记录（proto GateRecord 的 JSON，空值不写）。 */
export type AgentConversationFlowApprovalRecord = {
  safety?: string
  reason?: string
  riskFactors?: string[]
  gate?: string
  decidedBy?: string
  decisionNote?: string
  jevMs?: number
  judgeMs?: number
  reflectionMs?: number
  humanMs?: number
  semanticSource?: string
  semanticHigh?: boolean
  scores?: Array<{ domain: string; probability?: number }>
  /** 「代码」或「代码: 原文」，如 timeout、error: HTTP 500。 */
  jevAbsentReason?: string
  /** confirm | cancel | stopped | undecided: 原因。 */
  reflectionVerdict?: string
}

export type ToolResultRow = {
  key: string
  label: string
  level: number
  kind: "file" | "folder" | "hint" | "plain"
  meta?: string
  file?: AgentConversationFlowFile
  branch?: {
    ancestorLines: boolean[]
    isLast: boolean
  }
}
