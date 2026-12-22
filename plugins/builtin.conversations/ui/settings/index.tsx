import { SlidersHorizontalIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import {
  CONVERSATION_LISTS,
  SESSION_SECTIONS,
  type SessionActionEntry,
} from "../modules/conversation/extension-points"
import { SHELL_SLOTS } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { CONVERSATION_LIST_SLOTS, type ConversationMenuContext } from "../modules/conversation-list/extension-points"
import { registerMessages, t, useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { ConversationSettingsDialogHost } from "./conversation-settings-window"
import { closeConversationSettings, openConversationSettings } from "./dialog-store"
import { CONVERSATION_SETTINGS_EVENTS } from "../modules/conversation-settings/extension-points"
import { MESSAGES, NS } from "./i18n"

function SidebarConversationSettingsMenuItem({
  conversation,
  Item,
}: ConversationMenuContext) {
  const _t = useT(NS)
  const disabled = conversation.forkStatus === "running"
  return (
    <Item
      disabled={disabled}
      onSelect={() => {
        if (!disabled) {
          openConversationSettings(conversation.id)
        }
      }}
    >
      <SlidersHorizontalIcon />
      <span className="flex-1">{_t("menu.openSettings")}</span>
    </Item>
  )
}

export const inject = ["ui", "shell", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.on(CONVERSATION_SETTINGS_EVENTS.open, (conversationId, section) => openConversationSettings(conversationId, section ?? null))
  ctx.on(CONVERSATION_SETTINGS_EVENTS.close, () => closeConversationSettings())
  // 插件停用时弹窗跟着关（状态只在这个插件里，不留给下次启用）。
  ctx.effect(() => () => closeConversationSettings())

  ctx.ui.contributeSlot<ConversationMenuContext>(CONVERSATION_LIST_SLOTS.conversationMenu, {
    id: "conversation-settings.sidebar-menu-item",
    order: 4,
    render: (menuCtx) => <SidebarConversationSettingsMenuItem {...menuCtx} />,
  })

  ctx.ui.contribute<SessionActionEntry>(CONVERSATION_LISTS.sessionActions, {
    id: "conversation-settings.header-action",
    section: SESSION_SECTIONS.main,
    order: 15,
    label: () => t(NS, "menu.openSettings"),
    icon: <SlidersHorizontalIcon />,
    run: (c) => {
      if (c.snapshot.record.id) {
        openConversationSettings(c.snapshot.record.id)
      }
    },
  })

  ctx.ui.contributeSlot(SHELL_SLOTS.stageOverlay, {
    id: "conversation-settings.dialog-host",
    order: 35,
    render: () => <ConversationSettingsDialogHost />,
  })
}
