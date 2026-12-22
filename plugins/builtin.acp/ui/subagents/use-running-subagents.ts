import * as React from "react"

import { useConversation, useConversationList } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import type { AgentConversationFlowEvent } from "../../../builtin.conversations/ui/modules/conversation-flow/api"

import { type RunningSubagent, runningSubagents } from "./subagent-model"

const NO_EVENTS: AgentConversationFlowEvent[] = []

/**
 * 这个会话里进行中的子代理。派发调用只在会话跑着时才可能还在跑（停下后残留的 running 状态不算）；后台子代理的
 * 子会话看它自己的运行状态。
 */
export function useRunningSubagents(conversationId: string): RunningSubagent[] {
  const snapshot = useConversation(conversationId)
  const records = useConversationList()
  const events = snapshot.running ? snapshot.events : NO_EVENTS
  return React.useMemo(() => runningSubagents(events, records, conversationId), [events, records, conversationId])
}
