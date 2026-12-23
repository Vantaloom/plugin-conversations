// 会话设置弹窗对插件开放的扩展点。
//
//   · 贡献列表 CONVERSATION_SETTINGS_PAGES：弹窗左栏里除了内置「会话概览」以外的每一页——比如 acp 的「生效参数与漂移
//     对比」「ACP 插件与身份」「会话数据」，技能与记忆。每页拿到会话 id 自己取数据；页的积木（卡片、行）在 api.ts。
//     `group: "main"` 的和概览排在细线上面（概览的 order 是 30），不写的排在细线下面；打开弹窗不指定页时停在左栏第一页。
//   · 事件 CONVERSATION_SETTINGS_EVENTS：ctx.emit(open, 会话 id, 页 id?) 打开某个会话的设置（不给页 = 左栏第一页）；
//     ctx.emit(close) 关掉（例如页里的按钮要跳到别的弹窗）。

import type * as React from "react"
import type { LabelText } from "@vantaloom/workbench-kernel"

export const CONVERSATION_SETTINGS_PAGES = "conversation-settings.pages"

export const CONVERSATION_SETTINGS_EVENTS = {
  open: "conversation-settings/open",
  close: "conversation-settings/close",
} as const

declare module "cordis" {
  interface Events {
    "conversation-settings/open"(conversationId: string, section?: string): void
    "conversation-settings/close"(): void
  }
}

export interface ConversationSettingsPageEntry {
  /** 同 id 后登记的取代先登记的；也是打开弹窗时 section 用的 id。 */
  id: string
  order?: number
  label: LabelText
  icon: React.ComponentType<{ className?: string }>
  description?: LabelText
  /** main = 和「会话概览」同一组（细线上面）；不写 = 细线下面那一组。 */
  group?: "main"
  render: (context: { conversationId: string }) => React.ReactNode
}
