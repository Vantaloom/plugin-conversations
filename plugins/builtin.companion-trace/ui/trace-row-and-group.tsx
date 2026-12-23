// 轨迹面板单行与按轮分组组件（开头吸顶 + 调用列表缩进竖线 + 按块渲染 + 右键菜单）。

import * as React from "react"
import {
  CopyIcon,
  FileJsonIcon,
  GlassesIcon,
  LoaderCircleIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { reasonWithFactors } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { approvalLine } from "./approval-line"
import { NS } from "./i18n"
import { inspectionText } from "./inspect-view"
import {
  fullTime,
  relativeTime,
  type TraceGroup,
  type TraceRow,
} from "./model"

/** 轨迹一行的高度（按块渲染时没挂上的块按它留位）；命令下面的「审批」另占一行小字。 */
export const TRACE_ROW_PX = 26
const APPROVAL_LINE_PX = 18

export const traceRowHeight = (row: TraceRow) => TRACE_ROW_PX + (row.approval ? APPROVAL_LINE_PX : 0)

/** 命令下面的「审批」：一行小字，放不下时悬停看全文，详情区也有全文。 */
function ApprovalRow({ row }: { row: TraceRow }) {
  const _t = useT(NS)
  const { text, rejected } = approvalLine(row.event, _t, reasonWithFactors, row.awaitingApproval)
  return (
    <Hint label={text} side="left">
      <div
        className={cn(
          "h-[18px] min-w-0 truncate pl-[22px] text-caption",
          rejected ? "text-destructive" : "text-muted-foreground"
        )}
      >
        {text}
      </div>
    </Hint>
  )
}

export const TraceRowView = React.memo(function TraceRowView({
  row,
  head,
  indented,
  selected,
  now,
  onSelect,
  onInspect,
}: {
  row: TraceRow
  /** 一轮的开头：吸顶。 */
  head: boolean
  /** 这一轮的调用：缩进一档。 */
  indented: boolean
  selected: boolean
  now: number
  onSelect: (id: string) => void
  onInspect: (id: string) => void
}) {
  const _t = useT(NS)
  const { entry, event, status } = row
  // 等批准的还没开始跑：不转圈。
  const running = status === "running" && !row.awaitingApproval
  const Icon = running ? LoaderCircleIcon : entry.icon
  const time = event.createdAt
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          role="option"
          aria-selected={selected}
          data-trace-id={row.id}
          onClick={() => onSelect(row.id)}
          className={cn(
            "relative cursor-default select-none pr-3",
            indented ? "scroll-mt-[26px] pl-9" : "pl-3",
            head
              ? cn("sticky top-0 z-10", selected ? "bg-muted" : "bg-background hover:bg-muted")
              : selected
                ? "bg-foreground/[0.07]"
                : "hover:bg-foreground/[0.04]"
          )}
        >
          {selected ? (
            <span aria-hidden className="absolute inset-y-[4px] left-0.5 w-[3px] rounded-full bg-info" />
          ) : null}
          <div className="flex h-[26px] items-center gap-2">
            <Icon
              className={cn(
                "size-3.5 shrink-0",
                running
                  ? "animate-spin text-info-ink"
                  : status === "failed"
                    ? "text-destructive"
                    : head
                      ? "text-foreground/70"
                      : "text-muted-foreground"
              )}
            />
            <span
              className={cn(
                "min-w-0 flex-1 truncate",
                entry.mono ? "font-mono text-label" : "text-body",
                status === "failed" ? "text-destructive" : head ? "text-foreground" : "text-foreground/80"
              )}
            >
              {row.text}
            </span>
            {time ? (
              <Hint label={fullTime(time)} side="left">
                <span className="shrink-0 text-caption text-muted-foreground/70 tabular-nums">
                  {relativeTime(time, now)}
                </span>
              </Hint>
            ) : null}
          </div>
          {row.approval ? <ApprovalRow row={row} /> : null}
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent className="min-w-44">
        <ContextMenuItem onSelect={() => onSelect(row.id)}>
          <Icon />
          {_t("action.viewDetails")}
        </ContextMenuItem>
        <ContextMenuItem onSelect={() => onInspect(row.id)}>
          <GlassesIcon />
          {_t("mode.inspect")}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem
          onSelect={() => {
            void copyTextToClipboard(row.text).then((ok) => {
              if (ok) toast.success(_t("copy.summaryCopied"))
              else toast.error(_t("copy.failed"))
            })
          }}
        >
          <CopyIcon />
          {_t("copy.summary")}
        </ContextMenuItem>
        <ContextMenuItem
          onSelect={() => {
            void copyTextToClipboard(inspectionText(row.event)).then((ok) => {
              if (ok) toast.success(_t("copy.jsonCopied"))
              else toast.error(_t("copy.failed"))
            })
          }}
        >
          <FileJsonIcon />
          {_t("copy.json")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
})

export function TraceGroupView({
  group,
  selectedId,
  now,
  onSelect,
  onInspect,
}: {
  group: TraceGroup
  selectedId: string | undefined
  now: number
  onSelect: (id: string) => void
  onInspect: (id: string) => void
}) {
  return (
    <div className="relative">
      {group.head ? (
        <TraceRowView
          row={group.head}
          head
          indented={false}
          selected={group.head.id === selectedId}
          now={now}
          onSelect={onSelect}
          onInspect={onInspect}
        />
      ) : null}
      {group.rows.length > 0 ? (
        <div className="relative">
          {group.head ? (
            <span aria-hidden className="pointer-events-none absolute top-0 bottom-1 left-[18px] w-px bg-border" />
          ) : null}
          <ChunkedRows
            items={group.rows}
            itemEstimate={traceRowHeight}
            render={(row) => (
              <TraceRowView
                key={row.id}
                row={row}
                head={false}
                indented={Boolean(group.head)}
                selected={row.id === selectedId}
                now={now}
                onSelect={onSelect}
                onInspect={onInspect}
              />
            )}
          />
        </div>
      ) : null}
    </div>
  )
}
