// 哪条事件另起一轮：用户消息另起一轮，但送进正在跑的那一轮的插话（inRound）、问答的回答（askAnswers）属于当前轮。
// 数据层（会话窗口、轮数）与对话流（分组）共用这一条规则。

export function isRoundCutUserEvent(event: {
  kind: string
  inRound?: boolean
  askAnswers?: readonly unknown[]
}): boolean {
  return event.kind === "user" && !event.inRound && !(event.askAnswers && event.askAnswers.length > 0)
}
