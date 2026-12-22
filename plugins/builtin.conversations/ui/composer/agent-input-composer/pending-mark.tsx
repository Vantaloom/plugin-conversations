// 「预选，下一轮生效」的轻量样子：控件文字淡一点、下面一道虚下划线，悬停提示「智能体空闲后生效」。生效后下划线颜色
// 渐隐成透明、文字回到正常（只动颜色与透明度，不改宽度，不跳）。

import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

export function PendingMark({
  pending,
  hintKey = "pending.hint",
  className,
  children,
}: {
  pending?: boolean
  hintKey?: "pending.hint" | "pending.effortHint"
  className?: string
  children: React.ReactNode
}) {
  const _t = useT(NS)
  return (
    <Hint label={pending ? _t(hintKey) : undefined} side="top">
      <span
        data-pending={pending ? "" : undefined}
        className={cn(
          "underline decoration-dashed decoration-1 underline-offset-[3px] transition-[text-decoration-color,opacity] duration-150",
          "[&>*]:underline [&>*]:decoration-dashed [&>*]:decoration-1 [&>*]:underline-offset-[3px] [&>*]:transition-[text-decoration-color] [&>*]:duration-150",
          pending
            ? "decoration-current opacity-70 [&>*]:decoration-current"
            : "decoration-transparent [&>*]:decoration-transparent",
          className
        )}
      >
        {children}
      </span>
    </Hint>
  )
}
