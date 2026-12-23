// 「需要你的输入」停靠卡：智能体停下来等用户回应的东西画在输入框正上方同一张卡上。
// 自带一个来源——命令审批（会话里还在等决定的审批事件）；别的来源（Jev 自动审批复核、危险反思……）往
// INPUT_REQUEST_LISTS.sources 登记，见 extension-points.ts。

import { MessageSquareWarningIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import {
  SETTINGS_DIALOG_IDS,
  SETTINGS_PAGE_GROUPS,
  settingsPagesList,
  type SettingsPageEntry,
} from "@vantaloom/plugin-sdk/plugins/settings/extension-points"

import {
  CONVERSATION_LISTS,
  CONVERSATION_SLOTS,
  type ComposerLockEntry,
  type ComposerSlotContext,
} from "../modules/conversation/extension-points"
import { INBOX_LISTS, type InboxSource } from "../../../builtin.inbox/ui/modules/inbox/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { ApprovalSettingsClient } from "./approval-settings-client"
import { ApprovalSettingsPage } from "./approval-settings-page"

import { createCommandApprovalSource } from "./command-approval-source"
import { INPUT_REQUEST_LISTS, type InputRequestSource, type PendingEventFeed } from "../modules/input-requests/extension-points"
import { createInputRequestInboxSource } from "./inbox-source"
import { ComposerLockStore } from "./composer-locks"
import { InputRequestDock } from "./input-request-dock"
import { MESSAGES, NS } from "./i18n"
import { AgentHostPendingFeed } from "./pending-feed"
import { RequestFocus } from "./request-focus"

export const inject = ["ui", "conversations", "backend"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.conversations"))
  ctx.ui.contribute<InputRequestSource>(
    INPUT_REQUEST_LISTS.sources,
    createCommandApprovalSource((conversationId, approvalId, decision, note) =>
      ctx.conversations.decideApproval?.(conversationId, approvalId, decision, note)
    )
  )
  ctx.ui.contribute<PendingEventFeed>(INPUT_REQUEST_LISTS.feeds, new AgentHostPendingFeed(ctx))
  const focus = new RequestFocus()
  const locks = new ComposerLockStore()
  ctx.ui.contribute<ComposerLockEntry>(CONVERSATION_LISTS.composerLocks, locks)
  ctx.ui.contribute<InboxSource>(INBOX_LISTS.sources, createInputRequestInboxSource(ctx, focus))
  const settingsClient = new ApprovalSettingsClient(ctx)
  const pageSpec: SettingsPageEntry = {
    id: "input-requests",
    group: "extensions",
    order: 55,
    label: () => t(NS, "settings.title"),
    icon: MessageSquareWarningIcon,
    description: () => t(NS, "settings.description"),
    mode: "scroll",
    render: () => <ApprovalSettingsPage client={settingsClient} />,
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.extensions), pageSpec)
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), { ...pageSpec, group: SETTINGS_PAGE_GROUPS.agent, requiresPin: true })
  ctx.ui.contributeSlot<ComposerSlotContext>(CONVERSATION_SLOTS.composerDock, {
    id: "input-requests",
    // 最贴着输入框（停靠卡片按 order 从上往下叠）：要用户马上回应的东西离手最近。
    order: 90,
    render: ({ conversation }) => <InputRequestDock conversationId={conversation.id} focus={focus} locks={locks} />,
  })
}
