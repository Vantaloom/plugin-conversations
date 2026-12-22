import * as React from "react"
import { CircleHelpIcon } from "lucide-react"

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@vantaloom/ui/components/popover"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { optionText } from "./helpers"
import { useComposerMenu } from "./menu-group"
import { PendingMark } from "./pending-mark"
import type { AgentInputOption } from "./types"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

const THUMB = 16 // px, matches size-4

// 切换文字动画：文字变化时（key 变）重挂载重放淡入上移。
function SwapText({
  text,
  className,
}: {
  text: string
  className?: string
}) {
  return (
    <span
      key={text}
      className={cn(
        "inline-block animate-[vtl-text-swap_180ms_ease-out]",
        className
      )}
    >
      {text}
    </span>
  )
}

/**
 * 思考强度（effort）控件，仿 Claude Desktop：固定宽度的居中胶囊触发器（不随字数
 * 伸缩），弹出卡片里是「更快 ←→ 更强」的方形分档轨 + 方形滑块。滑块跟手拖动，
 * 松手时才吸附到最近的档位。
 *
 * `fastMode` 在场时（GPT 线模型），标题行右侧的问号换成「Fast」切换钮 —— 按下
 * 即快速模式。两者位置相同、二选一：非 GPT 模型仍是问号提示。
 */
