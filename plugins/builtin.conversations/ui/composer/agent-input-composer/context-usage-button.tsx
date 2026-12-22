import * as React from "react"

import { Button } from "@vantaloom/ui/components/button"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@vantaloom/ui/components/popover"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { formatTokens } from "./helpers"
import { useComposerMenu } from "./menu-group"
import type {
  AgentInputComposerLabels,
  AgentInputContextSegment,
  AgentInputContextUsage,
  AgentInputQuota,
} from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// 16px 用量环的几何：半径 6 + 2px 描边刚好占满 viewBox，周长供 dasharray 算弧长。
const RING_RADIUS = 6
const RING_STROKE = 2
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS
/** 图例最多列几项（其余并进最后一行「其他」不值得：拆解本来就只有七八类）。 */
const LEGEND_LIMIT = 6

/**
 * 上下文占用条（#211）：一根横条代表整个上下文窗口，已用的那一截按「谁占着」
 * 分段上色（系统提示词 / 工具定义 / 对话历史 / 读入的文件……），剩下的是灰底。
 * 与「展开详情」最上面那根条同一个形状。没有拆解时只画一段总量。
 */
function ContextBar({
  used,
  total,
  segments,
}: {
  used: number
  total: number
  segments?: AgentInputContextSegment[]
}) {
  const widthOf = (tokens: number) =>
    total > 0 ? Math.max(0, Math.min(100, (tokens / total) * 100)) : 0
  const parts = (segments ?? []).filter((seg) => seg.tokens > 0)
  return (
    <div className="flex h-2 w-full overflow-hidden rounded-full bg-muted">
      {parts.length > 0 ? (
        parts.map((seg) => (
          <Hint key={seg.key} label={`${seg.label} · ${formatTokens(seg.tokens)}`} side="top">
            <div
              className="h-full transition-[width] duration-250 ease-smooth-out"
              style={{ width: `${widthOf(seg.tokens)}%`, backgroundColor: seg.color }}
            />
          </Hint>
        ))
      ) : (
        <div
          className="h-full rounded-full bg-foreground transition-[width] duration-250 ease-smooth-out"
          style={{ width: `${widthOf(used)}%` }}
        />
      )}
    </div>
  )
}

/** 一根订阅额度条：名称 · 重置时间 · 已用百分比（满了变红）。 */
function QuotaBar({ quota }: { quota: AgentInputQuota }) {
  const percent = Math.max(0, Math.min(100, Math.round(quota.percent)))
  return (
    <div className="grid gap-1">
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="shrink-0 font-medium text-foreground">{quota.label}</span>
        <span className="min-w-0 truncate text-right tabular-nums text-muted-foreground">
          {quota.detail ? `${quota.detail} · ` : ""}
          {percent}%
        </span>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
        <div
          className={cn(
            "h-full rounded-full transition-[width] duration-250 ease-smooth-out",
            percent >= 100 ? "bg-destructive" : percent >= 80 ? "bg-warning" : "bg-info"
          )}
          style={{ width: `${percent}%` }}
        />
      </div>
    </div>
  )
}

