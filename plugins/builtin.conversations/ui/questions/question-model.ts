// 智能体提问（ACP elicitation/create）在会话事件里的样子：kind "question"，payload.question 由宿主（acp-host）写入。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import { isRoundCutUserEvent } from "../modules/conversation-data/round-cut"
import { isBackgroundWakeNote } from "../flow/agent-conversation-flow/note-folding"
import { NS } from "./i18n"

export interface AskedOption {
  label: string
  description?: string
}

export interface AskedQuestion {
  id: string
  question: string
  header?: string
  multiSelect?: boolean
  options?: AskedOption[]
  allowCustom: boolean
  /** 可以不答（表单里不是必填项）。 */
  optional?: boolean
}

/** 一道题的答案：选了哪些选项、自己写的话。 */
export interface QuestionAnswer {
  id: string
  selected: string[]
  custom?: string
}

export type QuestionStatus = "pending" | "answered" | "skipped" | "expired" | "cancelled"

export interface AgentQuestion {
  /** 宿主里的提问 id（回答时交回去）。 */
  id: string
  message: string
  questions: AskedQuestion[]
  status: QuestionStatus
  /** 开始作答前的时限（作答开始后宿主会去掉它）。 */
  deadlineUnixMs?: number
  answers?: QuestionAnswer[]
}

export function questionOf(event: AgentConversationFlowEvent): AgentQuestion | undefined {
  if (event.kind !== "question") return undefined
  const raw = (event as { question?: unknown }).question
  if (!raw || typeof raw !== "object") return undefined
  const q = raw as Partial<AgentQuestion> & { answers?: unknown }
  if (typeof q.id !== "string" || !q.id.trim() || !Array.isArray(q.questions)) return undefined
  const status = q.status ?? "pending"
  const closed = event.status === "done" || event.status === "failed" || event.forkInherited
  return {
    id: q.id,
    message: typeof q.message === "string" ? q.message : "",
    questions: q.questions as AskedQuestion[],
    status: status === "pending" && closed ? "cancelled" : status,
    deadlineUnixMs: typeof q.deadlineUnixMs === "number" ? q.deadlineUnixMs : undefined,
    answers: answersOf(q.answers),
  }
}

/** 旧轮次没收尾的 pending 不随新一轮复活。宿主清单不带轮首，直接按清单选。 */
export function pendingQuestions(events: readonly AgentConversationFlowEvent[]) {
  const start = events.findLastIndex((e) => isRoundCutUserEvent(e) || isBackgroundWakeNote(e))
  const pending: { event: AgentConversationFlowEvent; question: AgentQuestion }[] = []
  for (let i = start + 1; i < events.length; i++) {
    const event = events[i]!
    const question = questionOf(event)
    if (question?.status === "pending") pending.push({ event, question })
  }
  return pending
}

/** 一次问好几题时的说法：智能体写了总说明就用它，没写就写几个问题。 */
export function manyQuestionsText(q: AgentQuestion): string {
  return q.message.trim() || t(NS, "row.count", { count: q.questions.length })
}

function answersOf(raw: unknown): QuestionAnswer[] | undefined {
  if (!raw || typeof raw !== "object") return undefined
  const list = Array.isArray(raw) ? raw : (raw as { answers?: unknown }).answers
  if (!Array.isArray(list)) return undefined
  return list.filter((a): a is QuestionAnswer => Boolean(a) && typeof (a as QuestionAnswer).id === "string")
}

/** 一道题的答案写成一句话（选项用「、」连起来，自己写的放最后）。 */
export function answerText(answer: QuestionAnswer | undefined): string {
  if (!answer) return ""
  return [...answer.selected, ...(answer.custom?.trim() ? [answer.custom.trim()] : [])].join("、")
}
