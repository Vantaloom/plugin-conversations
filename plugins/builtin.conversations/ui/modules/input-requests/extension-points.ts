// 「需要你的输入」停靠卡对外开放的扩展点。
//
// 智能体停下来等用户的东西都画成输入框正上方的同一张卡：第一行「需要你的输入」，下面是要确认的原文（默认 4 行，
// 点一下拉长到固定高度、可滚动看全文，再点缩回），最下面一排「同意」「拒绝」和一个附言框——附言随决定一起交给智能体。
// 命令审批是这个插件自带的来源；以后 Jev 自动审批的复核、危险反思等，各往 INPUT_REQUEST_SOURCES 登记一个来源即可，
// 卡片本身不用动。

import type * as React from "react"

import type { AgentConversationFlowEvent } from "../conversation-flow/api"

export const INPUT_REQUEST_LISTS = {
  /** 待用户回应的请求从哪来。entry: InputRequestSource */
  sources: "input-requests.sources",
  /**
   * 跨会话「现在在等用户的事件」从哪来（主会话的卡里排子代理的请求、收件箱都靠它，不去翻每个会话的事件）。
   * entry: PendingEventFeed。本插件自带一条：acp-host 与 harness 的主题（远端机器按需拉 RPC）。
   */
  feeds: "input-requests.feeds",
} as const

/** 一条等用户回应的请求。 */
export interface InputRequest {
  /** 稳定且全会话唯一的 id（用会话事件的 id；决定后卡片按它先藏起来，不等后端回写）。 */
  id: string
  /** 回应时要交给后端的对象 id（审批 id 等）。 */
  target: string
  /** 要用户确认的原文（命令行、要写的内容……），等宽显示。 */
  body: string
  /** 原文怎么着色：shell = 命令行语法着色；text = 原样。 */
  bodyKind: "shell" | "text"
  /** 标题行后面的一句（命令的目的、工具名），可空。 */
  caption?: string
  /** 为什么要用户决定，可能很长：在原文下面整段写出来，不截断。 */
  reason?: string
  /** 高风险：卡上标出来，不抢焦点，也不能按 Enter 同意。 */
  highRisk?: boolean
  /**
   * 到点自动处理：卡片上倒数，到点由后端按 action 处理——approve / reject（审批设置的倒计时）、expire（提问的时限：
   * 开始作答前到点就作废）。
   */
  deadline?: { atMs: number; action: "approve" | "reject" | "expire" | "ai" }
  /** 来源自己的数据（自带卡片内容的来源用，比如提问的题目）。 */
  payload?: unknown
}

/** 自带卡片内容的来源拿到的东西：答完调 onDone，卡片先藏起来，不等后端回写。 */
export interface InputRequestBodyProps {
  conversationId: string
  request: InputRequest
  onDone: () => void
}

/** 用户对一条请求作出的决定。 */
export interface InputRequestDecision {
  conversationId: string
  request: InputRequest
  decision: "approve" | "reject"
  /** 用户随决定附的话（已去掉首尾空白，可为空）。 */
  note: string
}

/** 收件箱与子代理标签里怎么称呼一条请求。 */
export interface InputRequestDescription {
  icon: React.ComponentType<{ className?: string }>
  /** 状态短语（「等待审批」「等待回答」「等待确认计划」）。 */
  status: string
  /** 一行摘要（命令、问题……）。 */
  summary: string
}

/** 一条「现在在等用户」的事件：和它在会话里那条长得一样，来源的 select 直接认。 */
export interface PendingEvent {
  conversationId: string
  event: AgentConversationFlowEvent
}

/** 一路跨会话的「在等用户的事件」。 */
export interface PendingEventFeed {
  id: string
  subscribe(listener: () => void): () => void
  /** 现在在等的全部事件；没变时给同一个数组。 */
  snapshot(): readonly PendingEvent[]
  /** 第一份完整清单到手了没有（到手前收件箱不清理已读记录）。 */
  ready(): boolean
}

/** 一种请求的来源：从会话事件里挑出待处理的请求，用户决定后由它自己去执行。 */
export interface InputRequestSource {
  id: string
  order?: number
  /**
   * 按事件顺序挑出这个会话里待处理的请求（纯函数，输入没变就给出同样的结果）。running = 会话正在跑：
   * 停下来的会话不会再等谁回应，留在事件里的「待处理」是没收尾的残留（比如插件重启），不该再弹出来。
   */
  /** live 表示宿主目前仍接受决定的请求清单。历史事件可能来自已结束的轮次。 */
  select(events: readonly AgentConversationFlowEvent[], context: { running: boolean; live?: boolean }): InputRequest[]
  /** 默认卡片（同意 / 拒绝 + 附言）上的决定；自带 Body 的来源用不到。 */
  decide(decision: InputRequestDecision): void
  /** 自带的卡片内容（标题行、左右切换、倒计时仍由卡片画）；不给 = 默认的原文 + 同意 / 拒绝 + 附言。 */
  Body?: React.ComponentType<InputRequestBodyProps>
  /** 收件箱里怎么写这一条；不给 = 「需要你的输入」+ 原文第一行。 */
  describe?(request: InputRequest): InputRequestDescription
  /** 这个会话有这种请求在等时锁上主输入框（智能体在等回答提问，H3）；子会话冒上来的不算。 */
  locksComposer?: boolean
}
