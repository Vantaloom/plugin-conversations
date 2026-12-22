// 「需要你的输入」卡上的提问：一题一块——题目、选项按钮（单选 / 多选）、可以自己写的答案（题目的短标签在卡头，见 question-source）。
// 一动手（点选项或打字）就告诉宿主「开始作答了」，时限作废；提交时把结构化答案交回给智能体。

import * as React from "react"
import { CheckIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import { Kbd } from "@vantaloom/ui/components/kbd"
import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"
import type { InputRequestBodyProps } from "../modules/input-requests/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import type { QuestionClient } from "./question-client"
import type { AgentQuestion, AskedQuestion, QuestionAnswer } from "./question-model"

type Draft = Record<string, { selected: string[]; custom: string }>

export function QuestionCardBody({ conversationId, request, onDone, client }: InputRequestBodyProps & { client: QuestionClient }) {
  const _t = useT(NS)
  const question = request.payload as AgentQuestion
  const [draft, setDraft] = React.useState<Draft>({})
  const touchedRef = React.useRef(false)

  const touch = () => {
    if (touchedRef.current || !request.deadline) return
    touchedRef.current = true
    client.touch(conversationId, question.id).catch((err) => toast.error(err instanceof Error ? err.message : String(err)))
  }

  const answered = (q: AskedQuestion) => {
    const d = draft[q.id]
    return Boolean(d && (d.selected.length > 0 || d.custom.trim()))
  }
  const canSubmit = question.questions.every((q) => q.optional || answered(q))

  const submit = () => {
    if (!canSubmit) return
    const answers: QuestionAnswer[] = question.questions.map((q) => {
      const d = draft[q.id] ?? { selected: [], custom: "" }
      return { id: q.id, selected: d.selected, ...(d.custom.trim() ? { custom: d.custom.trim() } : {}) }
    })
    onDone()
    client.answer(conversationId, question.id, answers).catch((err) => toast.error(err instanceof Error ? err.message : String(err)))
  }

  const skip = () => {
    onDone()
    client.skip(conversationId, question.id).catch((err) => toast.error(err instanceof Error ? err.message : String(err)))
  }

  const toggle = (q: AskedQuestion, label: string) => {
    touch()
    setDraft((prev) => {
      const cur = prev[q.id] ?? { selected: [], custom: "" }
      const has = cur.selected.includes(label)
      const selected = q.multiSelect ? (has ? cur.selected.filter((l) => l !== label) : [...cur.selected, label]) : has ? [] : [label]
      return { ...prev, [q.id]: { ...cur, selected } }
    })
  }

  const setCustom = (q: AskedQuestion, custom: string) => {
    touch()
    setDraft((prev) => {
      const cur = prev[q.id] ?? { selected: [], custom: "" }
      // 单选题：写了自己的答案就不再算选了某一项。
      return { ...prev, [q.id]: { selected: q.multiSelect || !custom ? cur.selected : [], custom } }
    })
  }

  const multi = question.questions.length > 1
  const single = multi ? undefined : question.questions[0]
  const customOf = (q: AskedQuestion, className?: string) => (
    <CustomAnswer
      q={q}
      value={draft[q.id]?.custom ?? ""}
      onChange={(text) => setCustom(q, text)}
      onEnter={submit}
      className={className}
    />
  )

  // 和审批卡同一排法：题目与选项直接在卡里（不再套一层灰底），最后一行是「提交 · 跳过 · 其他答案（占满剩余宽度）」；
  // 多题时一题一块、块间一条分隔线，每题的「其他答案」跟在它的选项后面。
  return (
    <div className="flex flex-col">
      <div className="flex max-h-80 flex-col overflow-y-auto px-2.5">
        {question.questions.map((q, index) => (
          <QuestionBlock
            key={q.id}
            q={q}
            divided={index > 0}
            selected={draft[q.id]?.selected ?? []}
            onToggle={(label) => toggle(q, label)}
            custom={multi && q.allowCustom ? customOf(q, "min-w-40 flex-1") : null}
          />
        ))}
      </div>
      <div className="flex min-w-0 items-center gap-1.5 px-1 pb-0.5 pt-1.5">
        <Button type="button" size="sm" disabled={!canSubmit} onClick={submit}>
          {_t("action.submit")}
          <Kbd className="h-4 bg-primary-foreground/15 text-primary-foreground/80">Enter</Kbd>
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={skip}>
          {_t("action.skip")}
        </Button>
        {single?.allowCustom ? customOf(single, "flex-1") : null}
      </div>
    </div>
  )
}

function QuestionBlock({
  q,
  divided,
  selected,
  onToggle,
  custom,
}: {
  q: AskedQuestion
  divided: boolean
  selected: string[]
  onToggle: (label: string) => void
  custom: React.ReactNode
}) {
  const _t = useT(NS)
  const hasOptions = Boolean(q.options && q.options.length > 0)
  return (
    <div className={cn("flex flex-col gap-1.5 py-1.5", divided && "border-t border-border")}>
      <div className="flex min-w-0 items-baseline gap-1.5 text-body text-foreground">
        <span className="min-w-0 break-words">{q.question}</span>
        {q.multiSelect ? <span className="shrink-0 text-muted-foreground">{_t("hint.multi")}</span> : null}
      </div>
      {hasOptions || custom ? (
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          {q.options?.map((option) => {
            const on = selected.includes(option.label)
            const button = (
              <button
                key={option.label}
                type="button"
                aria-pressed={on}
                onClick={() => onToggle(option.label)}
                className={cn(
                  "vtl-press flex h-7 items-center gap-1 rounded-lg border px-2.5 text-label outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/40",
                  on ? "border-primary/60 bg-primary/10 text-foreground" : "border-border bg-background text-foreground/85 hover:bg-muted"
                )}
              >
                {on ? <CheckIcon className="size-3.5" aria-hidden /> : null}
                {option.label}
              </button>
            )
            return option.description ? (
              <Hint key={option.label} label={option.description} side="top">
                {button}
              </Hint>
            ) : (
              button
            )
          })}
          {custom}
        </div>
      ) : null}
    </div>
  )
}

/** 自己写的答案：一行输入框，Enter 提交（输入法组字时不算）；有选项时占位写「其他答案…」。 */
function CustomAnswer({
  q,
  value,
  onChange,
  onEnter,
  className,
}: {
  q: AskedQuestion
  value: string
  onChange: (text: string) => void
  onEnter: () => void
  className?: string
}) {
  const _t = useT(NS)
  return (
    <input
      value={value}
      onChange={(event) => onChange(event.target.value)}
      onKeyDown={(event) => {
        if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
          event.preventDefault()
          onEnter()
        }
      }}
      placeholder={q.options && q.options.length > 0 ? _t("custom.other") : _t("custom.answer")}
      aria-label={q.question}
      className={cn(
        "h-7 min-w-0 rounded-lg border border-border bg-background px-2.5 text-label text-foreground outline-none transition-colors duration-150 placeholder:text-muted-foreground/60 focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30",
        className
      )}
    />
  )
}
