// 「需要你的输入」卡的提问来源：会话在跑时，还没回答的提问一条一张卡（卡片内容是题目与选项，不是同意 / 拒绝）。

import { MessageCircleQuestionIcon } from "lucide-react"

import type { InputRequest, InputRequestBodyProps, InputRequestSource } from "../modules/input-requests/extension-points"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { QuestionCardBody } from "./question-card-body"
import type { QuestionClient } from "./question-client"
import { NS } from "./i18n"
import { type AgentQuestion, manyQuestionsText, questionOf } from "./question-model"

export function createQuestionSource(client: QuestionClient): InputRequestSource {
  function Body(props: InputRequestBodyProps) {
    return <QuestionCardBody {...props} client={client} />
  }
  return {
    id: "agent-questions",
    order: 20,
    locksComposer: true,
    select(events, { running, live }) {
      if (!running || !live) return []
      const out: InputRequest[] = []
      for (const event of events) {
        const q = questionOf(event)
        if (!q || q.status !== "pending") continue
        out.push({
          id: event.id,
          target: q.id,
          body: "",
          bodyKind: "text",
          // 卡头的说明位：一题时是这题的短标签（不再在题目前另放一个小标签），多题时是提问的总说明。
          caption: q.questions.length > 1 ? manyQuestionsText(q) : q.questions[0]?.header?.trim() || undefined,
          deadline: q.deadlineUnixMs ? { atMs: q.deadlineUnixMs, action: "expire" } : undefined,
          payload: q,
        })
      }
      return out
    },
    decide() {
      // 卡片内容（Body）自己回答。
    },
    Body,
    describe(request) {
      const q = request.payload as AgentQuestion | undefined
      const text = (q && q.questions.length > 1 ? manyQuestionsText(q) : q?.message || q?.questions[0]?.question || "").trim()
      return {
        icon: MessageCircleQuestionIcon,
        status: t(NS, "inbox.status"),
        summary: (text.split("\n")[0] ?? "").trim(),
      }
    },
  }
}
