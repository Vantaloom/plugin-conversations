import type { Context } from "@vantaloom/workbench-kernel"

import type { PromptCommandItem } from "../../builtin.conversations/ui/modules/composer/api"
import type { ComposerCommandSource } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { checkConversationTaskModeApplicable } from "./store"

export function taskModeCommandSource(ctx: Context): ComposerCommandSource {
  return {
    id: "task-mode-goal",
    order: 8,
    trigger: "slash",
    search(query, { conversationId }) {
      if (!conversationId || !checkConversationTaskModeApplicable(ctx, conversationId)) {
        return []
      }
      const q = query.trim().toLowerCase()
      const desc = t(NS, "cmd.goalDesc")
      if (q && !"goal".includes(q) && !desc.toLowerCase().includes(q)) {
        return []
      }
      const item: PromptCommandItem = {
        id: "task-mode:goal",
        kind: "slash",
        insert: "/goal",
        display: "goal",
        description: desc,
        headOnly: true,
        headHint: t(NS, "cmd.goalHint"),
      }
      return [item]
    },
  }
}
