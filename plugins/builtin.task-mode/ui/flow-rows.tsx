import * as React from "react"
import { ClipboardListIcon } from "lucide-react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import {
  type AgentConversationFlowEvent,
  FlowLocationContext,
} from "../../builtin.conversations/ui/modules/conversation-flow/api"
import { ProgressRing, goalRingModel } from "../../builtin.conversations/ui/modules/flow-rows-plan/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import {
  extractTaskModePlanCard,
  TASK_MODE_PLAN_TAB_KIND,
  toFlowGoalSnapshot,
} from "./model"
import { useTaskModeState, type TaskModeStore } from "./store"

function stripInlineMarkdown(line: string): string {
  return line
    .replace(/^#+\s*/, "")
    .replace(/^[-*+]\s+/, "")
    .replace(/[*`_~]+/g, "")
    .trim()
}

/**
 * Canvas Plan Card (L82 §4): reuses the exact `.vtl-artifact-card` visual geometry (preview box + 24px bottom bar),
 * opening the side Plan tab (`task-mode-plan`) when clicked.
 */
export function TaskModePlanCardRow({
  event,
  store,
}: {
  event: AgentConversationFlowEvent
  store: TaskModeStore
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const location = React.useContext(FlowLocationContext)
  const convId = location?.conversationId ?? ""
  const live = useTaskModeState(store, convId)

  const card = React.useMemo(() => extractTaskModePlanCard(event), [event])
  const hasLive = live.loaded && live.status !== "inactive"
  const effectiveStatus = hasLive ? live.status : card.status
  const effectiveObjective = (hasLive && live.objective) || card.objective
  const effectiveFramework = (hasLive && live.framework) || card.framework
  const effectiveNotes = (hasLive && live.decisionsAndNotes) || card.decisionsAndNotes
  const unfinishedCount = hasLive
    ? live.shouldItems.filter((it) => !it.archived && it.status !== "done").length
    : card.unfinishedCount
  const doneCount = hasLive
    ? live.shouldItems.filter((it) => it.archived || it.status === "done").length
    : card.doneCount

  const goal = toFlowGoalSnapshot(effectiveStatus, effectiveObjective)
  const ring = goal ? goalRingModel(goal) : undefined

  const openPlanTab = React.useCallback(() => {
    const groupId = location?.groupId
    if (!groupId) return
    ctx.tabs.setPaneOpen(true)
    ctx.tabs.open(groupId, TASK_MODE_PLAN_TAB_KIND, { position: "end" })
  }, [ctx, location?.groupId])

  const previewLine =
    stripInlineMarkdown(effectiveFramework.split(/\r?\n/).find((l) => l.trim().length > 0) ?? "") ||
    stripInlineMarkdown(effectiveNotes.split(/\r?\n/).find((l) => l.trim().length > 0) ?? "") ||
    _t("card.emptyPreview")

  return (
    <div className="vtl-agent-event-row" data-kind="task-mode-plan">
      <div className="vtl-artifact-cards">
        <div className="vtl-artifact-cards-line" style={{ height: 116 }}>
          <Hint label={_t("card.openHint")} side="top">
            <button
              type="button"
              data-slot="task-mode-plan-card"
              className="vtl-artifact-card"
              style={{ width: 224, height: 116 }}
              onClick={openPlanTab}
            >
              <span className="vtl-artifact-card-preview flex w-full flex-col items-start justify-between p-2.5 text-left">
                <span className="flex w-full items-center justify-between gap-1.5">
                  <span className="inline-flex items-center gap-1.5 text-caption font-medium text-info-ink">
                    <ClipboardListIcon className="size-3.5 shrink-0" />
                    <span>{_t("card.badge")}</span>
                  </span>
                  {ring ? (
                    <ProgressRing
                      done={ring.ratio}
                      total={1}
                      tone={ring.tone}
                      motion={ring.motion}
                      dashed={ring.dashed}
                    />
                  ) : null}
                </span>
                <span className="line-clamp-2 w-full text-caption leading-4 text-muted-foreground">
                  {previewLine}
                </span>
                <span className="text-micro tabular-nums text-muted-foreground/80">
                  {_t("card.shouldCount", {
                    unfinished: unfinishedCount,
                    done: doneCount,
                  })}
                </span>
              </span>
              <span className="vtl-artifact-card-name">
                <ClipboardListIcon className="text-info-ink" />
                <span className="truncate">{effectiveObjective || _t("tab.title")}</span>
              </span>
            </button>
          </Hint>
        </div>
      </div>
    </div>
  )
}

/**
 * Auto-Continuation Divider Row (L82 §11): uses the exact `.vtl-agent-compression-divider` style as context compaction
 * ("任务模式自动续跑") with a `<Hint>` showing the fork reflection's continuation reason on hover.
 */
export function TaskModeContinueDividerRow({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  const reason = (event.detail ?? "").trim()
  const hint = reason ? `${_t("flow.autoContinueHintPrefix")}${reason}` : undefined
  return (
    <article className="vtl-agent-event-row" data-kind="task-mode-continue">
      <div className="vtl-agent-compression-divider" data-status="done">
        <div className="vtl-agent-compression-line" />
        <Hint label={hint} side="top">
          <span
            data-slot="task-mode-continue-label"
            className="vtl-agent-compression-label cursor-default"
          >
            {_t("flow.autoContinueDivider")}
          </span>
        </Hint>
        <div className="vtl-agent-compression-line" />
      </div>
    </article>
  )
}
