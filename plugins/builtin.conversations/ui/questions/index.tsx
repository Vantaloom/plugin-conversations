// 智能体提问（builtin.agent-questions）：智能体用 ask_user（ACP elicitation/create）一次问几道题——单选、多选、
// 选项加自己写的答案、可设时限。等回答时题目画在输入框上方「需要你的输入」卡里（来源登记在 input-requests）；
// 对话流里是一行「提问 · 状态」，回答之后下面写工整的问与答。答案经 acp-host 结构化地交还给智能体。

import { MessageCircleQuestionIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import {
  FLOW_EVENT_FILTERS,
  FLOW_ROWS,
  type FlowEventFilterEntry,
  type FlowRowEntry,
} from "../modules/conversation-flow/extension-points"
import { INPUT_REQUEST_LISTS, type InputRequestSource } from "../modules/input-requests/extension-points"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

import { MESSAGES, NS } from "./i18n"
import { QuestionClient } from "./question-client"
import { QuestionRow } from "./question-row"
import { createQuestionSource } from "./question-source"

/** 经 elicitation/create 提问的工具（小写）：调用本身不占行。Vantaloom ask_user、Claude Code AskUserQuestion、
 *  Codex request_user_input、Antigravity ask_question。 */
const ELICITING_TOOLS = new Set(["ask_user", "askuserquestion", "request_user_input", "ask_question"])

export const inject = ["ui", "backend", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  const client = new QuestionClient(ctx)
  ctx.ui.contribute<InputRequestSource>(INPUT_REQUEST_LISTS.sources, createQuestionSource(client))
  // 提问工具这次调用本身不另占一行：问题与回答由下面的提问行展示（轨迹里照常能看到调用）。
  ctx.ui.contribute<FlowEventFilterEntry>(FLOW_EVENT_FILTERS, {
    id: "ask-user-call",
    hide: (event) => {
      if (event.kind === "question") return false
      const meta = (event as { toolMeta?: { toolName?: string; originToolName?: string } }).toolMeta
      return ELICITING_TOOLS.has((meta?.toolName ?? "").toLowerCase()) || ELICITING_TOOLS.has((meta?.originToolName ?? "").toLowerCase())
    },
  })
  ctx.ui.contribute<FlowRowEntry>(FLOW_ROWS, {
    id: "question",
    kinds: ["question"],
    fold: "anchor",
    render: ({ event }) => <QuestionRow event={event} />,
  })
}
