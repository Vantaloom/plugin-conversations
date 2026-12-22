// 对话流里的提问行：和工具调用行同一种画法——「提问 题目 · 状态」，鼠标划上去有下划线、点开展开；
// 展开后一题一行「问题：回答」，与工具展开区同一字号（问题常规、回答加重），不单独起小字行。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  FlowRunningContext,
  useRowOpen,
} from "../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { answerText, questionOf, type QuestionStatus } from "./question-model"

export function QuestionRow({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const running = React.useContext(FlowRunningContext)
  // 展开态归容器保管，见 row-open-state.tsx。
  const [open, setOpen] = useRowOpen(event.id)
  const q = questionOf(event)
  if (!q) return null
  // 会话没有一轮在跑，就没人在等这道题了（比如提问时重启了）：不再写「等你回答」。
  const status: QuestionStatus = q.status === "pending" && !running ? "cancelled" : q.status
  const answers = new Map((q.answers ?? []).map((a) => [a.id, a]))
  const summary = q.questions.length > 1 ? _t("row.count", { count: q.questions.length }) : (q.questions[0]?.question ?? "")
  // 还在等回答时题目就在「需要你的输入」卡里，这一行不展开；答过 / 跳过 / 作废之后展开看每题的结果。
  const expandable = status !== "pending" && q.questions.length > 0

  return (
    <article className="vtl-agent-event-row" data-kind="question">
      <FlowLineButton expandable={expandable} open={open} onToggle={() => setOpen(!open)}>
        <span>{_t("row.verb")}</span>
        {summary}
        <em className="ml-1.5 text-muted-foreground not-italic">· {_t(`status.${status}`)}</em>
      </FlowLineButton>
      {expandable ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open ? "translate-y-0 grid-rows-[1fr] opacity-100" : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <dl className={EXPANDED_TOOL_DETAIL_CLASS}>
              {q.questions.map((item) => {
                const answer = status === "answered" ? answerText(answers.get(item.id)) || _t("row.noAnswer") : _t(`status.${status}`)
                return (
                  <div key={item.id} className="flex min-w-0 flex-wrap items-baseline">
                    <dt className="min-w-0 break-words">
                      {item.question.trim()}
                      {_t("row.answerSeparator")}
                    </dt>
                    <dd className="min-w-0 font-medium break-words text-foreground">{answer}</dd>
                  </div>
                )
              })}
            </dl>
          </div>
        </div>
      ) : null}
    </article>
  )
}
