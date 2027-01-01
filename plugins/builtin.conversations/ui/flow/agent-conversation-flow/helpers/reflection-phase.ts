import type { AgentConversationFlowEvent } from "../types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

// L75 危险反思在工具调用那一行上的样子：acp-host 把阶段写在事件的 toolPhase 上（reflecting / reflected /
// reflection-cancelled），这里把它翻成行的状态与状态行文字。

/** 危险反思中的那条调用：「反思 <命令>」（命令行用命令原文，别的工具用标题）。 */
export function reflectingPhrase(event: AgentConversationFlowEvent): string {
  return t(NS, "activity.reflect", { target: (event.shellMeta?.command ?? event.title ?? "").trim() })
}

export type ToolLineState = "running" | "error" | "reflecting" | undefined

/**
 * 工具行整条的状态：正在反思 = 黄（任何工具都算）；反思后取消 = 红；命令行照旧运行中泛光、出错红；
 * 反思后放行回到平常的样子（末尾的勾见 reflectionPassed）。
 */
export function toolLineState(event: AgentConversationFlowEvent, running: boolean): ToolLineState {
  if (event.toolPhase === "reflecting") return "reflecting"
  if (event.toolPhase === "reflection-cancelled") return "error"
  // 等批准的命令还没开始跑：不泛光。
  if (!event.shellMeta || event.toolPhase === "approving" || event.toolPhase === "queued" || event.toolPhase === "preparing") return undefined
  if (running) return "running"
  return event.status === "failed" ? "error" : undefined
}

/** 危险反思后放行：命令末尾加一个勾。 */
export function reflectionPassed(event: AgentConversationFlowEvent): boolean {
  return event.toolPhase === "reflected"
}
