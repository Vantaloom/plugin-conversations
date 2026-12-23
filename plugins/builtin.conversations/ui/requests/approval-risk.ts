// 一条审批算不算高风险：高风险的卡不抢焦点，也不能按 Enter 同意。

import type { AgentConversationFlowApprovalRequest } from "../flow/agent-conversation-flow/types/tool-and-approval-meta"

/** 日常开发里就有的风险因素（联网、启停进程）：自动审批见到只有这些的命令直接放行，这里同一条线。 */
const EVERYDAY_FACTORS: ReadonlySet<string> = new Set(["network_access", "process_management"])

/**
 * 自动审批看过的（带 riskFactors）按它的结论：除日常因素外还有别的，或者判成有风险却没列因素，都算高风险。
 * 没人看过内容的：工具自己声明有破坏性的算；命令也算，因为不知道它会做什么。
 */
export function isHighRiskApproval(approval: AgentConversationFlowApprovalRequest | undefined): boolean {
  if (!approval) return false
  if (approval.risk === "destructive") return true
  const factors = approval.riskFactors
  if (!factors) return Boolean(approval.command?.trim())
  if (approval.classification === "normal" || approval.classification === "safe") return false
  return factors.length === 0 || factors.some((factor) => !EVERYDAY_FACTORS.has(factor))
}
