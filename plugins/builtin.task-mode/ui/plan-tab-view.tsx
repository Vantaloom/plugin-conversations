import * as React from "react"
import {
  ArchiveIcon,
  ArchiveRestoreIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CircleCheckIcon,
  CircleDotIcon,
  CircleIcon,
} from "lucide-react"
import type { TabRenderProps } from "@vantaloom/workbench-kernel"
import { Button } from "@vantaloom/ui/components/button"
import { cn } from "@vantaloom/ui/lib/utils"

import { AgentMarkdown } from "../../builtin.conversations/ui/modules/conversation-flow/api"
import { ProgressRing, goalRingModel } from "../../builtin.conversations/ui/modules/flow-rows-plan/api"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import {
  type ActiveShouldTreeNode,
  buildActiveShouldTree,
  buildArchivedShouldList,
  type ShouldItemView,
  toFlowGoalSnapshot,
} from "./model"
import { type TaskModeStore, useTaskModeState } from "./store"

function ActiveShouldNode({
  node,
  depth,
  conversationId,
  store,
}: {
  node: ActiveShouldTreeNode
  depth: number
  conversationId: string
  store: TaskModeStore
}) {
  const _t = useT(NS)
  // Unfinished branches are expanded by default (L82 §15).
  const [expanded, setExpanded] = React.useState(true)
  // Finished sub-items under an unfinished parent are collapsed by default (L82 §15).
  const [doneOpen, setDoneOpen] = React.useState(false)
  const hasChildren = node.children.length > 0 || node.doneChildren.length > 0
  const item = node.item

  return (
    <div className="flex flex-col">
      <div
        data-slot="task-mode-should-row"
        style={{ paddingLeft: `${8 + depth * 16}px` }}
        className="group flex min-h-8 items-start gap-1.5 rounded-lg py-1.5 pr-2 transition-colors hover:bg-muted/60"
      >
        {hasChildren ? (
          <Hint label={expanded ? _t("should.collapseBranch") : _t("should.expandBranch")} side="top">
            <button
              type="button"
              aria-expanded={expanded}
              onClick={() => setExpanded((v) => !v)}
              className="mt-0.5 grid size-4 shrink-0 place-items-center rounded text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
            >
              {expanded ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
            </button>
          </Hint>
        ) : (
          <span className="mt-0.5 size-4 shrink-0" />
        )}

        <span className="mt-0.5 grid size-4 shrink-0 place-items-center">
          {item.status === "in_progress" ? (
            <CircleDotIcon className="size-3.5 text-info-ink" />
          ) : (
            <CircleIcon className="size-3.5 text-muted-foreground/70" />
          )}
        </span>

        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-1.5 text-body leading-5 text-foreground">
            <span className="font-mono text-caption text-muted-foreground">{item.id}</span>
            <span className="break-words">{item.statement}</span>
            <Hint label={item.originNote || undefined} side="top">
              <span className="inline-flex h-4 items-center rounded bg-muted px-1.5 text-micro text-muted-foreground">
                {item.origin === "agent" ? _t("should.originAgent") : _t("should.originUser")}
              </span>
            </Hint>
          </div>
        </div>

        <Hint label={_t("should.archiveHint")} side="top">
          <button
            type="button"
            aria-label={_t("should.archive")}
            onClick={() => void store.setShouldArchived(conversationId, item.id, true)}
            className="grid size-6 shrink-0 place-items-center rounded-md text-muted-foreground opacity-0 outline-none transition-opacity group-hover:opacity-100 hover:bg-muted hover:text-foreground focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring/50"
          >
            <ArchiveIcon className="size-3.5" />
          </button>
        </Hint>
      </div>

      {expanded && node.children.length > 0 ? (
        <div className="flex flex-col">
          {node.children.map((child) => (
            <ActiveShouldNode
              key={child.item.id}
              node={child}
              depth={depth + 1}
              conversationId={conversationId}
              store={store}
            />
          ))}
        </div>
      ) : null}

      {expanded && node.doneChildren.length > 0 ? (
        <div style={{ paddingLeft: `${24 + (depth + 1) * 16}px` }} className="py-0.5 pr-2">
          <button
            type="button"
            onClick={() => setDoneOpen((v) => !v)}
            className="inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground outline-none transition-colors hover:bg-muted/60 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
          >
            {doneOpen ? <ChevronDownIcon className="size-3" /> : <ChevronRightIcon className="size-3" />}
            <span>{_t("should.collapsedDoneChildren", { count: node.doneChildren.length })}</span>
          </button>
          {doneOpen ? (
            <div className="mt-1 flex flex-col gap-1 border-l border-border pl-2.5">
              {node.doneChildren.map((doneItem) => (
                <ArchivedShouldRow
                  key={doneItem.id}
                  item={doneItem}
                  conversationId={conversationId}
                  store={store}
                />
              ))}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

function ArchivedShouldRow({
  item,
  conversationId,
  store,
}: {
  item: ShouldItemView
  conversationId: string
  store: TaskModeStore
}) {
  const _t = useT(NS)
  return (
    <div
      data-slot="task-mode-archived-row"
      className="flex items-start justify-between gap-2 rounded-lg border border-border/60 bg-muted/30 px-2.5 py-2"
    >
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-1.5 text-body leading-5 text-foreground/85">
          <CircleCheckIcon className="size-3.5 shrink-0 text-success-ink" />
          <span className="font-mono text-caption text-muted-foreground">{item.id}</span>
          {item.parentId ? (
            <span className="text-micro text-muted-foreground">← {item.parentId}</span>
          ) : null}
          <span className="break-words">{item.statement}</span>
        </div>
        {item.evidence ? (
          <div className="mt-1 pl-5 text-caption leading-4 text-muted-foreground">
            <span className="font-medium text-foreground/75">{_t("should.evidencePrefix")}</span>
            <span>{item.evidence}</span>
          </div>
        ) : null}
      </div>

      <Hint label={_t("should.unarchiveHint")} side="top">
        <Button
          type="button"
          variant="ghost"
          size="xs"
          data-slot="task-mode-unarchive-btn"
          onClick={() => void store.setShouldArchived(conversationId, item.id, false)}
          className="h-6 shrink-0 gap-1 px-2 text-caption"
        >
          <ArchiveRestoreIcon className="size-3.5" />
          <span>{_t("should.unarchive")}</span>
        </Button>
      </Hint>
    </div>
  )
}

export function PlanTabView({ groupId, store }: TabRenderProps & { store: TaskModeStore }) {
  const _t = useT(NS)
  const conversationId = groupId
  const state = useTaskModeState(store, conversationId)
  const [section, setSection] = React.useState<"plan" | "should">("plan")
  const [shouldTab, setShouldTab] = React.useState<"active" | "archived">("active")

  const activeTree = React.useMemo(() => buildActiveShouldTree(state.shouldItems), [state.shouldItems])
  const archivedList = React.useMemo(() => buildArchivedShouldList(state.shouldItems), [state.shouldItems])
  const activeCount = React.useMemo(
    () => state.shouldItems.filter((it) => !it.archived && it.status !== "finished").length,
    [state.shouldItems]
  )

  const goal = toFlowGoalSnapshot(state.status, state.objective)
  const ring = goal ? goalRingModel(goal) : undefined
  const isActive = state.status === "active"
  const statusKey = `status.${state.status}` as Parameters<typeof _t>[0]

  return (
    <div data-slot="task-mode-plan-pane" className="flex h-full flex-col overflow-hidden bg-background">
      {/* Top status & controls bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          {ring ? (
            <ProgressRing
              done={ring.ratio}
              total={1}
              tone={ring.tone}
              motion={ring.motion}
              dashed={ring.dashed}
            />
          ) : (
            <CircleIcon className="size-3.5 shrink-0 text-muted-foreground/50" />
          )}
          <span className="truncate text-body font-medium text-foreground">{_t(statusKey)}</span>
          {state.autoContinueCount > 0 ? (
            <span className="text-caption tabular-nums text-muted-foreground">
              · {_t("meta.autoContinueRuns", { count: state.autoContinueCount })}
            </span>
          ) : null}
        </div>

        <div className="flex items-center gap-1.5">
          {state.status !== "inactive" ? (
            <Hint label={_t("action.autoContinueHint")} side="top">
              <button
                type="button"
                aria-pressed={state.autoContinue}
                onClick={() => void store.setTaskMode(conversationId, { autoContinue: !state.autoContinue })}
                className={cn(
                  "inline-flex h-6 items-center rounded-md px-2 text-caption font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/50",
                  state.autoContinue
                    ? "bg-info/15 text-info-ink"
                    : "bg-muted text-muted-foreground hover:text-foreground"
                )}
              >
                {_t("action.autoContinue")}
              </button>
            </Hint>
          ) : null}

          {isActive ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => void store.setTaskMode(conversationId, { active: false })}
              className="h-6 px-2 text-caption text-muted-foreground hover:text-foreground"
            >
              {_t("action.exit")}
            </Button>
          ) : (
            <Button
              type="button"
              variant="outline"
              size="xs"
              onClick={() => void store.setTaskMode(conversationId, { active: true })}
              className="h-6 px-2 text-caption"
            >
              {state.status === "paused" || state.status === "blocked" ? _t("action.resume") : _t("action.enter")}
            </Button>
          )}
        </div>
      </div>

      {/* Segmented switcher: 计划 | should 表 */}
      <div className="flex items-center justify-between gap-2 border-b border-border/60 px-4 py-2">
        <div role="tablist" className="inline-flex rounded-lg bg-muted p-0.5">
          <button
            type="button"
            role="tab"
            aria-selected={section === "plan"}
            data-slot="task-mode-switch-plan"
            onClick={() => setSection("plan")}
            className={cn(
              "h-6 rounded-md px-2.5 text-caption font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/50",
              section === "plan" ? "bg-background text-foreground shadow-2xs" : "text-muted-foreground hover:text-foreground"
            )}
          >
            {_t("view.plan")}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={section === "should"}
            data-slot="task-mode-switch-should"
            onClick={() => setSection("should")}
            className={cn(
              "inline-flex h-6 items-center gap-1 rounded-md px-2.5 text-caption font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/50",
              section === "should" ? "bg-background text-foreground shadow-2xs" : "text-muted-foreground hover:text-foreground"
            )}
          >
            <span>{_t("view.should")}</span>
            <span className="tabular-nums text-muted-foreground">{activeCount}</span>
          </button>
        </div>

        {section === "should" ? (
          <div className="inline-flex items-center gap-1">
            <button
              type="button"
              data-slot="task-mode-should-active-tab"
              onClick={() => setShouldTab("active")}
              className={cn(
                "h-6 rounded-md px-2 text-caption outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/50",
                shouldTab === "active" ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:text-foreground"
              )}
            >
              {_t("should.tabActive")} ({activeCount})
            </button>
            <button
              type="button"
              data-slot="task-mode-should-archived-tab"
              onClick={() => setShouldTab("archived")}
              className={cn(
                "h-6 rounded-md px-2 text-caption outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/50",
                shouldTab === "archived" ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:text-foreground"
              )}
            >
              {_t("should.tabArchived")} ({archivedList.length})
            </button>
          </div>
        ) : null}
      </div>

      {/* Main scrollable content */}
      <div className="flex-1 overflow-y-auto px-4 py-3">
        {state.lastHaltReason && state.status !== "active" && state.status !== "inactive" ? (
          <div className="mb-3 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-caption text-warning-ink">
            {state.lastHaltReason}
          </div>
        ) : null}

        {section === "plan" ? (
          <div className="flex flex-col gap-3">
            {state.objective ? (
              <div className="rounded-xl border border-border/70 bg-muted/30 px-3.5 py-2.5">
                <div className="text-label text-muted-foreground">{_t("plan.objectiveLabel")}</div>
                <div className="mt-0.5 text-body font-medium text-foreground">{state.objective}</div>
              </div>
            ) : null}

            <section className="rounded-xl border border-border bg-card p-3.5">
              <h3 className="mb-2 text-body font-semibold text-foreground">{_t("plan.frameworkTitle")}</h3>
              {state.framework ? (
                <div className="text-body text-foreground/90">
                  <AgentMarkdown content={state.framework} />
                </div>
              ) : (
                <p className="text-caption leading-5 text-muted-foreground">{_t("plan.frameworkEmpty")}</p>
              )}
            </section>

            <section className="rounded-xl border border-border bg-card p-3.5">
              <h3 className="mb-2 text-body font-semibold text-foreground">{_t("plan.decisionsTitle")}</h3>
              {state.decisionsAndNotes ? (
                <div className="text-body text-foreground/90">
                  <AgentMarkdown content={state.decisionsAndNotes} />
                </div>
              ) : (
                <p className="text-caption leading-5 text-muted-foreground">{_t("plan.decisionsEmpty")}</p>
              )}
            </section>
          </div>
        ) : shouldTab === "active" ? (
          activeTree.length > 0 ? (
            <div className="flex flex-col gap-0.5">
              {activeTree.map((node) => (
                <ActiveShouldNode
                  key={node.item.id}
                  node={node}
                  depth={0}
                  conversationId={conversationId}
                  store={store}
                />
              ))}
            </div>
          ) : (
            <EmptyState compact description={_t("should.emptyActive")} />
          )
        ) : archivedList.length > 0 ? (
          <div className="flex flex-col gap-2">
            {archivedList.map((item) => (
              <ArchivedShouldRow
                key={item.id}
                item={item}
                conversationId={conversationId}
                store={store}
              />
            ))}
          </div>
        ) : (
          <EmptyState compact description={_t("should.emptyArchived")} />
        )}
      </div>
    </div>
  )
}
