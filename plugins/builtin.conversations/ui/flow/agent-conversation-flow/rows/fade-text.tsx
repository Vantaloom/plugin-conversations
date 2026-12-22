import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"

// 一行放不下时渐隐，而不是省略号（2026-12-01 用户定）。渐隐哪一头看是什么工具：
//   - "end"（默认）：开头最要紧——命令（命令名在最前）、文件名列表、思考、正在做什么；
//   - "start"：结尾最要紧——路径（探索的文件夹，真实场景里很长，末尾那几段才说明是哪儿）。
// 只在真的放不下时才加渐隐（量 scrollWidth，跟着尺寸变化重量），放得下的短文字一个像素都不淡。
// "start" 用 direction: rtl 的老办法：外层从右往左排，溢出就往左边溢，看到的是尾巴；内层隔离回
// 从左往右，文字顺序不变；放得下时 text-align: left 让它照常靠左。

export function FadeText({
  side = "end",
  className,
  children,
  ...rest
}: Omit<React.HTMLAttributes<HTMLSpanElement>, "children"> & {
  side?: "start" | "end"
  children: React.ReactNode
}) {
  const ref = React.useRef<HTMLSpanElement>(null)
  const [overflowing, setOverflowing] = React.useState(false)

  const measure = React.useCallback(() => {
    const el = ref.current
    if (!el) return
    setOverflowing(el.scrollWidth - el.clientWidth > 1)
  }, [])

  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    if (el.firstElementChild) observer.observe(el.firstElementChild)
    return () => observer.disconnect()
  }, [measure])

  // 内容变了（流式出字、文件名换了）也重量一次；值没变时 setState 自己会跳过。
  React.useLayoutEffect(measure)

  return (
    <span
      ref={ref}
      {...rest}
      className={cn("vtl-fade-text", className)}
      data-fade-side={side}
      data-overflowing={overflowing ? "" : undefined}
    >
      {side === "start" ? <span className="vtl-fade-text-inner">{children}</span> : children}
    </span>
  )
}
