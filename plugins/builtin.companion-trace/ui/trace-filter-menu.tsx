// 轨迹面板筛选菜单：状态 / 类型两栏勾选、「全部显示」「只看」与计数，双向同步搜索框语法。

import * as React from "react"
import {
  CircleCheckIcon,
  CircleXIcon,
  ListFilterIcon,
  LoaderCircleIcon,
} from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { HeaderIconButton } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { Menu, MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"

import { MESSAGES, NS } from "./i18n"
import {
  filterSelection,
  parseTraceFilter,
  type TraceStatus,
  withFieldSelection,
} from "./model"

export interface TypeOption {
  type: string
  label: string
  icon: React.ComponentType<{ className?: string }>
  count: number
}

export function computeTraceFilterFacets(
  groups: readonly { rows: readonly { entry: { type: string }; status: TraceStatus }[] }[],
  entries: readonly {
    hidden?: boolean
    type: string
    typeLabel: string
    icon: React.ComponentType<{ className?: string }>
    filterCore?: boolean
    filterOrder?: number
  }[]
) {
  const counts = new Map<string, number>()
  const statusCounts: Record<TraceStatus, number> = { running: 0, done: 0, failed: 0 }
  for (const group of groups) {
    for (const row of group.rows) {
      counts.set(row.entry.type, (counts.get(row.entry.type) ?? 0) + 1)
      statusCounts[row.status] += 1
    }
  }
  const types: TypeOption[] = []
  const seen = new Set<string>()
  const byMenuOrder = [...entries].sort((a, b) => (a.filterOrder ?? 10_000) - (b.filterOrder ?? 10_000))
  for (const entry of byMenuOrder) {
    if (entry.hidden || entry.type === "user" || seen.has(entry.type)) continue
    seen.add(entry.type)
    const count = counts.get(entry.type) ?? 0
    if (count > 0 || entry.filterCore) types.push({ type: entry.type, label: entry.typeLabel, icon: entry.icon, count })
  }
  return { types, statusCounts }
}

const STATUS_OPTIONS: { value: TraceStatus; label: string }[] = [
  { value: "running", label: MESSAGES.zh["status.running"] },
  { value: "done", label: MESSAGES.zh["status.done"] },
  { value: "failed", label: MESSAGES.zh["status.failed"] },
]

const STATUS_VALUES = STATUS_OPTIONS.map((option) => option.value)

const STATUS_ICONS: Record<TraceStatus, React.ComponentType<{ className?: string }>> = {
  running: LoaderCircleIcon,
  done: CircleCheckIcon,
  failed: CircleXIcon,
}

export function TraceFilterMenu({
  query,
  onQueryChange,
  types,
  statusCounts,
}: {
  query: string
  onQueryChange: (query: string) => void
  types: TypeOption[]
  statusCounts: Record<TraceStatus, number>
}) {
  const _t = useT(NS)
  const tl = useTranslateLabel()
  const filter = parseTraceFilter(query)
  const typeValues = types.map((option) => option.type)
  const statusSel = filterSelection(filter, "status", STATUS_VALUES)
  const typeSel = filterSelection(filter, "type", typeValues)
  const active = statusSel.size < STATUS_VALUES.length || typeSel.size < typeValues.length
  const onlyRef = React.useRef<string | null>(null)

  const toggle = (field: "type" | "status", value: string, selected: Set<string>, all: string[]) => {
    const next = new Set(selected)
    if (next.has(value)) next.delete(value)
    else next.add(value)
    onQueryChange(withFieldSelection(query, field, next, all))
  }

  return (
    <DropdownMenu onOpenChange={() => (onlyRef.current = null)}>
      <DropdownMenuTrigger asChild>
        <HeaderIconButton label={_t("filter.title")} pressed={active} className={cn(active && "bg-muted text-foreground")}>
          <ListFilterIcon />
        </HeaderIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        <Menu.SectionLabel
          action={{
            label: _t("filter.showAll"),
            disabled: statusSel.size === STATUS_VALUES.length,
            onClick: () => onQueryChange(withFieldSelection(query, "status", new Set(STATUS_VALUES), STATUS_VALUES)),
          }}
        >
          {_t("inspect.status")}
        </Menu.SectionLabel>
        {STATUS_OPTIONS.map((option) => (
          <Menu.CheckItem
            key={option.value}
            icon={STATUS_ICONS[option.value]}
            label={tl(option.label)}
            count={statusCounts[option.value]}
            checked={statusSel.has(option.value)}
            onCheckedChange={() => toggle("status", option.value, statusSel, STATUS_VALUES)}
          />
        ))}
        <DropdownMenuSeparator />
        <Menu.SectionLabel
          action={{
            label: _t("filter.showAll"),
            disabled: typeSel.size === typeValues.length,
            onClick: () => onQueryChange(withFieldSelection(query, "type", new Set(typeValues), typeValues)),
          }}
        >
          {_t("filter.type")}
        </Menu.SectionLabel>
        {types.map((option) => (
          <Menu.CheckItem
            key={option.type}
            className="group/only"
            icon={option.icon}
            label={tl(option.label)}
            count={option.count}
            checked={typeSel.has(option.type)}
            extra={
              <span
                onPointerDown={() => (onlyRef.current = option.type)}
                className="text-label text-info-ink opacity-0 hover:underline group-hover/only:opacity-100 group-data-[highlighted]/only:opacity-100"
              >
                {_t("filter.only")}
              </span>
            }
            onCheckedChange={() => {
              if (onlyRef.current === option.type) {
                onlyRef.current = null
                onQueryChange(withFieldSelection(query, "type", new Set([option.type]), typeValues))
              } else {
                toggle("type", option.type, typeSel, typeValues)
              }
            }}
          />
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
