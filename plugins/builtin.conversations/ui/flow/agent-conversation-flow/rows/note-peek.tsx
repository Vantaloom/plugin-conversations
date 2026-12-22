import * as React from "react"
import { createPortal } from "react-dom"
import { ChevronDownIcon } from "lucide-react"

import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"
import { useExitTransitionWithEnd } from "@vantaloom/ui/hooks/use-exit-transition"
import { cn } from "@vantaloom/ui/lib/utils"

// ── 一行缩略 + 展开全文（#150：信件 / 收件卡）──────────────────────────────
//
// 用户原话：「默认只显示一行缩略信息，能知道是谁发了什么类别的消息，桌面端要鼠标
// 划上去，会上下展开，并且内部可滚动，来查看全消息，类似时间线现在鼠标划上去显示的
// 菜单。」
//
// - 鼠标：划上去 120ms 后浮出一张卡，**以这一行为中线向上下两个方向
//   展开**（clip-path 从这一行的那条窄带开到整张卡），盖在流上、不推布局；卡里可滚。
//   离开 160ms 后收起——从行移到卡上的路上不闪断（同时间线悬停选择器）。
// - 点击 / 键盘：原地展开（推开布局），展开区封顶高度、内部滑动。展开态归
//   容器保管（useRowOpen），虚拟列表滚出去再回来不丢。
// - 浮卡挂在 body 上（流的滚动容器会裁掉 absolute 子元素）；流一滚就收——位置是按
//   打开那一刻的行算的，跟着滚只会错位。

const OPEN_DELAY_MS = 120
const CLOSE_DELAY_MS = 160
const CARD_MAX_WIDTH = 620
const CARD_MIN_WIDTH = 360
const VIEWPORT_GAP = 8

type PeekPlacement = {
  /** 每次打开一个新号：浮卡按它重挂，挂上那一刻量高（退场途中再划上来也一样）。 */
  serial: number
  /** 打开那一刻这一行的顶边（量到卡高之前先摆在这里、不可见）。 */
  anchorTop: number
  left: number
  width: number
  maxHeight: number
  /** 还没量到卡高时为 undefined：先按行顶摆、不可见，量完再居中。 */
  top?: number
  /** 卡顶 / 卡底到这一行的距离（展开动画的起点窄带）。 */
  fromTop: number
  fromBottom: number
}

