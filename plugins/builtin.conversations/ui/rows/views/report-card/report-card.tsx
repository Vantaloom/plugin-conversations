// 原生汇报卡（0.15.29 由 sys-report 系统插件原生化）：present_report 工具落
// kind:"report" 事件（payload {title, html}），本组件在渲染期编译 flint 图表
// 块并经沙箱 iframe（PluginHtmlView 机制复用，预设 CSS 换成去边框的
// REPORT_KIT_CSS）呈现。历史会话里已存的 sys-report 插件卡事件
// （kind "plugin:sys-report:card-report"，payload.$card + data{html,title}）
// 同样映射到本渲染器——旧卡在新样式下继续可读。
//
// 外壳保留一层轻量容器（圆角 + 细边 + 卡底），内部无任何嵌套框——
// 「去边框化」由 REPORT_KIT_CSS 在沙箱内执法。

import * as React from "react"
import { t, useLocale } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

import { FileChartColumnIcon } from "lucide-react"

import {
  HTMLVIEW_MAX_CHARS,
  PluginHtmlView,
} from "./html-view"
import { cn } from "@vantaloom/ui/lib/utils"

import { transformReportCharts } from "./chart-compile"
import { REPORT_KIT_CSS } from "./report-kit-css"

const REPORT_MAX_HEIGHT = 560

/** kind 判定：原生 report 事件 或 历史 sys-report 插件卡事件。 */
export function isReportCardEventKind(kind: string): boolean {
  return kind === "report" || kind === "plugin:sys-report:card-report"
}

/**
 * 从事件里解出汇报内容。原生事件：payload.{title,html}；历史插件卡事件：
 * payload.data.{title,html}。解不出 html → null（调用方走通用兜底行）。
 */
export function reportCardContentOf(event: {
  kind: string
  title?: string
  payload?: Record<string, unknown>
}): { title: string; html: string } | null {
  const payload = event.payload
  if (!payload) {
    return null
  }
  const source =
    event.kind === "report"
      ? payload
      : typeof payload.data === "object" && payload.data !== null
        ? (payload.data as Record<string, unknown>)
        : null
  const html = typeof source?.html === "string" ? source.html : ""
  if (!html.trim()) {
    return null
  }
  const title =
    (typeof source?.title === "string" && source.title.trim()) ||
    event.title?.trim() ||
    t(NS, "report.title")
  return { title, html }
}

/** 汇报卡本体：轻量外壳 + 沙箱 iframe（编译期图表 + 去边框预设）。 */
export function ReportCard({
  title,
  html,
  className,
}: {
  title: string
  html: string
  className?: string
}) {
  // 图表编译在渲染期做一次（历史事件已展开 SVG，transform 幂等直通）。
  const locale = useLocale()
  // 图表里的字按当时的语言编进去，换语言要重编。
  const compiled = React.useMemo(() => transformReportCharts(html), [html, locale])
  const truncated = compiled.length > HTMLVIEW_MAX_CHARS
  const body = truncated ? compiled.slice(0, HTMLVIEW_MAX_CHARS) : compiled
  const openUrl = React.useCallback((url: string) => {
    window.open(url, "_blank", "noopener,noreferrer")
  }, [])
  return (
    <div
      className={cn(
        "my-0.5 w-full max-w-[min(640px,96%)] min-w-0 overflow-hidden rounded-xl border border-border/50 bg-card",
        className
      )}
      data-slot="report-card"
    >
      <div className="flex items-center gap-1.5 px-3.5 pt-2.5 pb-0.5">
        <FileChartColumnIcon className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate text-label leading-5 font-semibold text-foreground/85">
          {title}
        </span>
      </div>
      <div className="px-3.5 pb-2">
        <PluginHtmlView
          html={body}
          title={title}
          maxHeight={REPORT_MAX_HEIGHT}
          truncated={truncated}
          openUrl={openUrl}
          kitCss={REPORT_KIT_CSS}
        />
      </div>
    </div>
  )
}

/** 对话流行：article 外壳 + ReportCard；内容解不出时返回 null（调用方兜底）。 */
export function ReportCardEventRow({
  event,
}: {
  event: { kind: string; title?: string; payload?: Record<string, unknown> }
}) {
  const content = reportCardContentOf(event)
  if (!content) {
    return null
  }
  return (
    <article className="vtl-agent-event-row" data-kind="report">
      <ReportCard title={content.title} html={content.html} />
    </article>
  )
}
