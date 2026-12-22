// 右侧卡片「轨迹」（builtin.companion-trace）：右轨第 2 个按钮。列出当前对话的每一次工具调用。
// 每一种调用长什么样是贡献列表 TRACE_KINDS 的一条，内置的在这里登记；面板挂在缝 companion.panel.trace 上，
// 别的插件能 wrap / override。

import { ListTreeIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"
import { Seam } from "@vantaloom/workbench-kernel"
import { CompanionTraceGlyph } from "@vantaloom/plugin-sdk/plugins/companion/api"

import { BUILTIN_TRACE_KINDS } from "./builtin-kinds"
import { TRACE_EVENTS, TRACE_KINDS, TRACE_PANEL_SEAM, type TraceKindEntry } from "./modules/companion-trace/extension-points"
import { requestTraceReveal } from "./reveal-store"
import { TraceCompanionPanel } from "./trace-panel"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS, MESSAGES } from "./i18n"
import { registerMessages } from "@vantaloom/plugin-sdk/shared/i18n"

export const inject = ["shell", "ui", "conversations"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.companion-trace"))
  ctx.ui.defineSeam(TRACE_PANEL_SEAM, TraceCompanionPanel)
  for (const entry of BUILTIN_TRACE_KINDS) ctx.ui.contribute<TraceKindEntry>(TRACE_KINDS, entry)
  ctx.shell.registerCompanionItem({
    id: "trace",
    label: t(NS, "title"),
    i18nNs: NS,
    order: 20,
    icon: ({ active }) => <CompanionTraceGlyph active={active} />,
    panel: () => <Seam id={TRACE_PANEL_SEAM} />,
  })
  ctx.on(TRACE_EVENTS.reveal, (conversationId, eventId) => {
    ctx.shell.openCompanion("trace")
    requestTraceReveal(conversationId, eventId)
  })
}
