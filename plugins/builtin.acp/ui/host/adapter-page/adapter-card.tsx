// 适配器设置页的卡片外壳与一行设置（各张卡共用）。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"

export function AdapterCardShell({
  title,
  meta,
  action,
  children,
}: {
  title: string
  meta?: React.ReactNode
  action?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className="overflow-hidden rounded-xl border border-border bg-background">
      <div className="flex h-11 items-center justify-between gap-3 border-b border-border px-4">
        <div className="flex min-w-0 items-baseline gap-2.5">
          <h3 className="text-body font-semibold text-foreground">{title}</h3>
          {meta ? (
            <span className="truncate font-mono text-label text-muted-foreground">{meta}</span>
          ) : null}
        </div>
        {action ? <div className="flex shrink-0 items-center gap-1.5">{action}</div> : null}
      </div>
      <div className="flex flex-col">{children}</div>
    </section>
  )
}

export function AdapterFieldRow({
  children,
  className,
}: {
  children: React.ReactNode
  className?: string
}) {
  return (
    <div
      className={cn(
        "flex min-h-12 items-center justify-between gap-4 border-b border-border px-4 py-2 last:border-b-0",
        className
      )}
    >
      {children}
    </div>
  )
}
