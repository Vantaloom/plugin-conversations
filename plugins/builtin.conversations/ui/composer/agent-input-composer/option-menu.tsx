import { CheckIcon } from "lucide-react"
import * as React from "react"

import { Button } from "@vantaloom/ui/components/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { optionPrefixText, optionText } from "./helpers"
import { useComposerMenu } from "./menu-group"
import type { AgentInputOption } from "./types"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

/**
 * Composer 下拉菜单，仿 Claude Desktop：顶部灰色小节标题 + 扁行（28px）高密度
 * 列表；右列是「✓ + 序号 / 状态灰字」。
 */
function AgentInputOptionMenu({
  label,
  options,
  value,
  trigger,
  triggerHint,
  triggerClassName,
  triggerDataSlot,
  onSelect,
  showIndexShortcut = false,
  effortOptions,
  selectedEffort,
  onEffortSelect,
  footer,
  onOptionContextMenu,
}: {
  label: React.ReactNode
  options: AgentInputOption[]
  value?: string
  trigger: React.ReactNode
  /** 触发按钮的提示气泡（模型菜单：放不下的「渠道 · 模型」全名）；菜单开着时不弹。 */
  triggerHint?: React.ReactNode
  triggerClassName?: string
  /** Optional `data-slot` stamped on the trigger button (tour/test anchors). */
  triggerDataSlot?: string
  onSelect: (option: AgentInputOption) => void
  /**
   * 「第二动作」：右键一个选项时触发（模型菜单用它设/取消视觉
   * 模型）。菜单**不**关闭——这是个可反复切换的标记，每切一次就得重新点开菜单
   * 会很难用。传了才有这个手势。
   */
  onOptionContextMenu?: (option: AgentInputOption) => void
  /** 右列显示 1/2/3… 序号占位（Claude Desktop 的数字快捷键样式）。 */
  showIndexShortcut?: boolean
  /** When provided (conversation dialog only) the menu grows a "思考强度" submenu. */
  effortOptions?: AgentInputOption[]
  selectedEffort?: string
  onEffortSelect?: (option: AgentInputOption) => void
  /** Extra menu items rendered at the very bottom, after a separator (e.g. the
   *  model menu's 「更改可使用模型」 entry). */
  footer?: React.ReactNode
}) {
  const _t = useT(NS)
  const currentEffort =
    effortOptions?.find((o) => o.id === (selectedEffort ?? "")) ??
    effortOptions?.[0]
  const menu = useComposerMenu()
  // 没有 ComposerMenuProvider 时自己记着开合（触发按钮的提示气泡要在菜单开着时让开）。
  const [localOpen, setLocalOpen] = React.useState(false)
  const open = menu.open ?? localOpen
  const onOpenChange = menu.onOpenChange ?? setLocalOpen

  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <Hint label={triggerHint} side="top" disabled={open}>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-slot={triggerDataSlot}
            className={cn(
              "h-6 max-w-40 gap-1 rounded-md px-1.5 text-xs font-medium",
              triggerClassName
            )}
          >
            {trigger}
          </Button>
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent
        align="start"
        aria-label={typeof label === "string" ? label : undefined}
        // 严格对齐 Claude Desktop 比例：白底 + 1px 边框 + 柔和下投影，10px 圆角，
        // 4px 内衬；条目 26px 高 / 13px 字。
        className="min-w-[13.5rem] rounded-2xl border border-border bg-popover p-1 shadow-float"
        style={{ backgroundImage: "none", backdropFilter: "none" }}
        // 条目右侧标着 1 / 2 / 3…：菜单开着时按对应数字直接选中（#195——以前只有提示没有处理）。
        // preventDefault 让 Radix 跳过它自己的字母查找。
        onKeyDown={(event) => {
          if (!showIndexShortcut || event.ctrlKey || event.metaKey || event.altKey) return
          const digit = Number(event.key)
          if (!Number.isInteger(digit) || digit < 1 || digit > Math.min(9, options.length)) return
          const option = options[digit - 1]
          if (!option || option.disabled) return
          event.preventDefault()
          onSelect(option)
          onOpenChange(false)
        }}
      >
        {label ? (
          <div className="px-2.5 pb-0.5 pt-1 text-label text-muted-foreground/70">
            {label}
          </div>
        ) : null}
        {options.map((option, index) => (
          <DropdownMenuItem
            key={option.id}
            disabled={option.disabled}
            className={cn(
              "h-[26px] min-h-0 gap-2 rounded-md px-2.5 py-0 text-body font-normal",
              option.tone === "warning" &&
                "text-warning-ink focus:text-warning-ink/80",
              option.tone === "danger" &&
                "font-medium text-destructive focus:text-destructive/80"
            )}
            onContextMenu={(event) => {
              if (!onOptionContextMenu) return
              // 右键不选中、也不关菜单：这是个可反复切换的标记。
              event.preventDefault()
              onOptionContextMenu(option)
            }}
            onSelect={() => onSelect(option)}
          >
            {option.icon ? (
              <span className="flex shrink-0 items-center">{option.icon}</span>
            ) : null}
            <span className="min-w-0 flex-1 truncate">
              {option.prefix ? (
                <span className="text-muted-foreground">{optionPrefixText(option.prefix)}</span>
              ) : null}
              {option.label}
            </span>
            {option.badge ? (
              <span className="flex shrink-0 items-center">{option.badge}</span>
            ) : null}
            {option.disabled ? (
              <span className="ml-auto shrink-0 text-label text-muted-foreground/70">
                {_t("model.unavailable")}</span>
            ) : (
              <span className="ml-auto flex shrink-0 items-center gap-1.5">
                <CheckIcon
                  className={cn(
                    "size-3.5 stroke-[2] text-foreground",
                    value === option.id ? "opacity-100" : "opacity-0"
                  )}
                />
                {showIndexShortcut && index < 9 ? (
                  <span className="w-3 text-right text-label tabular-nums text-muted-foreground/80">
                    {index + 1}
                  </span>
                ) : null}
              </span>
            )}
          </DropdownMenuItem>
        ))}
        {effortOptions && effortOptions.length > 0 && onEffortSelect && (
          <DropdownMenuSub>
            <DropdownMenuSubTrigger className="h-[26px] min-h-0 gap-2 rounded-md px-2.5 py-0 text-body font-normal">
              <span className="min-w-0 flex-1 truncate">{_t("effort.title")}</span>
              <span className="ml-auto truncate text-label text-muted-foreground/70">
                {optionText(currentEffort)}
              </span>
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent
              className="min-w-32 rounded-2xl border border-border bg-popover p-1 shadow-float"
              style={{ backgroundImage: "none", backdropFilter: "none" }}
            >
              {effortOptions.map((option) => (
                <DropdownMenuItem
                  key={option.id}
                  disabled={option.disabled}
                  className="h-[26px] min-h-0 gap-2 rounded-md px-2.5 py-0 text-body font-normal"
                  onSelect={() => onEffortSelect(option)}
                >
                  <span className="min-w-0 flex-1 truncate">
                    {option.label}
                  </span>
                  <CheckIcon
                    className={cn(
                      "ml-auto size-3.5 stroke-[2] text-foreground",
                      (selectedEffort ?? "") === option.id
                        ? "opacity-100"
                        : "opacity-0"
                    )}
                  />
                </DropdownMenuItem>
              ))}
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        )}
        {footer ? (
          <>
            <DropdownMenuSeparator className="my-1" />
            {footer}
          </>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export { AgentInputOptionMenu }
