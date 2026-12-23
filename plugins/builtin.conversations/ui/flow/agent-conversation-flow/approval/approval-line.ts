// 一条命令是怎么放行或拒绝的，写成一句话。轨迹里命令下面那一行、它的详情、对话流里展开的命令卡片都用它。
// 数据是后端写在事件上的 approvalTrail（自动审批的整条记录也在里面）。次序：结果 → 风险因素 → 走的哪条路 → JEV →
// 危险反思 → 理由和附言 → 等了多久——列表里一行放不下，先截掉后面的。
// 后端的代号都要换成话；没有译文的用一句笼统的，不把代号写到界面上。报错和人写的话照原文。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"
import { riskFactorNames, withoutRiskPhrases } from "../helpers/risk-factors"
import type { AgentConversationFlowEvent } from "../types/event-types"
import type { AgentConversationFlowApprovalRecord, AgentConversationFlowApprovalTrail } from "../types/tool-and-approval-meta"
import { formatDuration } from "./duration"

export interface ApprovalLine {
  text: string
  /** 没让它跑：标红。 */
  rejected: boolean
}

const tr = (key: string, params?: Record<string, string | number>) => t(NS, `approval.${key}`, params)

/** 这条是一条命令，或写进正在跑的命令里的输入。 */
function runsCommand(event: AgentConversationFlowEvent): boolean {
  const meta = event.shellMeta
  if (!meta) return false
  if (meta.processAction === "input") return true
  return (meta.processAction === undefined || meta.processAction === "open") && Boolean(meta.command?.trim())
}

/** 轨迹里这一行下面有没有「审批」：有经过就有；跑完了的命令没有经过，也写明没有。 */
export function hasApprovalLine(event: AgentConversationFlowEvent, running: boolean): boolean {
  return Boolean(event.approvalTrail) || (!running && runsCommand(event))
}

/** 展开的命令卡片里要不要写：在等批准的、有经过的写；只读命令直接放行、旧会话没有记录的，没什么可说。 */
export function hasApprovalDetail(event: AgentConversationFlowEvent): boolean {
  if (event.toolPhase === "approving") return true
  const trail = event.approvalTrail
  if (!trail) return false
  return !(trail.outcome === "executed" && trail.record?.safety === "safe" && !trail.gateError)
}

export function approvalLine(event: AgentConversationFlowEvent, awaiting = event.toolPhase === "approving"): ApprovalLine {
  if (awaiting) return { text: tr("awaiting"), rejected: false }
  const trail = event.approvalTrail
  if (!trail) return { text: tr("noRecord"), rejected: false }
  const parts = trail.record ? recordParts(trail.record, trail.outcome) : plainParts(trail)
  if (trail.gateError) parts.push(tr("gateError", { error: trail.gateError }))
  return { text: parts.join(" · "), rejected: trail.outcome === "rejected" || trail.outcome === "refused" }
}

/** 代号的译文；没有译文时是 undefined。 */
function known(prefix: string, value: string): string | undefined {
  const text = tr(`${prefix}.${value}`)
  return text === `approval.${prefix}.${value}` ? undefined : text
}

/** 后端写的「代码: 原文」。 */
function splitCode(value: string): [code: string, detail: string] {
  const at = value.indexOf(": ")
  return at < 0 ? [value, ""] : [value.slice(0, at), value.slice(at + 2)]
}

function verdict(by: string, outcome: string): string {
  if (outcome === "stopped") return tr("stopped")
  if (by === "user" || by === "timeout") return tr(outcome === "executed" ? `${by}.executed` : `${by}.rejected`)
  return known("outcome", outcome) ?? tr("outcome.unknown")
}

function plainParts(trail: AgentConversationFlowApprovalTrail): string[] {
  const { source, note = "" } = trail
  // 「硬拒绝」只说自动审批的那几道；策略不许、自动审批没答上来就是拒绝。
  const outcome = trail.outcome === "refused" ? "rejected" : trail.outcome
  switch (source) {
    case "user":
    case "timeout":
      return [verdict(source, outcome), ...(note ? [tr("userNote", { note })] : [])]
    case "rule":
      return [verdict("", outcome), tr("rule", { rule: note })]
    case "policy":
      return [verdict("", outcome), tr("policy")]
    case "unreadable":
      return [tr("unreadable", { error: note })]
    default:
      // 危险模式、白名单、始终允许过、智能体自己审查、智能体没有请求审批；自动审批没留下记录的只写结果。
      return [known("source", source) ?? verdict("", outcome)]
  }
}

