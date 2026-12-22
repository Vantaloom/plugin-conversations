// 一行前面的「前缀」（数据见 helpers/lead-folding.ts）：并进来的思考（「思考 3s 并」，悬停下划线、可点）
// 与审批结果（「已批准」）。前缀画在行自己那一条线上——FlowLineButton / LinkLine 在开头放 <FlowRowLeadPrefix />。
//
// 展开区归一个：点「思考」看思考内容、点行本身看这次调用的详情，两边互斥、点哪边切到哪边（思考的展开态与行的
// 展开态都存在行展开表里，键分别是 `<事件 id>:lead-thought` 与 `<事件 id>`）。
// 万一某种行的线上没放前缀（没人认领），就在行上方补一条只有「思考」的线，思考不会因此看不见。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { AgentMarkdown } from "../markdown"
import { formatRoundDuration } from "../helpers/round-folding"
import { leadThoughtDuration } from "../helpers/lead-folding"
import { ThoughtScrollBox } from "./thought-scroll-box"
import type { AgentConversationFlowEvent } from "../types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"

import { NS } from "../../i18n"

interface RowLead {
  approval?: NonNullable<AgentConversationFlowEvent["approvalOutcome"]>
  thought?: {
    count: number
    durationMs: number
    streaming: boolean
    open: boolean
    toggle: () => void
  }
  /** 第一个来画前缀的线认领它；同一行里别的线就不再画。卸载时交还。 */
  claim: (claimant: string) => boolean
  release: (claimant: string) => void
  /** 认领 / 交还之后让外层重新判断要不要补那条思考线（线可能比外层晚一次提交才画出来）。 */
  settle: () => void
}

const FlowRowLeadContext = React.createContext<RowLead | null>(null)

/** 「思考 3s」「思考 3 次 · 12s」 */
function useThoughtLabel(count: number, durationMs: number): string {
  const _t = useT(NS)
  const duration = durationMs > 0 ? formatRoundDuration(durationMs) : ""
  if (count > 1) {
    return duration ? _t("lead.thoughtManyTimed", { count, duration }) : _t("lead.thoughtMany", { count })
  }
  return duration ? _t("lead.thoughtTimed", { duration }) : _t("lead.thought")
}

/** 线开头的前缀；不在前缀行里、或已被同一行别的线认领时什么都不画。 */
function FlowRowLeadPrefix() {
  const lead = React.useContext(FlowRowLeadContext)
  const claimant = React.useId()
  const claimed = Boolean(lead && lead.claim(claimant))
  // 认领与交还成对放在 layout effect 里：挂上（含 StrictMode 模拟的卸载后重挂——那时行被 memo 跳过、不会重画）
  // 都重新认领一次，卸下时交还，然后让外层重新判断要不要补思考线。lead 换新对象时先交还再立刻认领，同一次提交里完成。
  React.useLayoutEffect(() => {
    if (!lead) return
    if (lead.claim(claimant)) lead.settle()
    return () => {
      lead.release(claimant)
      lead.settle()
    }
  }, [claimant, lead])
  if (!lead || !claimed) return null
  return <LeadPieces lead={lead} />
}

function LeadPieces({ lead }: { lead: RowLead }) {
  const _t = useT(NS)
  const thought = lead.thought
  const thoughtLabel = useThoughtLabel(thought?.count ?? 0, thought?.durationMs ?? 0)
  const approval = lead.approval
  return (
    <span className="vtl-row-lead inline-flex shrink-0 items-center gap-1">
      {thought ? (
        <>
          <button
            type="button"
            aria-expanded={thought.open}
            onClick={(event) => {
              event.stopPropagation()
              thought.toggle()
            }}
            className={cn(
              "text-inherit underline-offset-2 transition-colors duration-150 hover:underline",
              thought.streaming && "vtl-shiny-text"
            )}
          >
            {thoughtLabel}
          </button>
          <span>{_t("lead.and")}</span>
        </>
      ) : null}
      {approval ? (
        <Hint label={approval.note ? _t("lead.note", { note: approval.note }) : undefined} side="top">
          <span data-tone={approval.decision}>
            {approval.decision === "approved" ? _t("lead.approved") : _t("lead.rejected")}
          </span>
        </Hint>
      ) : null}
    </span>
  )
}