function AgentInputEffortControl({
  options,
  value,
  pending,
  onSelect,
  align = "end",
  fastMode,
}: {
  options: AgentInputOption[]
  value?: string
  /** 会话在跑时改的、下一轮才生效（「预选」样子）。 */
  pending?: boolean
  onSelect: (option: AgentInputOption) => void
  align?: "start" | "end"
  /** 快速模式开关；不传 = 该模型不支持，标题行保留问号提示。 */
  fastMode?: { enabled: boolean; onChange: (next: boolean) => void }
}) {
  const _t = useT(NS)
  const selectedIndex = options.findIndex((option) => option.id === (value ?? ""))
  const index = selectedIndex >= 0 ? selectedIndex : 0
  const current = options[index] ?? options[0]
  const menu = useComposerMenu()

  return (
    <Popover open={menu.open} onOpenChange={menu.onOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={_t("effort.title")}
          // 最小宽度对齐两字中文（w-10），英文档位（Default / Medium）按内容自适应不截断。
          className="flex h-6 min-w-10 items-center justify-center rounded-md bg-muted px-1.5 text-body whitespace-nowrap text-foreground/80 outline-none transition-colors hover:bg-muted/70 focus-visible:ring-2 focus-visible:ring-ring/50 data-[state=open]:bg-muted/70"
        >
          <PendingMark pending={pending} hintKey="pending.effortHint">
            <SwapText text={optionText(current) ?? ""} />
          </PendingMark>
        </button>
      </PopoverTrigger>
      <PopoverContent
        align={align}
        sideOffset={8}
        className="w-60 rounded-xl border-border/60 p-3.5 shadow-float"
      >
        <div className="flex items-center justify-between">
          <div className="text-sm text-foreground">
            {_t("effort.title")}{" "}
            <SwapText
              text={optionText(current) ?? ""}
              className="font-semibold"
            />
          </div>
          {fastMode ? (
            <Hint
              label={
                fastMode.enabled
                  ? _t("effort.fastOn")
                  : _t("effort.fastOff")
              }
              side="top"
            >
              <button
                type="button"
                aria-pressed={fastMode.enabled}
                onClick={() => fastMode.onChange(!fastMode.enabled)}
                className={cn(
                  "flex h-5 items-center rounded-md px-1.5 text-caption font-medium transition-colors",
                  fastMode.enabled
                    ? "bg-foreground text-background"
                    : "bg-muted text-muted-foreground/70 hover:bg-muted/70 hover:text-foreground/80"
                )}
              >
                Fast
              </button>
            </Hint>
          ) : (
            <Hint label={_t("effort.desc")} side="top">
              <span className="flex size-5 cursor-help items-center justify-center rounded-md text-muted-foreground/60 transition-colors hover:bg-muted hover:text-foreground/80">
                <CircleHelpIcon className="size-3.5 stroke-[1.75]" />
              </span>
            </Hint>
          )}
        </div>

        <div className="mt-2.5 flex items-center justify-between text-xs text-muted-foreground">
          <span>{_t("effort.faster")}</span>
          <span>{_t("effort.stronger")}</span>
        </div>

        <EffortBarSlider index={index} options={options} onCommit={onSelect} />
      </PopoverContent>
    </Popover>
  )
}

// 方形分档滑杆：拖动时滑块跟手连续移动，松手时吸附到最近档位并提交。
function EffortBarSlider({
  index,
  options,
  onCommit,
}: {
  index: number
  options: AgentInputOption[]
  onCommit: (option: AgentInputOption) => void
}) {
  const _t = useT(NS)
  const maxIndex = Math.max(1, options.length - 1)
  const trackRef = React.useRef<HTMLDivElement>(null)
  const draggingRef = React.useRef(false)
  // 拖动中的连续位置（0..1）；null = 未拖动，取已提交档位。
  const [drag, setDrag] = React.useState<number | null>(null)
  // 拖动中关掉过渡（跟手），松手/键盘时开启过渡，让滑块丝滑滑到吸附点。
  const [dragging, setDragging] = React.useState(false)

  // 提交后等 index 追上，再清掉拖动值（避免松手瞬间闪回旧位置）。
  React.useEffect(() => {
    if (!draggingRef.current) setDrag(null)
  }, [index])

  const committedFrac = index / maxIndex
  const frac = drag ?? committedFrac
  const nearestIndex = Math.round(frac * maxIndex)

  const fracFromClientX = React.useCallback((clientX: number) => {
    const el = trackRef.current
    if (!el) return 0
    const rect = el.getBoundingClientRect()
    const usable = rect.width - THUMB
    const x = clientX - rect.left - THUMB / 2
    return usable > 0 ? Math.min(1, Math.max(0, x / usable)) : 0
  }, [])

  const handleDown = (event: React.PointerEvent) => {
    event.currentTarget.setPointerCapture(event.pointerId)
    draggingRef.current = true
    setDragging(true)
    setDrag(fracFromClientX(event.clientX))
  }
  const handleMove = (event: React.PointerEvent) => {
    if (!draggingRef.current) return
    setDrag(fracFromClientX(event.clientX))
  }
  const handleUp = (event: React.PointerEvent) => {
    if (!draggingRef.current) return
    draggingRef.current = false
    setDragging(false) // 开启过渡，让滑块从松手处滑到吸附点
    const snapped = Math.round(fracFromClientX(event.clientX) * maxIndex)
    setDrag(snapped / maxIndex) // 停在吸附点，effect 在 index 追上后清掉
    const option = options[snapped]
    if (option && !option.disabled) onCommit(option)
  }
  const handleKey = (event: React.KeyboardEvent) => {
    let next = index
    if (event.key === "ArrowLeft" || event.key === "ArrowDown")
      next = Math.max(0, index - 1)
    else if (event.key === "ArrowRight" || event.key === "ArrowUp")
      next = Math.min(maxIndex, index + 1)
    else if (event.key === "Home") next = 0
    else if (event.key === "End") next = maxIndex
    else return
    event.preventDefault()
    const option = options[next]
    if (option && !option.disabled) onCommit(option)
  }

  return (
    <div className="relative mt-1.5 h-6 w-full touch-none select-none">
      {/* 方形轨道（点击/拖动均可） */}
      <div
        ref={trackRef}
        onPointerDown={handleDown}
        onPointerMove={handleMove}
        onPointerUp={handleUp}
        className="absolute inset-x-0 top-1/2 h-5 -translate-y-1/2 cursor-pointer overflow-hidden rounded-sm bg-muted"
      >
        {/* 从最左到滑块的深色填充（遮罩感），指示滑块滑向的方向。 */}
        <div
          aria-hidden
          style={{ width: `calc(${frac} * (100% - ${THUMB}px) + ${THUMB / 2}px)` }}
          className={cn(
            "pointer-events-none absolute inset-y-0 left-0 bg-foreground/20",
            !dragging && "transition-[width] duration-250 ease-smooth-out"
          )}
        />
        {/* 分档刻度点：始终渲染，靠滑块盖住经过的点（不提前隐藏）。 */}
        <div className="pointer-events-none absolute inset-0 flex items-center justify-between px-[9px]">
          {options.map((option) => (
            <span
              key={option.id}
              className="size-1 rounded-[1px] bg-foreground/30"
            />
          ))}
        </div>
      </div>
      {/* 方形滑块 */}
      <div
        role="slider"
        tabIndex={0}
        aria-label={_t("effort.levelsAria")}
        aria-valuemin={0}
        aria-valuemax={maxIndex}
        aria-valuenow={nearestIndex}
        onPointerDown={handleDown}
        onPointerMove={handleMove}
        onPointerUp={handleUp}
        onKeyDown={handleKey}
        style={{ left: `calc(${frac} * (100% - ${THUMB}px) + ${THUMB / 2}px)` }}
        className={cn(
          "absolute top-1/2 z-10 size-4 -translate-x-1/2 -translate-y-1/2 cursor-grab rounded-sm bg-white shadow-[0_1px_4px_rgba(0,0,0,0.28)] outline-none focus-visible:ring-2 focus-visible:ring-ring/50 active:cursor-grabbing dark:bg-foreground",
          !dragging && "transition-[left] duration-250 ease-smooth-out"
        )}
      />
    </div>
  )
}

export { AgentInputEffortControl }
