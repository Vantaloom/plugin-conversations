// 对话流插件对外的公开面：别的插件只从这里取对话流的类型与共用件。
// 事件格式就是旧版对话流自己的格式（AgentConversationFlowEvent），会话数据服务也用它。
// 扩展点（行的登记表 FLOW_ROWS）在 extension-points.ts。

import type * as React from "react"

import type { AgentConversationFlow } from "../../flow/agent-conversation-flow"

/* -------------------------------------------------------------------------- */
/* 对话流本身                                                                    */
/* -------------------------------------------------------------------------- */

/** 对话流的 props（缝 CONVERSATION_SEAMS.flow 的 props，含 ref）。 */
export type AgentConversationFlowProps = React.ComponentProps<typeof AgentConversationFlow>

export type {
  AgentConversationFlowContextEdit,
  AgentConversationFlowEventKind,
  AgentConversationFlowHandle,
  AgentConversationFlowItemMenuEntry,
  AgentConversationFlowRowActions,
  AgentConversationFlowShellMeta,
} from "../../flow/agent-conversation-flow"
export type { FlowRollbackAction } from "../../flow/agent-conversation-flow/types"
export type { ShellOutputReader } from "../../flow/agent-conversation-flow/shell-output-window"
export type { ConversationEventProps } from "../../flow/agent-conversation-flow/rows/dispatcher"

/** 命令行的语法着色（命令卡片、右侧「命令」标签共用）。 */
export { ShellCommandText } from "../../flow/agent-conversation-flow/shell-highlight"

/** 命令输出窗（ANSI 着色、跟随最新、长输出分页）：命令卡片、后台命令面板共用。 */
export { ShellOutputView } from "../../flow/agent-conversation-flow/shell-output"

/** 代码着色（lezer，语言包按需加载；配色是 --hl-*）：对话里的代码块、文件标签页的代码视图共用。 */
export { useHighlightedCode } from "../../flow/agent-conversation-flow/code-highlight"

/* -------------------------------------------------------------------------- */
/* 行工具箱：画对话流里的一行要用的积木。flow-rows-* 插件用它们画内置的那些行；以后接进来的外部 agent         */
/* （ACP）插件也用同一套，长得才和内置的一样。新的行插件缺什么积木，加到这里（别伸进对话流的内部文件）。        */
/* -------------------------------------------------------------------------- */

/** 事件与行的类型 */
export {
  getFileDisplayName,
  type AgentConversationFlowApprovalRecord,
  type AgentConversationFlowApprovalRequest,
  type AgentConversationFlowApprovalTrail,
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  type AgentConversationFlowGoal,
  type AgentConversationFlowSubagent,
  type AgentConversationFlowToolDiagnostics,
  type AgentDeliverableContext,
  type AgentSessionLinks,
  type SessionLink,
} from "../../flow/agent-conversation-flow/types"

/** 宿主经 React 上下文给行的东西：回复的身份（头像 / 名字）、行是不是嵌在组里、「在侧边打开」 */
export { type FlowIdentity, FlowIdentityContext, FlowNestedContext, FlowRunningContext } from "../../flow/agent-conversation-flow/identity"
export { type FlowSideActions, FlowSideActionsContext } from "../../flow/agent-conversation-flow/side-actions"
/** 这条对话流是哪个会话、哪组标签页（行发跨插件动作时带上，见 flow-location.ts） */
export { type FlowLocation, FlowLocationContext } from "../../flow/agent-conversation-flow/flow-location"

/** 一行的骨架：可点的整行按钮（带下拉箭头、悬停加深）、放不下时渐隐的文字、运行中的计时 */
export { FlowLineButton } from "../../flow/agent-conversation-flow/rows/flow-line"
/** 自己画线（不用 FlowLineButton）的行在线开头放它：并进来的思考与审批结果（见 rows/row-lead.tsx）。 */
export { FlowRowLeadPrefix } from "../../flow/agent-conversation-flow/rows/row-lead"
/** 一次计划调用 + 紧随其后发布的整份计划 → 一条（调用带上完整步骤）。轨迹也用它，免得同一次更新出两行。 */
export { foldPlans } from "../../flow/agent-conversation-flow/helpers/plan-folding"
/** 还在等用户批准的调用（事件 id）：它们还没开始跑。 */
export { callsAwaitingApproval } from "../../flow/agent-conversation-flow/helpers/lead-folding"
/** 一条命令的审批经过：一句话、写全文的样子、轨迹里这一行要不要写。 */
export { approvalLine, hasApprovalLine } from "../../flow/agent-conversation-flow/approval/approval-line"
export { ApprovalText } from "../../flow/agent-conversation-flow/approval/approval-text"
/** 用时：320ms / 6.2s / 1m 41s。 */
export { formatDuration } from "../../flow/agent-conversation-flow/approval/duration"
export { FadeText } from "../../flow/agent-conversation-flow/rows/fade-text"
export { ToolRunElapsed } from "../../flow/agent-conversation-flow/rows/tool-run-elapsed"

/** 行的展开 / 收起状态（跨虚拟列表重挂也记得） */
export { useRowOpen } from "./row-open-state"
export { FlowRowActionItems, FlowRowActionsContext, UserAttachmentChip } from "../../flow/agent-conversation-flow/rows/menu"

/** 可展开的一行、展开内容的样式、限高可滚的思考框 */
export { ExpandableEventLine, LazyRoundLoaderContext } from "../../flow/agent-conversation-flow/rows/groups"
export { EXPANDED_TOOL_DETAIL_CLASS, ThoughtScrollBox } from "../../flow/agent-conversation-flow/rows/misc-lines"

/** 工具结果（命令卡片 / 结果列表） */
export { ToolResultView } from "../../flow/agent-conversation-flow/rows/tool-results"

/** 系统提醒的预览 */
export { NotePeekRow } from "../../flow/agent-conversation-flow/rows/note-peek"

/** Markdown 渲染（回复正文、来信正文都用它） */
export { AgentMarkdown, DeliverableImage, loadKatex, MermaidDiagram } from "../../flow/agent-conversation-flow/markdown"

/** 改动文件列表弹窗 */
export { ChangeFilesDialog, changeTotals, COLLAPSED_CHANGE_FILES_THRESHOLD } from "../../flow/agent-conversation-flow/change-files-dialog"

/** 事件的小工具（工具调用是不是还在跑、计划 / 浏览器 / 编排调用的动作说法） */
export {
  browserCategoryAction,
  isRunningToolEvent,
  orchestrationHint,
  planCategoryAction,
  stripPlanGlyph,
} from "../../flow/agent-conversation-flow/helpers"
