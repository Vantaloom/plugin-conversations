// 收件箱入口：会话面板标题「会话」右边紧挨着的小图标按钮，有未读（没静音的）时右上角一个数。点了开 / 关浮出面板；
// 键盘打开时焦点进面板第一条。

import * as React from "react"
import { InboxIcon } from "lucide-react"

import { useConversationList } from "../../../builtin.conversations/ui/modules/conversation-data/api"
import { HeaderIconButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { type InboxState, useInboxSnapshot } from "./inbox-state"
import { badgeText, unreadCount } from "./read-state"

export function InboxTrigger({ state }: { state: InboxState }) {
  const _t = useT(NS)
  const snap = useInboxSnapshot(state)
  const records = useConversationList()
  const parentOf = React.useMemo(() => new Map(records.map((r) => [r.id, r.parentConversationId || undefined])), [records])
  const count = unreadCount(snap.items, snap.read, snap.muted, parentOf)
  const label = count > 0 ? `${_t("trigger.label")} · ${_t("trigger.unread", { count })}` : _t("trigger.label")

  return (
    <HeaderIconButton
      ref={(el: HTMLButtonElement | null) => state.setTrigger(el)}
      label={label}
      aria-expanded={snap.open}
      aria-haspopup="dialog"
      data-slot="inbox-trigger"
      className="size-6"
      onClick={(event) => {
        // 键盘（Enter / Space）点的：detail 为 0，打开后焦点进面板。
        state.toggle(event.detail === 0)
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && snap.open) {
          event.preventDefault()
          state.setOpen(false)
        }
      }}
    >
      <InboxIcon />
      {count > 0 ? (
        <span
          aria-hidden
          className="vtl-chip-in pointer-events-none absolute -top-0.5 -right-1 grid h-3.5 min-w-3.5 place-items-center rounded-full bg-info px-0.5 text-micro leading-none font-semibold text-white tabular-nums"
        >
          {badgeText(count)}
        </span>
      ) : null}
    </HeaderIconButton>
  )
}
