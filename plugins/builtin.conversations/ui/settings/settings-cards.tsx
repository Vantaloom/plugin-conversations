// 会话设置弹窗里一页的积木：带标题行的卡片、卡片里的一行、时间的写法。框架自己的「会话概览」和别的插件登记的页
// （CONVERSATION_SETTINGS_PAGES）用同一套，页与页长得一样。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"

export function ConversationSettingsCard({
  title,
  action,
  children,
}: {
  title: string
  action?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className="overflow-hidden rounded-xl border border-border bg-background">
      <div className="flex min-h-11 items-center justify-between gap-3 border-b border-border px-4 py-2">
        <h3 className="text-body font-semibold text-foreground">{title}</h3>
        {action ? <div className="flex shrink-0 items-center gap-1.5">{action}</div> : null}
      </div>
      <div className="flex flex-col">{children}</div>
    </section>
  )
}

export function ConversationSettingsRow({
  children,
  className,
}: {
  children: React.ReactNode
  className?: string
}) {
  return (
    <div
      className={cn(
        "flex min-h-12 items-center justify-between gap-4 border-b border-border px-4 py-2.5 last:border-b-0",
        className
      )}
    >
      {children}
    </div>
  )
}

export function formatConversationSettingsTime(unixMs: number | undefined): string {
  if (!unixMs || unixMs <= 0) return "—"
  try {
    return new Date(unixMs).toLocaleString()
  } catch {
    return "—"
  }
}
