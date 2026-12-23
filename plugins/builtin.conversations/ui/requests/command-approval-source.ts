// 命令审批来源：会话里还在等决定的审批事件（harness 拦下的 Vantaloom 工具调用、ACP 智能体的权限请求）。
// 计划确认（Claude Code 的 ExitPlanMode = switch_mode 权限请求）也是一条审批：照样在这里批，收件箱里写「等待确认计划」。

import { ClipboardCheckIcon, ShieldAlertIcon } from "lucide-react"

import type { AgentConversationFlowEvent } from "../modules/conversation-flow/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type { InputRequest, InputRequestDecision, InputRequestSource } from "../modules/input-requests/extension-points"
import { reasonWithFactors } from "../flow/agent-conversation-flow/helpers/risk-factors"
import { isHighRiskApproval } from "./approval-risk"
import { NS } from "./i18n"
import { firstLine } from "./pending-select"

/** 审批来源自己的数据：是不是计划确认。 */
interface ApprovalPayload {
  plan: boolean
}

/** 一条待审批事件 → 停靠卡上的请求；没有审批 id 的事件没法回应，不收。 */
export function approvalEventToRequest(event: AgentConversationFlowEvent): InputRequest | null {
  if (event.kind !== "approval" || event.status !== "pending") return null
  const approvalId = event.approvalId ?? event.approval?.id
  if (!approvalId) return null
  const a = event.approval
  const deadline =
    a?.deadlineUnixMs && (a.timeoutAction === "approve" || a.timeoutAction === "reject" || a.timeoutAction === "ai")
      ? { atMs: a.deadlineUnixMs, action: a.timeoutAction }
      : undefined
  const highRisk = isHighRiskApproval(a)
  // 自动审批要的卡（护栏窗口、预筛交人工）带它的理由。
  const reason = reasonWithFactors(a?.gateReason?.trim() ?? "", a?.riskFactors)
  const payload: ApprovalPayload = { plan: (a as { acpKind?: string } | undefined)?.acpKind === "switch_mode" }
  const command = event.approval?.command?.trim()
  if (command) {
    return {
      id: event.id,
      target: approvalId,
      body: command,
      bodyKind: "shell",
      caption: event.approval?.purpose?.trim() || undefined,
      reason: reason || undefined,
      highRisk,
      deadline,
      payload,
    }
  }
  const body = event.approval?.summary?.trim() || event.detail?.trim() || event.title.trim()
  // 计划确认的标题是智能体的工具名（Claude Code 的 ExitPlanMode）：卡上写「确认计划」，不露工具名。
  const caption = payload.plan ? t(NS, "caption.plan") : event.title.trim() || undefined
  return {
    id: event.id,
    target: approvalId,
    body,
    bodyKind: "text",
    caption,
    // 没有命令的卡，原文写的就是理由，不重复一遍。
    reason: reason && reason !== body ? reason : undefined,
    highRisk,
    deadline,
    payload,
  }
}

export function createCommandApprovalSource(
  decideApproval: (conversationId: string, approvalId: string, decision: "approve" | "reject", note: string) => void
): InputRequestSource {
  return {
    id: "command-approval",
    order: 10,
    select(events, { running }) {
      if (!running) return []
      const out: InputRequest[] = []
      for (const event of events) {
        const request = approvalEventToRequest(event)
        if (request) out.push(request)
      }
      return out
    },
    decide({ conversationId, request, decision, note }: InputRequestDecision) {
      decideApproval(conversationId, request.target, decision, note)
    },
    describe(request) {
      const plan = (request.payload as ApprovalPayload | undefined)?.plan === true
      return {
        icon: plan ? ClipboardCheckIcon : ShieldAlertIcon,
        status: t(NS, plan ? "describe.plan" : "describe.approval"),
        summary: firstLine(request.bodyKind === "shell" || plan ? request.body : request.caption || request.body),
      }
    },
  }
}
