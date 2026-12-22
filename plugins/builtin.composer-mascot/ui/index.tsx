// 输入框右上角的桌宠（旧版 ComposerMascot 原样搬来）：每个会话一只，跑的时候动起来。

import { CatIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { type ComposerSlotContext, CONVERSATION_SLOTS } from "../../builtin.conversations/ui/modules/conversation/extension-points"

import { ComposerMascot } from "./composer-mascot"
import { MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export const inject = ["ui"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.composer-mascot"))
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerCorner, {
    id: "mascot",
    order: 10,
    render: ({ conversation, running }) => <ComposerMascot running={running} seed={conversation.id} />,
  })
}
