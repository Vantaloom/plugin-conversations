import type { ConversationDeleteGuard, ConversationDeletePlan } from "../../modules/conversation-data/extension-points"

/**
 * 依次过删前关卡，合起来的删除计划；有一个给 null 就是不删。全都同步给回时同步给结果（没终端的会话照旧马上删）。
 */
export function runDeleteGuards(
  guards: readonly ConversationDeleteGuard[],
  conversationId: string
): ConversationDeletePlan | null | Promise<ConversationDeletePlan | null> {
  const ordered = [...guards].sort((a, b) => (a.order ?? 100) - (b.order ?? 100))
  const merge = (plan: ConversationDeletePlan, next: ConversationDeletePlan): ConversationDeletePlan => ({
    keepFilesInUse: Boolean(plan.keepFilesInUse || next.keepFilesInUse),
  })
  let plan: ConversationDeletePlan = {}
  for (let i = 0; i < ordered.length; i++) {
    const outcome = ordered[i]!.beforeDelete(conversationId)
    if (outcome instanceof Promise) {
      const rest = ordered.slice(i + 1)
      const sofar = plan
      return outcome.then(async (first) => {
        if (!first) return null
        let acc = merge(sofar, first)
        for (const guard of rest) {
          const next = await guard.beforeDelete(conversationId)
          if (!next) return null
          acc = merge(acc, next)
        }
        return acc
      })
    }
    if (!outcome) return null
    plan = merge(plan, outcome)
  }
  return plan
}
