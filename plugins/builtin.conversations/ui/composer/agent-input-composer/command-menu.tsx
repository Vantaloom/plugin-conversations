import { FileIcon, MessageSquareIcon, SquareSlashIcon } from "lucide-react"
import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import type { PromptCommandItem } from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

// 输入框上方的 斜杠/@ 命令菜单：纯展示 + 点击。渲染为贴着输入框（surface）
// 顶边的独立覆盖层（absolute bottom-full，不进流）——盖在子代理栏/待发送
// 队列等叠层之上而非与之堆叠。壳/行/分组小标题严格套 option-menu 规格
// （同款菜单壳 rounded-2xl p-1 + 菜单阴影、26px 行高、12px 分组小标）。

function defaultItemIcon(kind: PromptCommandItem["kind"]): React.ReactNode {
  switch (kind) {
    case "slash":
      return <SquareSlashIcon />
    case "file":
      return <FileIcon />
    case "chat":
      return <MessageSquareIcon />
  }
}

function AgentInputCommandMenu({
  open,
  items,
  activeIndex,
  onPick,
  loading = false,
}: {
  open: boolean
  items: PromptCommandItem[]
  activeIndex: number
  onPick: (item: PromptCommandItem) => void
  loading?: boolean
}) {
  const _t = useT(NS)
  const listRef = React.useRef<HTMLDivElement | null>(null)

  // 键盘移动选中项时保持其可见（列表内部滚动 max-h-64）。
  React.useEffect(() => {
    if (!open) return
    const active = listRef.current?.querySelector('[data-active="true"]')
    active?.scrollIntoView({ block: "nearest" })
  }, [open, activeIndex, items])

  if (!open) return null

  // 按 item.group 分组（保持出现顺序；相邻同组合并，无组名的不出小标题）。
  const groups: { heading?: string; entries: { item: PromptCommandItem; index: number }[] }[] = []
  items.forEach((item, index) => {
    const last = groups[groups.length - 1]
    if (last && last.heading === item.group) {
      last.entries.push({ item, index })
    } else {
      groups.push({ heading: item.group, entries: [{ item, index }] })
    }
  })

  return (
    <div
      data-slot="agent-input-composer-command-menu"
      className="absolute bottom-full left-0 z-30 mb-1 w-3/4 min-w-64 max-w-full rounded-2xl border border-border bg-popover p-1 shadow-float animate-in fade-in-0 slide-in-from-bottom-1 duration-150 ease-smooth-out"
    >
      <div ref={listRef} className="max-h-64 overflow-y-auto">
        {items.length === 0 ? (
          <div className="flex h-[26px] min-h-0 items-center rounded-md px-2.5 text-body font-normal text-muted-foreground">
            {loading ? _t("search.searching") : _t("search.noMatch")}
          </div>
        ) : (
          groups.map((group, groupIndex) => (
            <React.Fragment key={`${group.heading ?? ""}-${groupIndex}`}>
              {group.heading ? (
                <div className="px-2.5 pb-0.5 pt-1 text-label text-muted-foreground/70">
                  {group.heading}
                </div>
              ) : null}
              {group.entries.map(({ item, index }) => (
                <button
                  key={item.id}
                  type="button"
                  data-active={index === activeIndex ? "true" : undefined}
                  className={cn(
                    // 26px 菜单行标准。
                    "flex h-[26px] min-h-0 w-full items-center gap-2 rounded-md px-2.5 text-body font-normal text-foreground transition-colors hover:bg-accent",
                    index === activeIndex && "bg-accent"
                  )}
                  // mousedown 不抢编辑器焦点（选区保持，补全才能按触发区段替换）。
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => onPick(item)}
                >
                  <span className="grid size-3.5 shrink-0 place-items-center text-muted-foreground [&_svg]:size-3.5">
                    {item.icon ?? defaultItemIcon(item.kind)}
                  </span>
                  <span className="shrink-0 truncate">{item.display}</span>
                  {item.description ? (
                    <span className="min-w-0 flex-1 truncate text-left text-muted-foreground/70">
                      {item.description}
                    </span>
                  ) : null}
                  {item.headOnly || item.namespace ? (
                    <span className="ml-auto shrink-0 text-label text-muted-foreground/70">
                      {item.headHint ?? (item.namespace ? _t("command.selectAfterSpace") : _t("command.sendAlone"))}
                    </span>
                  ) : null}
                </button>
              ))}
            </React.Fragment>
          ))
        )}
      </div>
    </div>
  )
}

export { AgentInputCommandMenu }
