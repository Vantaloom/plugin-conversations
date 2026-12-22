import type { AgentInputComposerLabels } from "./types"
import { MESSAGES } from "../i18n"

const defaultLabels: AgentInputComposerLabels = {
  placeholder: "Ask the agent to inspect, change, or explain this workspace...",
  mode: "Mode",
  model: "Model",
  attach: "Attach context",
  removeChip: "Remove context",
  removeAttachment: "Remove attachment",
  contextUsage: "Context usage",
  contextUsed: "used",
  contextTokenSummary: "used {used} / {total}",
  contextWindowUnknown: "window unknown",
  contextUsedOnly: "used {used}",
  toolCalls: "Tool calls",
  userMessages: "User messages",
  otherContext: "Other context",
  compressContext: "Compress context",
  compressPrecise: "Precise",
  compressExtreme: "Extreme",
  send: "Run",
  stop: "Stop",
  interject: MESSAGES.zh["toolbar.interject"],
}

export { defaultLabels }
