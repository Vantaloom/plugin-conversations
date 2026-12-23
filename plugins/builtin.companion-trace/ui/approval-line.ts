// 命令下面那一行「审批」：怎么放行或拒绝的。数据是后端写在事件上的 approvalTrail（自动审批的整条记录也在里面）。
// 纯函数，不碰界面；文案键都在 i18n.ts 的 approval.*。

import type {
  AgentConversationFlowApprovalRecord,
  AgentConversationFlowApprovalTrail,
  AgentConversationFlowEvent,
} from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { formatDuration } from "./duration"

export type ApprovalTranslate = (key: string, params?: Record<string, string | number>) => string

export interface ApprovalLine {
  text: string
  /** 没让它跑：标红。 */
  rejected: boolean
}

/** 这条是一条命令，或写进正在跑的命令里的输入。 */
function runsCommand(event: AgentConversationFlowEvent): boolean {
  const meta = event.shellMeta
  if (!meta) return false
  if (meta.processAction === "input") return true
  return (meta.processAction === undefined || meta.processAction === "open") && Boolean(meta.command?.trim())
}

/** 这一行下面有没有「审批」：有经过就有；跑完了的命令没有经过，也写明没有。 */
export function hasApprovalLine(event: AgentConversationFlowEvent, running: boolean): boolean {
  return Boolean(event.approvalTrail) || (!running && runsCommand(event))
}

/** explain：把自动审批的理由写明是哪些风险因素（对话流的 reasonWithFactors）。 */
export function approvalLine(
  event: AgentConversationFlowEvent,
  tr: ApprovalTranslate,
  explain: (reason: string, factors?: readonly string[]) => string,
  awaiting = false
): ApprovalLine {
  if (awaiting) return { text: tr("approval.awaiting"), rejected: false }
  const trail = event.approvalTrail
  if (!trail) return { text: tr("approval.noRecord"), rejected: false }
  const parts = trail.record ? recordParts(trail.record, trail.outcome, tr, explain) : plainParts(trail, tr)
  if (trail.gateError) parts.push(tr("approval.gateError", { error: trail.gateError }))
  return { text: parts.join(" · "), rejected: trail.outcome === "rejected" || trail.outcome === "refused" }
}

/** 有译文就用译文，后端新加的值还没有译文就原样写。 */
function known(tr: ApprovalTranslate, prefix: string, value: string): string {
  const key = `${prefix}.${value}`
  const text = tr(key)
  return text === key ? value : text
}

/** 后端写的「代码: 原文」。 */
function splitCode(value: string): [code: string, detail: string] {
  const at = value.indexOf(": ")
  return at < 0 ? [value, ""] : [value.slice(0, at), value.slice(at + 2)]
}

function verdict(by: string, outcome: string, tr: ApprovalTranslate): string {
  if (outcome === "stopped") return tr("approval.stopped")
  if (by === "user" || by === "timeout") return tr(outcome === "executed" ? `approval.${by}.executed` : `approval.${by}.rejected`)
  return known(tr, "approval.outcome", outcome)
}

function plainParts(trail: AgentConversationFlowApprovalTrail, tr: ApprovalTranslate): string[] {
  const { source, note = "" } = trail
  // 「硬拒绝」只说自动审批的那几道；策略不许、自动审批没答上来就是拒绝。
  const outcome = trail.outcome === "refused" ? "rejected" : trail.outcome
  switch (source) {
    case "user":
    case "timeout":
      return [verdict(source, outcome, tr), ...(note ? [tr("approval.userNote", { note })] : [])]
    case "gate":
      return [verdict("", outcome, tr)]
    case "rule":
      return [verdict("", outcome, tr), tr("approval.rule", { rule: note })]
    case "policy":
      return [verdict("", outcome, tr), tr("approval.policy")]
    case "unreadable":
      return [tr("approval.unreadable", { error: note })]
    default:
      // 危险模式、白名单、始终允许过、智能体自己审查、智能体没有请求审批。
      return [known(tr, "approval.source", source)]
  }
}

function recordParts(
  record: AgentConversationFlowApprovalRecord,
  outcome: string,
  tr: ApprovalTranslate,
  explain: (reason: string, factors?: readonly string[]) => string
): string[] {
  const by = record.decidedBy ?? ""
  const parts = [verdict(by, outcome, tr)]
  const path = pathKey(record)
  if (path) parts.push(tr(path))
  parts.push(...semanticParts(record, tr))
  if (record.judgeMs) parts.push(tr("approval.judgeTime", { time: formatDuration(record.judgeMs) }))
  if (record.reflectionVerdict) parts.push(reflectionPart(record, tr))
  if (record.humanMs) parts.push(tr("approval.humanTime", { time: formatDuration(record.humanMs) }))
  // 到点的那句是固定的，开头已经写了「到点放行」。
  if (record.decisionNote && by !== "timeout") {
    parts.push(tr(by === "user" ? "approval.userNote" : "approval.reason", { note: record.decisionNote }))
  }
  // 反思没有结论时，分类的理由里并进了同一句原因，反思那一段已经写过。
  const reason = (record.reason ?? "").replace(/；?危险反思没有得出结论[\s\S]*$/, "")
  if (reason) parts.push(explain(reason, record.riskFactors))
  return parts
}

/** 走的哪条路；JEV、反思、用户各有自己的一段，不在这里重复。 */
function pathKey(record: AgentConversationFlowApprovalRecord): string | undefined {
  if (record.decidedBy === "ai-binary") return "approval.path.aiBinary"
  switch (record.gate) {
    case "none":
    case "autoLow":
    case "prefilter":
    case "appeal":
      return `approval.path.${record.gate}`
    case "hardRefuse":
      return record.decidedBy === "mechanical" ? "approval.path.mechanicalRefuse" : "approval.path.modelRefuse"
    default:
      return undefined
  }
}

/** JEV（或代它打分的审批模型）：没答上来的原因，或结论、最高的一项分数与用时。 */
function semanticParts(record: AgentConversationFlowApprovalRecord, tr: ApprovalTranslate): string[] {
  const parts: string[] = []
  const took = record.jevMs ? formatDuration(record.jevMs) : ""
  if (record.jevAbsentReason) {
    const [code, detail] = splitCode(record.jevAbsentReason)
    const what = [known(tr, "approval.jevAbsent", code), took].filter(Boolean).join(" ")
    parts.push(tr(detail ? "approval.jevAbsentDetail" : "approval.jevAbsent", { what, detail }))
  }
  const top = [...(record.scores ?? [])].sort((a, b) => (b.probability ?? 0) - (a.probability ?? 0))[0]
  if (!top) return parts
  const raised = (record.riskFactors ?? []).some((factor) => factor.startsWith("semantic_"))
  const score = [
    tr(raised ? (record.semanticHigh ? "approval.risk.high" : "approval.risk.some") : "approval.risk.none"),
    `${known(tr, "approval.domain", top.domain)} ${Math.round((top.probability ?? 0) * 100)}%`,
  ]
  const standIn = Boolean(record.jevAbsentReason) || record.semanticSource === "approvalModel"
  if (!standIn && took) score.push(took)
  parts.push(tr(standIn ? "approval.standIn" : "approval.jev", { result: score.join(" ") }))
  return parts
}

function reflectionPart(record: AgentConversationFlowApprovalRecord, tr: ApprovalTranslate): string {
  const [code, detail] = splitCode(record.reflectionVerdict ?? "")
  const text = known(tr, "approval.reflection", code) + (detail ? tr("approval.reflectionDetail", { detail }) : "")
  return record.reflectionMs ? `${text} ${formatDuration(record.reflectionMs)}` : text
}
