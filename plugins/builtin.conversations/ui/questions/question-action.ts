// 只有宿主明确说这道题已结束才当作终态。路由、会话等也会报 not_found，不能按错误码一概吞掉。
function questionEnded(error: unknown): boolean {
  const err = error as { code?: unknown; rawMessage?: unknown; message?: unknown } | null
  const text = String(err?.rawMessage ?? err?.message ?? error).trim()
  const code = err?.code
  return (
    ((code == null || code === 5 || code === "not_found") &&
      /^(?:(?:\[not[ _]found\]|not_found:)\s*)?question is no longer waiting for an answer$/i.test(text)) ||
    ((code == null || code === 9 || code === "failed_precondition") &&
      /^(?:(?:\[failed[ _]precondition\]|failed_precondition:)\s*)?question was already answered$/i.test(text))
  )
}

/** touch 成功仍在作答；提交、跳过成功或题目已失效才收卡。其他失败留给卡片提示和重试。 */
export async function runQuestionAction(action: "touch" | "answer" | "skip", rpc: Promise<void>): Promise<boolean> {
  try {
    await rpc
    return action !== "touch"
  } catch (error) {
    if (questionEnded(error)) return true
    throw error
  }
}