/** 行外面那一层：给线上的前缀供数据，并在行下面放思考内容的展开区。 */
function RowLeadHost({ event, children }: { event: AgentConversationFlowEvent; children: React.ReactNode }) {
  const thoughts = event.leadThoughts ?? []
  const hasThoughts = thoughts.length > 0
  const [thoughtOpen, setThoughtOpen] = useRowOpen(hasThoughts ? `${event.id}:lead-thought` : "")
  const [toolOpen, setToolOpen] = useRowOpen(event.id)

  // 点开调用详情 → 收起思考（反过来在 toggle 里做）。只在调用详情由关变开的那一下动手。
  const prevToolOpen = React.useRef(toolOpen)
  React.useEffect(() => {
    if (toolOpen && !prevToolOpen.current && thoughtOpen) setThoughtOpen(false)
    prevToolOpen.current = toolOpen
  }, [toolOpen, thoughtOpen, setThoughtOpen])

  const claimRef = React.useRef<string | null>(null)
  const [unclaimed, setUnclaimed] = React.useState(false)
  // 子树画完之后看有没有线认领了前缀（认领发生在子组件渲染里）；没有就补一条思考线。线晚一次提交才认领 /
  // 交还时由它调 settle 再判断一次。
  const settle = React.useCallback(() => setUnclaimed(claimRef.current === null), [])
  React.useLayoutEffect(() => {
    const next = claimRef.current === null
    if (next !== unclaimed) setUnclaimed(next)
  })

  const streaming = thoughts.some((t) => t.isStreaming)
  const lead = React.useMemo<RowLead>(
    () => ({
      approval: event.approvalOutcome,
      thought: hasThoughts
        ? {
            count: thoughts.length,
            durationMs: leadThoughtDuration(thoughts),
            streaming,
            open: thoughtOpen,
            toggle: () => {
              if (!thoughtOpen) setToolOpen(false)
              setThoughtOpen(!thoughtOpen)
            },
          }
        : undefined,
      claim: (claimant) => {
        if (claimRef.current === null || claimRef.current === claimant) {
          claimRef.current = claimant
          return true
        }
        return false
      },
      release: (claimant) => {
        if (claimRef.current === claimant) claimRef.current = null
      },
      settle,
    }),
    [event.approvalOutcome, hasThoughts, thoughts, streaming, thoughtOpen, setThoughtOpen, setToolOpen, settle]
  )

  return (
    <FlowRowLeadContext.Provider value={lead}>
      {unclaimed && hasThoughts ? (
        <div className="vtl-agent-event-read-line">
          <FlowRowLeadContext.Provider value={null}>
            <LeadPieces lead={{ ...lead, approval: undefined }} />
          </FlowRowLeadContext.Provider>
        </div>
      ) : null}
      {children}
      {hasThoughts ? <LeadThoughtPanel thoughts={thoughts} open={thoughtOpen} /> : null}
    </FlowRowLeadContext.Provider>
  )
}

/** 思考内容的展开区（和行的展开区同一种开合动画）；收起时不挂正文。 */
function LeadThoughtPanel({ thoughts, open }: { thoughts: readonly AgentConversationFlowEvent[]; open: boolean }) {
  const streaming = thoughts.some((t) => t.isStreaming)
  const content = thoughts
    .map((t) => t.detail?.trim() ?? "")
    .filter(Boolean)
    .join("\n\n---\n\n")
  return (
    <div
      className={cn(
        "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
        open ? "translate-y-0 grid-rows-[1fr] opacity-100" : "-translate-y-1 grid-rows-[0fr] opacity-0"
      )}
    >
      <div className="min-h-0 overflow-hidden">
        {open ? (
          <ThoughtScrollBox isStreaming={streaming} contentKey={content}>
            <AgentMarkdown content={content} isStreaming={streaming} />
          </ThoughtScrollBox>
        ) : null}
      </div>
    </div>
  )
}

/** 没有前缀的行也套一层空的，免得外层行的前缀漏进组里的子行。 */
function NoRowLead({ children }: { children: React.ReactNode }) {
  return <FlowRowLeadContext.Provider value={null}>{children}</FlowRowLeadContext.Provider>
}

function hasRowLead(event: AgentConversationFlowEvent): boolean {
  return Boolean(event.approvalOutcome || event.leadThoughts?.length)
}

export { FlowRowLeadContext, FlowRowLeadPrefix, NoRowLead, RowLeadHost, hasRowLead, useThoughtLabel }