export function NotePeekRow({
  rowId,
  kind,
  line,
  children,
  label,
}: {
  /** 事件 id（展开态在容器行表里的键）。 */
  rowId: string
  /** 挂在 article 上的 data-kind。 */
  kind: string
  /** 一行缩略的内容（头像、类别、发件人、摘要）。 */
  line: React.ReactNode
  /** 展开后的全文。 */
  children: React.ReactNode
  /** 读屏用的说明（「来自 X 的信」）。 */
  label: string
}) {
  const [inlineOpen, setInlineOpen] = useRowOpen(`${rowId}:peek`)
  const lineRef = React.useRef<HTMLButtonElement>(null)
  const cardRef = React.useRef<HTMLDivElement>(null)
  const serialRef = React.useRef(0)
  const openTimer = React.useRef<number | null>(null)
  const closeTimer = React.useRef<number | null>(null)
  const [peek, setPeek] = React.useState<PeekPlacement | null>(null)
  const { phase, finish } = useExitTransitionWithEnd(peek !== null, 150)
  // 退场那 150ms 渲染的是收起前最后一帧（storing-previous-render，同时间线）。
  const [held, setHeld] = React.useState(peek)
  if (peek && held !== peek) setHeld(peek)
  const shown = peek ?? held

  const clearTimers = React.useCallback(() => {
    if (openTimer.current !== null) window.clearTimeout(openTimer.current)
    if (closeTimer.current !== null) window.clearTimeout(closeTimer.current)
    openTimer.current = null
    closeTimer.current = null
  }, [])
  React.useEffect(() => clearTimers, [clearTimers])

  const placeAtLine = React.useCallback((): PeekPlacement | null => {
    const lineEl = lineRef.current
    if (!lineEl) return null
    const rect = lineEl.getBoundingClientRect()
    const viewportW = window.innerWidth
    const viewportH = window.innerHeight
    const width = Math.min(
      CARD_MAX_WIDTH,
      viewportW - VIEWPORT_GAP * 2,
      Math.max(CARD_MIN_WIDTH, rect.width + 24)
    )
    const left = Math.max(
      VIEWPORT_GAP,
      Math.min(rect.left - 4, viewportW - VIEWPORT_GAP - width)
    )
    serialRef.current += 1
    return {
      serial: serialRef.current,
      anchorTop: rect.top,
      left,
      width,
      maxHeight: Math.min(480, Math.round(viewportH * 0.6)),
      fromTop: 0,
      fromBottom: 0,
    }
  }, [])

  const scheduleOpen = React.useCallback(() => {
    if (closeTimer.current !== null) {
      window.clearTimeout(closeTimer.current)
      closeTimer.current = null
    }
    if (peek || openTimer.current !== null) return
    openTimer.current = window.setTimeout(() => {
      openTimer.current = null
      setPeek(placeAtLine())
    }, OPEN_DELAY_MS)
  }, [peek, placeAtLine])

  const scheduleClose = React.useCallback(() => {
    if (openTimer.current !== null) {
      window.clearTimeout(openTimer.current)
      openTimer.current = null
    }
    if (closeTimer.current !== null) return
    closeTimer.current = window.setTimeout(() => {
      closeTimer.current = null
      setPeek(null)
    }, CLOSE_DELAY_MS)
  }, [])

  const cancelClose = React.useCallback(() => {
    if (closeTimer.current !== null) {
      window.clearTimeout(closeTimer.current)
      closeTimer.current = null
    }
  }, [])

  // 浮卡挂上那一刻（commit 阶段，绘制之前）：量卡高、以这一行为中线摆放（到视口
  // 边缘夹住），并算出展开动画的起点窄带。用户看不到「先摆在行顶」那一帧。
  const measureCard = React.useCallback((element: HTMLDivElement | null) => {
    cardRef.current = element
    if (!element) return
    const lineEl = lineRef.current
    if (!lineEl) return
    const lineRect = lineEl.getBoundingClientRect()
    const height = element.getBoundingClientRect().height
    setPeek((current) => {
      if (!current || current.top !== undefined) return current
      const center = lineRect.top + lineRect.height / 2
      const top = Math.max(
        VIEWPORT_GAP,
        Math.min(center - height / 2, window.innerHeight - VIEWPORT_GAP - height)
      )
      return {
        ...current,
        top,
        fromTop: Math.max(0, Math.round(lineRect.top - top)),
        fromBottom: Math.max(0, Math.round(top + height - lineRect.bottom)),
      }
    })
  }, [])

  // 开着的时候：流一滚 / 窗口一变 / Esc 就收（卡里自己的滚动不算）。
  React.useEffect(() => {
    if (!peek) return
    const close = () => {
      clearTimers()
      setPeek(null)
    }
    const onScroll = (event: Event) => {
      const target = event.target
      if (target instanceof Node && cardRef.current?.contains(target)) return
      close()
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") close()
    }
    window.addEventListener("scroll", onScroll, true)
    window.addEventListener("resize", close)
    window.addEventListener("keydown", onKey)
    return () => {
      window.removeEventListener("scroll", onScroll, true)
      window.removeEventListener("resize", close)
      window.removeEventListener("keydown", onKey)
    }
  }, [peek, clearTimers])

  return (
    <article className="vtl-agent-event-row" data-kind={kind}>
      <div className="vtl-note-peek" data-open={inlineOpen ? "true" : undefined}>
        <button
          ref={lineRef}
          type="button"
          className="vtl-note-peek-line"
          aria-expanded={inlineOpen}
          aria-label={label}
          onPointerEnter={(event) => {
            if (event.pointerType === "mouse" && !inlineOpen) scheduleOpen()
          }}
          onPointerLeave={(event) => {
            if (event.pointerType === "mouse") scheduleClose()
          }}
          onClick={() => {
            // 点一下 = 原地展开（给键盘与「想一直开着」的人）。
            clearTimers()
            setPeek(null)
            setInlineOpen(!inlineOpen)
          }}
        >
          {line}
          <ChevronDownIcon
            aria-hidden
            className="vtl-note-peek-chevron size-3.5 shrink-0"
            data-open={inlineOpen ? "true" : undefined}
          />
        </button>
        <div
          className={cn(
            "grid transition-[grid-template-rows,opacity] duration-250 ease-smooth-out",
            inlineOpen ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0"
          )}
          aria-hidden={!inlineOpen}
        >
          <div className="min-h-0 overflow-hidden">
            {inlineOpen ? (
              <div className="vtl-note-peek-inline">{children}</div>
            ) : null}
          </div>
        </div>
      </div>

      {phase !== "closed" && shown
        ? createPortal(
            <div
              key={shown.serial}
              ref={measureCard}
              role="dialog"
              aria-label={label}
              data-state={phase === "open" ? "open" : "closed"}
              className="vtl-note-peek-card fixed z-(--z-hovercard) flex flex-col overflow-hidden rounded-2xl border bg-popover text-popover-foreground shadow-float"
              style={
                {
                  left: shown.left,
                  width: shown.width,
                  maxHeight: shown.maxHeight,
                  top: shown.top ?? shown.anchorTop,
                  visibility: shown.top === undefined ? "hidden" : undefined,
                  "--peek-from-top": `${shown.fromTop}px`,
                  "--peek-from-bottom": `${shown.fromBottom}px`,
                } as React.CSSProperties
              }
              onPointerEnter={cancelClose}
              onPointerLeave={scheduleClose}
              onAnimationEnd={(event) => {
                if (event.target === event.currentTarget && phase !== "open") finish()
              }}
            >
              <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
                {children}
              </div>
            </div>,
            document.body
          )
        : null}
    </article>
  )
}