function recordParts(record: AgentConversationFlowApprovalRecord, outcome: string): string[] {
  const by = record.decidedBy ?? ""
  const { why, standInError } = reasonParts(record)
  const path = pathKey(record)
  const parts = [verdict(by, outcome), why, path ? tr(path) : "", ...semanticParts(record, standInError)]
  if (record.judgeMs) parts.push(tr("judgeTime", { time: formatDuration(record.judgeMs) }))
  if (record.reflectionVerdict) parts.push(reflectionPart(record))
  // 到点的那句是固定的，开头已经写了「到点放行」。
  if (record.decisionNote && by !== "timeout") {
    parts.push(tr(by === "user" ? "userNote" : "reason", { note: record.decisionNote }))
  }
  if (record.humanMs) parts.push(tr("humanTime", { time: formatDuration(record.humanMs) }))
  return parts.filter(Boolean)
}

/**
 * 分类的理由：「命令含风险因素」换成那几个因素。并进同一句里的反思原因、语义护栏的结论，后面各有自己的一段，这里去掉；
 * 审批模型代打分失败的报错拿出来，跟在 JEV 后面。
 */
function reasonParts(record: AgentConversationFlowApprovalRecord): { why: string; standInError: string } {
  let standInError = ""
  const why = (record.reason ?? "")
    .replace(/；?危险反思没有(?:得出)?结论[\s\S]*$/, "")
    .replace(/；?审批模型代替 jev 打分没有给出结论（([\s\S]*)）$/, (_, error: string) => {
      standInError = error
      return ""
    })
  return { why: withoutRiskPhrases(why, record.riskFactors), standInError }
}

/** 走的哪条路；JEV、反思、用户各有自己的一段，不在这里重复。 */
function pathKey(record: AgentConversationFlowApprovalRecord): string | undefined {
  if (record.decidedBy === "ai-binary") return "path.aiBinary"
  switch (record.gate) {
    case "none":
    case "autoLow":
    case "prefilter":
    case "appeal":
      return `path.${record.gate}`
    case "hardRefuse":
      return record.decidedBy === "mechanical" ? "path.mechanicalRefuse" : "path.modelRefuse"
    default:
      return undefined
  }
}

/** JEV（或代它打分的审批模型）：没答上来的原因，或结论、最高的一项分数与用时。 */
function semanticParts(record: AgentConversationFlowApprovalRecord, standInError: string): string[] {
  const parts: string[] = []
  const took = record.jevMs ? formatDuration(record.jevMs) : ""
  if (record.jevAbsentReason) parts.push(jevAbsentPart(record.jevAbsentReason, took))
  if (standInError) parts.push(tr("standInFailed", { error: standInError }))
  const top = [...(record.scores ?? [])].sort((a, b) => (b.probability ?? 0) - (a.probability ?? 0))[0]
  if (!top) return parts
  const raised = (record.riskFactors ?? []).some((factor) => factor.startsWith("semantic_"))
  const score = [
    tr(raised ? (record.semanticHigh ? "risk.high" : "risk.some") : "risk.none"),
    `${riskFactorNames([`semantic_${top.domain}`])} ${Math.round((top.probability ?? 0) * 100)}%`,
  ]
  const standIn = Boolean(record.jevAbsentReason) || record.semanticSource === "approvalModel"
  if (!standIn && took) score.push(took)
  parts.push(tr(standIn ? "standIn" : "jev", { result: score.join(" ") }))
  return parts
}

/** 没问（未配置、关着、暂停）只写状态：后面跟的是内部代号，也没有耗时可言；问了没答上来的写用时和报错。 */
function jevAbsentPart(value: string, took: string): string {
  const [code, detail] = splitCode(value)
  const state = known("jevAbsent", code) ?? tr("jevAbsent.other")
  if (code !== "timeout" && code !== "error" && code !== "unavailable") return tr("jev", { result: state })
  const what = tr("jev", { result: [state, took].filter(Boolean).join(" ") })
  return detail ? tr("withDetail", { what, detail }) : what
}

function reflectionPart(record: AgentConversationFlowApprovalRecord): string {
  const [code, detail] = splitCode(record.reflectionVerdict ?? "")
  const text = known("reflection", code) ?? tr("reflection.undecided")
  const took = record.reflectionMs ? formatDuration(record.reflectionMs) : ""
  const what = [text, took].filter(Boolean).join(" ")
  return detail ? tr("withDetail", { what, detail: known("reflection.why", detail) ?? detail }) : what
}
