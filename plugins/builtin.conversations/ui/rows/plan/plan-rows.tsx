// 计划与任务的几种行（从旧版 misc-lines 原样搬来）。

import { ChevronRightIcon, CheckIcon, CircleDotIcon, CircleIcon } from "lucide-react"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  type AgentConversationFlowEvent,
  EXPANDED_TOOL_DETAIL_CLASS,
  FlowLineButton,
  planCategoryAction,
  stripPlanGlyph,
  useRowOpen,
} from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"
import { usePlanViewAction } from "./use-plan-view-action"

// TaskEventLine renders a `task` snapshot event as a COMPACT single line: a bold
// 「任务」category + the done/total count + a one-line preview of the active
// (in_progress) task — falling back to the first pending one, else the last
// task. Clicking the line opens the task list in whichever plugin registered a
// "tasks" viewer (PLAN_VIEWERS); with none registered the line is not clickable.
// The full checklist is the viewer's job, never dumped inline.
function TaskEventLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const openTasks = usePlanViewAction("tasks")
  const tasks = event.tasks ?? []
  const total = tasks.length
  const done = tasks.filter((task) => task.status === "done").length

  // Active task preview: prefer the in_progress one, then the first pending,
  // then the last task in the list (so a fully-done list still shows something).
  const preview =
    tasks.find((task) => task.status === "in_progress") ??
    tasks.find((task) => task.status === "pending") ??
    tasks[total - 1]

  return (
    <article className="vtl-agent-event-row" data-kind="task">
      <FlowLineButton expandable={false} onActivate={openTasks ? () => openTasks(event) : undefined}>
        <span>{_t("label.tasks")}</span>
        <span className="tabular-nums">
          {done}/{total}
        </span>
        {preview ? (
          <em className="truncate text-muted-foreground">{preview.title}</em>
        ) : (
          <em className="text-muted-foreground">{_t("empty.noTasks")}</em>
        )}
      </FlowLineButton>
    </article>
  )
}

function PlanEventLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  // 「查看规格 / 查看计划」交给登记了对应查看器的插件（PLAN_VIEWERS）；没人登记就不画这个入口。
  const viewSpec = usePlanViewAction("spec")
  const viewPlan = usePlanViewAction("plan")
  // Pause anchors (question / approval) default to open so the user sees what
  // they're being asked / what awaits approval without an extra click.
  // isAnchor 只当**默认值**（用户没碰过就跟着它），展开态本身归容器保管
  // （见 row-open-state.tsx）。
  const isAnchor =
    event.kind === "plan-question" || event.kind === "plan-approval"
  const [open, setOpen] = useRowOpen(event.id, isAnchor)

  const { category, action } = planCategoryAction(event)

  // Open-pane affordance shown inside the expanded content.
  const specPath = event.specPath
  const openSpec = specPath && viewSpec ? () => viewSpec(event, specPath) : undefined
  const openPlan =
    !specPath &&
    viewPlan &&
    (event.kind === "plan" ||
      event.kind === "plan-approval" ||
      Boolean(event.planDocPath))
      ? () => viewPlan(event, event.planDocPath)
      : undefined
  const onOpenView = openSpec ?? openPlan
  const openLabel = openSpec ? _t("action.viewSpec") : _t("action.viewPlan")

  const applied = event.applied ?? []
  const steps = event.planSteps ?? []
  const stepsDone = steps.filter((step) => step.status === "completed").length
  const questions = event.questions ?? []
  const detail = event.detail?.trim() ?? ""

  const hasExpandable =
    Boolean(detail) ||
    applied.length > 0 ||
    steps.length > 0 ||
    questions.length > 0 ||
    Boolean(onOpenView) ||
    typeof event.keepFileRefs === "number"

  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <FlowLineButton
        expandable={hasExpandable}
        open={open}
        onToggle={() => setOpen(!open)}
      >
        <span>{category}</span>
        {action}
        {steps.length > 0 ? (
          <em className="ml-1.5 text-muted-foreground tabular-nums">
            {stepsDone}/{steps.length}
          </em>
        ) : null}
      </FlowLineButton>
      {hasExpandable ? (
        <div
          className={cn(
            "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
            open
              ? "translate-y-0 grid-rows-[1fr] opacity-100"
              : "-translate-y-1 grid-rows-[0fr] opacity-0"
          )}
        >
          <div className="min-h-0 overflow-hidden">
            <div className={EXPANDED_TOOL_DETAIL_CLASS}>
              {/* plan-question: numbered question rows; options expand on click */}
              {questions.length > 0 ? (
                <ul>
                  {questions.map((question, index) => (
                    <PlanQuestionItem
                      key={question.id || `${event.id}-q-${index}`}
                      rowId={`${event.id}:q:${question.id || index}`}
                      index={index}
                      text={question.text}
                      options={question.options}
                    />
                  ))}
                </ul>
              ) : detail ? (
                <p className="break-words whitespace-pre-wrap">{detail}</p>
              ) : null}

              {steps.length > 0 ? (
                <ol className="space-y-0.5">
                  {steps.map((step, index) => (
                    <li
                      key={`${event.id}-step-${index}`}
                      className="flex min-w-0 items-start gap-1.5"
                    >
                      {step.status === "completed" ? (
                        <CheckIcon
                          aria-label={_t("status.done")}
                          className="mt-1 size-3 shrink-0 text-success-ink"
                        />
                      ) : step.status === "in_progress" ? (
                        <CircleDotIcon
                          aria-label={_t("status.inProgress")}
                          className="mt-1 size-3 shrink-0 text-primary"
                        />
                      ) : (
                        <CircleIcon
                          aria-label={_t("status.todo")}
                          className="mt-1 size-3 shrink-0 text-muted-foreground/60"
                        />
                      )}
                      <span
                        className={cn(
                          "min-w-0 break-words",
                          step.status === "in_progress" && "text-foreground"
                        )}
                      >
                        {step.text}
                      </span>
                    </li>
                  ))}
                </ol>
              ) : null}

              {/* plan-compact: file refs kept across the compaction */}
              {typeof event.keepFileRefs === "number" ? (
                <p>{_t("keepFileRefs", { count: event.keepFileRefs })}</p>
              ) : null}

              {/* plan-task: the applied task ops */}
              {applied.length > 0 ? (
                <ul className="space-y-0.5">
                  {applied.map((item, index) => (
                    <li
                      key={`${event.id}-applied-${index}`}
                      className="flex min-w-0 items-center gap-1"
                    >
                      <CheckIcon
                        aria-hidden
                        className="size-3 shrink-0 text-success-ink"
                      />
                      <span className="min-w-0 truncate">{item}</span>
                    </li>
                  ))}
                </ul>
              ) : null}

              {/* open-pane click-through (plan doc / spec viewer) */}
              {onOpenView ? (
                <button
                  type="button"
                  className="text-sky-teal hover:underline"
                  onClick={onOpenView}
                >
                  {openLabel}
                </button>
              ) : null}
            </div>
          </div>
        </div>
      ) : null}
    </article>
  )
}

