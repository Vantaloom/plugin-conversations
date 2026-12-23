// 轨迹面板底部区域：可拖高矮的外壳、选中调用详情（含调查模式）与任务进度清单。

import * as React from "react"
import {
  ChevronDownIcon,
  ChevronUpIcon,
  CircleCheckIcon,
  CircleIcon,
  GlassesIcon,
  ArrowDownToLineIcon,
  ArrowUpToLineIcon,
  ListChecksIcon,
  LoaderCircleIcon,
} from "lucide-react"

import { Slot } from "@vantaloom/workbench-kernel"
import { cn } from "@vantaloom/ui/lib/utils"
import { HeaderIconButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { reasonWithFactors } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { TraceGenericDetail } from "./builtin-kinds"
import { TRACE_SLOTS, type TraceDetailProps } from "./modules/companion-trace/extension-points"
import { approvalLine } from "./approval-line"
import { CopyButton, TraceDetailSection } from "./detail-parts"
import { MESSAGES, NS } from "./i18n"
import { inspectionText, TraceInspectView } from "./inspect-view"
import {
  clockTime,
  fullTime,
  type TraceRow,
  type TraceTask,
} from "./model"

export { DETAIL_MIN_HEIGHT } from "./ui-state"
export const LIST_MIN_HEIGHT = 120

export function BottomPane({
  height,
  onResize,
  onResizeEnd,
  header,
  children,
}: {
  height: number
  onResize: (delta: number) => void
  onResizeEnd: () => void
  header: React.ReactNode
  children: React.ReactNode
}) {
  const _t = useT(NS)
  const dragRef = React.useRef<{ y: number } | null>(null)
  const end = () => {
    if (!dragRef.current) return
    dragRef.current = null
    document.body.style.removeProperty("user-select")
    onResizeEnd()
  }
  return (
    <div style={{ height }} className="relative flex shrink-0 flex-col px-1.5 pb-1.5">
      <Hint label={_t("resize.dragHint")} side="top">
        <div
          role="separator"
          aria-orientation="horizontal"
          aria-label={_t("resize.aria")}
          onPointerDown={(event) => {
            if (event.button !== 0) return
            event.preventDefault()
            event.currentTarget.setPointerCapture(event.pointerId)
            dragRef.current = { y: event.clientY }
            document.body.style.userSelect = "none"
          }}
          onPointerMove={(event) => {
            const drag = dragRef.current
            if (!drag) return
            onResize(drag.y - event.clientY)
            drag.y = event.clientY
          }}
          onPointerUp={end}
          onLostPointerCapture={end}
          className="absolute inset-x-0 -top-1 z-10 h-2 cursor-row-resize"
        />
      </Hint>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-border bg-muted/40">
        <div className="flex h-8 shrink-0 items-center gap-0.5 border-b border-border pr-1 pl-2.5">{header}</div>
        {children}
      </div>
    </div>
  )
}

function TraceDetailHeader({
  row,
  conversationId,
  now,
  inspect,
  onInspectChange,
  onStep,
  canPrev,
  canNext,
}: {
  row: TraceRow
  conversationId: string
  now: number
  inspect: boolean
  onInspectChange: (inspect: boolean) => void
  onStep: (to: "prev" | "next") => void
  canPrev: boolean
  canNext: boolean
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const Actions = row.entry.actions
  const time = row.event.createdAt
  return (
    <>
      <span className="min-w-0 truncate text-body font-medium text-foreground">{tl(row.entry.verb)}</span>
      {inspect ? <span className="shrink-0 text-label text-info-ink">{_t("action.inspectShort")}</span> : null}
      {row.awaitingApproval ? (
        <span className="shrink-0 text-label text-info-ink">{_t("approval.awaiting")}</span>
      ) : row.status === "running" ? (
        <span className="shrink-0 text-label text-info-ink">{_t("status.running")}</span>
      ) : row.status === "failed" ? (
        <span className="shrink-0 text-label text-destructive">{_t("status.failed")}</span>
      ) : row.event.toolPhase === "stopped" ? (
        // 用户停下这一轮时还没跑完的调用：没有失败，只是停了（和对话流里那一行的「已停止」一样，不标红）。
        <span className="shrink-0 text-label text-muted-foreground">{_t("status.stopped")}</span>
      ) : null}
      <Hint label={time ? fullTime(time) : undefined} side="top">
        <span className="ml-auto shrink-0 pr-1 text-label text-muted-foreground tabular-nums">
          {time ? clockTime(time, now) : null}
        </span>
      </Hint>
      {inspect ? (
        <CopyButton text={inspectionText(row.event)} label={_t("action.copyAllJson")} className="mr-0.5 border-0 bg-transparent" />
      ) : Actions ? (
        <Actions event={row.event} conversationId={conversationId} />
      ) : null}
      <HeaderIconButton
        label={inspect ? _t("action.exitInspect") : _t("hint.inspectMode")}
        pressed={inspect}
        onClick={() => onInspectChange(!inspect)}
        className={cn(inspect && "bg-muted text-foreground")}
      >
        <GlassesIcon />
      </HeaderIconButton>
      <HeaderIconButton label={_t("nav.prev")} disabled={!canPrev} onClick={() => onStep("prev")} className="disabled:opacity-35">
        <ChevronUpIcon />
      </HeaderIconButton>
      <HeaderIconButton label={_t("nav.next")} disabled={!canNext} onClick={() => onStep("next")} className="disabled:opacity-35">
        <ChevronDownIcon />
      </HeaderIconButton>
    </>
  )
}

/** 审批经过的全文（列表里那一行放不下时截断）。 */
function ApprovalDetail({ row }: { row: TraceRow }) {
  const _t = useT(NS)
  const { text, rejected } = approvalLine(row.event, _t, reasonWithFactors, row.awaitingApproval)
  return (
    <TraceDetailSection label={_t("kind.approval")} copy={text}>
      <p className={cn("text-body whitespace-pre-wrap [overflow-wrap:anywhere]", rejected ? "text-destructive" : "text-foreground")}>{text}</p>
    </TraceDetailSection>
  )
}

export function TraceDetailPane({
  height,
  onResize,
  onResizeEnd,
  row,
  conversationId,
  now,
  inspect,
  onInspectChange,
  onStep,
  canPrev,
  canNext,
}: {
  height: number
  onResize: (delta: number) => void
  onResizeEnd: () => void
  row: TraceRow
  conversationId: string
  now: number
  inspect: boolean
  onInspectChange: (inspect: boolean) => void
  onStep: (to: "prev" | "next") => void
  canPrev: boolean
  canNext: boolean
}) {
  return (
    <BottomPane
      height={height}
      onResize={onResize}
      onResizeEnd={onResizeEnd}
      header={
        <TraceDetailHeader
          row={row}
          conversationId={conversationId}
          now={now}
          inspect={inspect}
          onInspectChange={onInspectChange}
          onStep={onStep}
          canPrev={canPrev}
          canNext={canNext}
        />
      }
    >
      <div className="min-h-0 flex-1 overflow-y-auto p-1.5">
        <div className="overflow-hidden rounded-md border border-border bg-background">
          {inspect ? (
            <TraceInspectView event={row.event} />
          ) : (
            <>
              {React.createElement(row.entry.detail ?? TraceGenericDetail, {
                event: row.event,
                conversationId,
              })}
              {row.approval ? <ApprovalDetail row={row} /> : null}
            </>
          )}
        </div>
        {inspect ? null : (
          <Slot<TraceDetailProps> id={TRACE_SLOTS.detailFooter} context={{ event: row.event, conversationId }} />
        )}
      </div>
    </BottomPane>
  )
}

const TASK_STATUS_WORD: Record<string, string> = {
  completed: MESSAGES.zh["task.completed"],
  done: MESSAGES.zh["task.completed"],
  in_progress: MESSAGES.zh["task.inProgress"],
  running: MESSAGES.zh["task.inProgress"],
  pending: MESSAGES.zh["task.pending"],
  cancelled: MESSAGES.zh["task.cancelled"],
}

function TaskStatusIcon({ status }: { status: string }) {
  if (status === "completed" || status === "done") {
    return <CircleCheckIcon className="mt-[3px] size-3.5 shrink-0 fill-success-ink text-background" />
  }
  if (status === "in_progress" || status === "running") {
    return <LoaderCircleIcon className="mt-[3px] size-3.5 shrink-0 animate-spin text-info-ink" />
  }
  return <CircleIcon className="mt-[3px] size-3.5 shrink-0 text-muted-foreground" />
}

export const TaskList = React.forwardRef<HTMLUListElement, { tasks: readonly TraceTask[] }>(function TaskList(
  { tasks },
  ref
) {
  const tl = useTranslateLabel()
  return (
    <ul ref={ref} className="min-h-0 flex-1 overflow-y-auto py-1">
      {tasks.map((task, index) => {
        const done = task.status === "completed" || task.status === "done"
        const label = /^\d+$/.test(task.id) ? task.id : String(index + 1)
        return (
          <li key={`${task.id}-${index}`} className="flex items-start gap-2 px-2.5 py-0.5">
            <TaskStatusIcon status={task.status} />
            <span className={cn("min-w-0 flex-1 text-body leading-5", done ? "text-foreground/70" : "text-foreground")}>
              <span className="text-muted-foreground tabular-nums">#{label}</span> {task.title}
            </span>
            <span className="shrink-0 text-label leading-5 text-muted-foreground">
              {TASK_STATUS_WORD[task.status] ? tl(TASK_STATUS_WORD[task.status]!) : task.status}
            </span>
          </li>
        )
      })}
    </ul>
  )
})

/**
 * 任务 / 计划的底栏：标题行（「任务」、进度条、x/y 完成、到顶 / 到底）+ 一行一步的清单。轨迹空闲时显示对话里最新
 * 的一份，选中某次计划调用时显示那一次之后的计划。
 */
export function TaskPane({
  tasks,
  height,
  onResize,
  onResizeEnd,
}: {
  tasks: readonly TraceTask[]
  height: number
  onResize: (delta: number) => void
  onResizeEnd: () => void
}) {
  const _t = useT(NS)
  const listRef = React.useRef<HTMLUListElement>(null)
  return (
    <BottomPane
      height={height}
      onResize={onResize}
      onResizeEnd={onResizeEnd}
      header={
        <>
          <TaskHeader tasks={tasks} />
          <HeaderIconButton
            label={_t("task.scrollTop")}
            onClick={() => listRef.current?.scrollTo({ top: 0, behavior: "smooth" })}
          >
            <ArrowUpToLineIcon />
          </HeaderIconButton>
          <HeaderIconButton
            label={_t("task.scrollBottom")}
            onClick={() => listRef.current?.scrollTo({ top: listRef.current.scrollHeight, behavior: "smooth" })}
          >
            <ArrowDownToLineIcon />
          </HeaderIconButton>
        </>
      }
    >
      <TaskList ref={listRef} tasks={tasks} />
    </BottomPane>
  )
}

export function TaskHeader({ tasks }: { tasks: readonly TraceTask[] }) {
  const _t = useT(NS)
  const done = tasks.filter((task) => task.status === "completed" || task.status === "done").length
  const percent = tasks.length > 0 ? Math.round((done / tasks.length) * 100) : 0
  return (
    <>
      <ListChecksIcon className="mr-1.5 size-3.5 shrink-0 text-muted-foreground" />
      <span className="min-w-0 truncate text-body font-medium text-foreground">{_t("field.tasks")}</span>
      <span className="ml-auto flex shrink-0 items-center gap-2 pr-1.5">
        <span className="h-1 w-20 overflow-hidden rounded-full bg-foreground/10">
          <span style={{ width: `${percent}%` }} className="block h-full rounded-full bg-info" />
        </span>
        <span className="text-label text-muted-foreground tabular-nums">
          {done}/{tasks.length}  {_t("status.done")}
        </span>
      </span>
    </>
  )
}
