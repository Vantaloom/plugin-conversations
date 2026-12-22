// 右侧「对话」卡片：右轨第 1 个按钮，在卡片里接着当前会话聊。面板挂在缝 companion.panel.chat 上，
// 别的插件能 wrap / override；停用插件 = 按钮撤下，面板正开着就一并收起卡片。

import { type Context, Seam } from "@vantaloom/workbench-kernel"

import { CompanionChatGlyph } from "@vantaloom/plugin-sdk/plugins/companion/api"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { ChatCompanionPanel } from "./chat-panel"
import { CHAT_PANEL_SEAM } from "../modules/companion-chat/extension-points"
import { MESSAGES, NS } from "./i18n"

export const inject = ["shell", "ui", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.defineSeam(CHAT_PANEL_SEAM, ChatCompanionPanel)
  ctx.shell.registerCompanionItem({
    id: "chat",
    label: t(NS, "panel.title"),
    i18nNs: NS,
    order: 10,
    icon: ({ active }) => <CompanionChatGlyph active={active} />,
    panel: () => <Seam id={CHAT_PANEL_SEAM} />,
  })
}
