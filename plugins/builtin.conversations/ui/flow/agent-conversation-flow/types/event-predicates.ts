import type { AgentConversationFlowEvent } from "./event-types"

export function isToolCallEvent(event: AgentConversationFlowEvent): boolean {
  switch (event.kind) {
    case "tool":
    case "read":
    case "search":
    case "change":
    case "browser":
    case "skill":
    case "memory":
    case "plugin-call":
    case "subagent":
    case "report":
      return true
    default:
      return false
  }
}

export function displayText(
  event: AgentConversationFlowEvent,
  field: "title" | "detail"
): string | undefined {
  const translated = event.translation?.[field]
  if (translated && translated.trim()) {
    return translated
  }
  return field === "title" ? event.title : event.detail
}

export function hasTranslation(event: AgentConversationFlowEvent): boolean {
  const tr = event.translation
  return Boolean((tr?.title && tr.title.trim()) || (tr?.detail && tr.detail.trim()))
}

export function getFileDisplayName(name: string) {
  return name.split(/[\\/]/).filter(Boolean).at(-1) ?? name
}

export function getEventRowKey(event: AgentConversationFlowEvent, index: number) {
  return event.rowKey || event.id || `index-${index}`
}
