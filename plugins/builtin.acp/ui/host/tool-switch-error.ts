// 会话数据页切换工具失败时提示什么：智能体正在这个会话里干活（宿主回 failed_precondition）有专门的一句，
// 其余照实带上错误。

export type ToolSwitchFailure = { key: "sessionData.toggleBusy" } | { key: "sessionData.toggleFailed"; error: string }

export function toolSwitchFailure(err: unknown): ToolSwitchFailure {
  const message = err instanceof Error ? err.message : String(err)
  if (message.trimStart().startsWith("[failed_precondition]")) return { key: "sessionData.toggleBusy" }
  return { key: "sessionData.toggleFailed", error: message }
}