function AgentInputContextUsageButton({
  usage,
  labels,
}: {
  usage: AgentInputContextUsage
  labels: AgentInputComposerLabels
}) {
  const _t = useT(NS)
  const menu = useComposerMenu()
  const used = Math.max(0, usage.used)
  const total = Math.max(0, usage.total)
  const percent =
    total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0
  // F8: no window known (the agent has not reported one, the channel has none) — the usage alone, no made-up ratio.
  const windowKnown = total > 0
  const tokenSummary = windowKnown
    ? labels.contextTokenSummary.replace("{used}", formatTokens(used)).replace("{total}", formatTokens(total))
    : labels.contextUsedOnly.replace("{used}", formatTokens(used))
  const ratioText = windowKnown ? `${percent}%` : labels.contextWindowUnknown
  const legend = (usage.segments ?? [])
    .filter((seg) => seg.tokens > 0)
    .slice()
    .sort((a, b) => b.tokens - a.tokens)
    .slice(0, LEGEND_LIMIT)
  const quotas = usage.quotas ?? []

  const bar = (
    <div className="grid gap-1.5">
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="shrink-0 font-medium text-foreground">
          {usage.label ?? labels.contextUsage}
        </span>
        <span className="min-w-0 truncate text-right tabular-nums text-muted-foreground">
          {tokenSummary} · {ratioText}
        </span>
      </div>
      <ContextBar used={used} total={total} segments={usage.segments} />
    </div>
  )

  return (
    <Popover open={menu.open} onOpenChange={menu.onOpenChange}>
      <Hint label={windowKnown ? `${labels.contextUsage}: ${percent}% ${labels.contextUsed}` : `${labels.contextUsage}: ${labels.contextWindowUnknown}`} side="top" disabled={menu.open}>
        <PopoverTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className="text-muted-foreground"
            aria-label={windowKnown ? `${labels.contextUsage}: ${percent}% ${labels.contextUsed}` : `${labels.contextUsage}: ${labels.contextWindowUnknown}`}
          >
            {/* 用量环改 SVG 描边（C2）：conic-gradient 的扇形边缘没有抗锯齿、
                中心遮罩色在弹层/深色下对不上底色；stroke 天然平滑，颜色随用量
                分档（≥80% 琥珀、≥95% 红），「快满了」一眼可辨。 */}
            <svg
              aria-hidden="true"
              viewBox="0 0 16 16"
              className={cn(
                "size-4 -rotate-90",
                percent >= 95
                  ? "text-destructive"
                  : percent >= 80
                    ? "text-warning-ink"
                    : "text-foreground"
              )}
            >
              <circle
                cx="8"
                cy="8"
                r={RING_RADIUS}
                fill="none"
                stroke="var(--border)"
                strokeWidth={RING_STROKE}
              />
              <circle
                cx="8"
                cy="8"
                r={RING_RADIUS}
                fill="none"
                stroke="currentColor"
                strokeWidth={RING_STROKE}
                strokeDasharray={`${(RING_CIRCUMFERENCE * percent) / 100} ${RING_CIRCUMFERENCE}`}
              />
            </svg>
          </Button>
        </PopoverTrigger>
      </Hint>
      <PopoverContent
        side="top"
        align="center"
        sideOffset={8}
        className="w-64 gap-3 p-3"
      >
        {usage.onExpand ? (
          <Hint label={_t("usage.expandBreakdown")} side="top">
            <button
              type="button"
              onClick={usage.onExpand}
              className="-m-1 rounded-md p-1 text-left outline-none transition hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring"
              aria-label={_t("usage.expandBreakdown")}
            >
              {bar}
            </button>
          </Hint>
        ) : (
          bar
        )}

        {legend.length > 0 ? (
          <ul className="grid gap-1">
            {legend.map((seg) => (
              <li key={seg.key} className="flex items-center gap-1.5 text-xs">
                <span
                  aria-hidden
                  className="size-2 shrink-0 rounded-full"
                  style={{ backgroundColor: seg.color }}
                />
                <span className="min-w-0 flex-1 truncate text-muted-foreground">{seg.label}</span>
                <span className="shrink-0 tabular-nums">{formatTokens(seg.tokens)}</span>
              </li>
            ))}
          </ul>
        ) : null}

        {quotas.length > 0 ? (
          <div className="grid gap-2.5 border-t pt-2.5">
            {quotas.map((quota) => (
              <QuotaBar key={quota.key} quota={quota} />
            ))}
          </div>
        ) : null}

        {usage.onExpand ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="w-full text-xs"
            onClick={usage.onExpand}
          >
            {_t("usage.expandDetails")}</Button>
        ) : null}

        {usage.onCompressPrecise || usage.onCompressExtreme ? (
          <div className="flex w-full overflow-hidden rounded-md border">
            <Hint label={usage.compressPreciseDisabledReason || undefined} side="top">
              <span className="flex flex-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="flex-1 rounded-none border-r text-xs font-medium"
                  onClick={usage.onCompressPrecise}
                  disabled={
                    usage.compressing ||
                    !usage.onCompressPrecise ||
                    Boolean(usage.compressPreciseDisabledReason)
                  }
                >
                  {usage.compressing ? "…" : (labels.compressPrecise ?? _t("usage.exact"))}
                </Button>
              </span>
            </Hint>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="flex-1 rounded-none text-xs font-medium"
              onClick={usage.onCompressExtreme}
              disabled={usage.compressing || !usage.onCompressExtreme}
            >
              {usage.compressing ? "…" : (labels.compressExtreme ?? _t("effort.max"))}
            </Button>
          </div>
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="w-full"
            onClick={usage.onCompress}
            disabled={usage.compressing || !usage.onCompress}
          >
            {usage.compressing ? "…" : labels.compressContext}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  )
}

export { AgentInputContextUsageButton }