// PlanQuestionItem: one numbered question row inside a plan-question entry.
// The question line matches the standard tool-row type scale; its options stay
// collapsed until the row is clicked (next-level disclosure).
function PlanQuestionItem({
  rowId,
  index,
  text,
  options,
}: {
  /** 展开态在容器行表里的键（一条 plan-question 里有多个问题）。 */
  rowId: string
  index: number
  text: string
  options?: string[]
}) {
  const _t = useT(NS)
  const [open, setOpen] = useRowOpen(rowId)
  const hasOptions = Boolean(options && options.length > 0)
  return (
    <li>
      <button
        type="button"
        className={cn(
          "flex w-full min-w-0 items-center gap-1.5 rounded-lg px-1 py-0.5 text-left text-sm text-foreground/80",
          hasOptions && "transition-colors hover:bg-muted/50"
        )}
        onClick={() => hasOptions && setOpen(!open)}
        aria-expanded={open}
      >
        <span className="shrink-0 text-muted-foreground/60 tabular-nums">
          {index + 1}.
        </span>
        <span className="min-w-0 flex-1 break-words">{text}</span>
        {hasOptions ? (
          <>
            <span className="shrink-0 text-label text-muted-foreground/55">
              {options?.length}  {_t("unit.item")}</span>
            <ChevronRightIcon
              className={cn(
                "size-3 shrink-0 text-muted-foreground/50 transition-transform",
                open && "rotate-90"
              )}
            />
          </>
        ) : null}
      </button>
      {hasOptions && open ? (
        <div className="mt-0.5 mb-1 ml-5 flex flex-wrap gap-1">
          {options?.map((option, optionIndex) => (
            <span
              key={`${index}-o-${optionIndex}`}
              className="rounded-md border border-border/60 px-1.5 py-0.5 text-label text-muted-foreground"
            >
              {option}
            </span>
          ))}
        </div>
      ) : null}
    </li>
  )
}

// PlanResultLine renders the USER-side plan results (an answer to a plan
// question, or an approval decision) as a compact one-line status marker — no
// bold tool-category treatment, since these are not tool calls.
function PlanResultLine({ event }: { event: AgentConversationFlowEvent }) {
  const text = stripPlanGlyph(event.title)
  return (
    <article className="vtl-agent-event-row" data-kind={event.kind}>
      <p className="vtl-agent-action-line">
        {text}
        {event.detail?.trim() ? <em>{event.detail.trim()}</em> : null}
      </p>
    </article>
  )
}

export { TaskEventLine, PlanEventLine, PlanResultLine }
