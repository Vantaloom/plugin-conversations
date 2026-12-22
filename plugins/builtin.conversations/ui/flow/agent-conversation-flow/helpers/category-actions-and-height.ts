import { userBubblePreview } from "../user-bubble-preview"
import type { AgentConversationFlowEvent } from "../types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

export function stripPlanGlyph(title: string): string {
  return title
    .replace(/^(?:[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}✅❌✓▶️]+)\s*/u, "")
    .trim()
}

export function planCategoryAction(event: AgentConversationFlowEvent): {
  category: string
  action: string
} {
  const clean = stripPlanGlyph(event.title)
  if (event.kind === "plan-task") {
    let action = clean
    if (clean.includes(t(NS, "plan.activeTask"))) action = t(NS, "plan.updateActiveTask")
    else if (
      clean.includes(t(NS, "plan.taskUpdated")) ||
      clean === t(NS, "plan.taskUpdated")
    ) {
      action = t(NS, "plan.updateTaskStatus")
    }
    return { category: t(NS, "plan.task"), action }
  }
  if (event.kind === "plan-question") {
    return { category: t(NS, "plan.plan"), action: t(NS, "plan.askUser") }
  }
  if (event.kind === "plan-approval") {
    return { category: t(NS, "plan.plan"), action: t(NS, "plan.waitApproval") }
  }
  if (event.kind === "plan-compact") {
    return { category: t(NS, "plan.plan"), action: t(NS, "plan.compact") }
  }
  let action = clean
  if (clean.includes(t(NS, "plan.compile"))) action = t(NS, "plan.compileTree")
  else if (clean.includes(t(NS, "plan.spec"))) action = t(NS, "plan.updateSpec")
  else if (clean.includes(t(NS, "plan.cancel"))) action = t(NS, "plan.cancelPlan")
  else if (clean.includes(t(NS, "plan.void"))) action = t(NS, "plan.voidQuestions")
  else if (clean.includes(t(NS, "plan.plan"))) action = t(NS, "plan.updatePlan")
  return { category: t(NS, "plan.plan"), action }
}

export function browserCategoryAction(event: AgentConversationFlowEvent): {
  category: string
  action: string
} {
  const clean = stripPlanGlyph(event.title)
  // 浏览器工具（vantaloom_browser_*）的行标题是「英文动词 对象」（sdk/go/harness/assimilate_browser.go），这里把动词换成用户的语言。
  const modeMap: Array<[RegExp, string]> = [
    [/^open\b/i, t(NS, "browser.open")],
    [/^search\b/i, t(NS, "browser.search")],
    [/^forward\b/i, t(NS, "browser.forward")],
    [/^reload\b/i, t(NS, "browser.reload")],
    [/^inspect\b/i, t(NS, "browser.inspect")],
    [/^query\b/i, t(NS, "browser.query")],
    [/^diff\b/i, t(NS, "browser.diff")],
    [/^select\b/i, t(NS, "browser.select")],
    [/^hover\b/i, t(NS, "browser.hover")],
    [/^focus\b/i, t(NS, "browser.focus")],
    [/^wait\b/i, t(NS, "browser.wait")],
    [/^dialog accept\b/i, t(NS, "browser.dialogAccept")],
    [/^dialog dismiss\b/i, t(NS, "browser.dialogDismiss")],
    [/^pages\b/i, t(NS, "browser.pages")],
    [/^close\b/i, t(NS, "browser.close")],
    [/^release\b/i, t(NS, "browser.release")],
    [/^login\b/i, t(NS, "browser.login")],
    [/^console\b/i, t(NS, "browser.console")],
    [/^eval\b/i, t(NS, "browser.eval")],
    [/^(navigate|go_to|goto)\b/i, t(NS, "browser.navigate")],
    [/^click\b/i, t(NS, "browser.click")],
    [/^(type|input)\b/i, t(NS, "browser.type")],
    [/^scroll\b/i, t(NS, "browser.scroll")],
    [/^(key|send_keys)\b/i, t(NS, "browser.pressKey")],
    [/^(back|go_back)\b/i, t(NS, "browser.back")],
    [/^find\b/i, t(NS, "browser.find")],
    [/^extract\b/i, t(NS, "browser.extract")],
    [/^screenshot\b/i, t(NS, "browser.screenshot")],
    [/^(switch_tab|switch)\b/i, t(NS, "browser.switchTab")],
    [/^close_tab\b/i, t(NS, "browser.closeTab")],
    [/^tabs?\b/i, t(NS, "browser.tab")],
    [/^state\b/i, t(NS, "browser.readState")],
  ]
  for (const [pattern, verb] of modeMap) {
    if (pattern.test(clean)) {
      const rest = clean.replace(pattern, "").trim()
      return { category: t(NS, "browser.browse"), action: rest ? `${verb} ${rest}` : verb }
    }
  }
  return { category: t(NS, "browser.browse"), action: clean }
}

export function orchestrationHint(event: AgentConversationFlowEvent): string {
  if (event.kind === "agent") {
    if (event.delivered === true) {
      return t(NS, "mail.delivered")
    }
    if (event.woke === true) {
      return t(NS, "mail.woke")
    }
    if (event.peerConversationId && /消息/.test(event.title)) {
      return t(NS, "mail.queued")
    }
    return ""
  }
  return ""
}

export function estimateEventHeight(event: AgentConversationFlowEvent) {
  if (event.kind === "report" || event.kind === "view") {
    return 320
  }
  if (event.kind === "roundgroup") {
    return 40
  }
  if (event.kind === "roundstatus") {
    return 32
  }
  if (event.kind === "artifacts") {
    // 量宽就绪前的估值：一行小方卡（上下 3 + 4 + 92）；就绪后按 artifact-cards-layout.ts 精确算。
    return 106
  }
  if (event.kind === "user") {
    return userBubblePreview(event.title ?? "").truncated ? 285 : 72
  }
  if (event.kind === "assistant" || event.kind === "done") {
    const textLength = event.title.length + (event.detail?.length ?? 0)
    return Math.max(42, Math.min(260, 28 + Math.ceil(textLength / 68) * 22))
  }
  if (event.kind === "read" || event.kind === "search" || event.kind === "tool") {
    return event.files?.length ? 28 + Math.min(event.files.length, 5) * 26 : 26
  }
  if (event.kind === "subagent") {
    // 「分发子代理 xxx」一行（builtin.subagents），和工具行一样高。
    return 26
  }
  if (event.kind === "change") {
    return Math.max(42, Math.min(180, 10 + (event.files?.length ?? 1) * 43))
  }
  if (event.kind === "limit") {
    return 80
  }
  if (event.kind === "question") {
    const q = (event as { question?: { status?: string; questions?: unknown[] } }).question
    return q?.status === "answered" ? 32 + (q.questions?.length ?? 1) * 46 : 28
  }
  if (event.kind === "error") {
    return 28
  }
  if (event.kind === "plan-question" || event.kind === "plan-approval") {
    return event.detail ? 60 : 30
  }
  if (
    event.kind === "plan" ||
    event.kind === "plan-task" ||
    event.kind === "plan-compact" ||
    event.kind === "plan-answer" ||
    event.kind === "plan-decision"
  ) {
    return 28
  }
  return event.detail ? 54 : 26
}
