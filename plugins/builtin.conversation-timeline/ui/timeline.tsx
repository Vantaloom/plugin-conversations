// 对话右侧的轮次时间轴：每一轮（一条用户消息和它后面的工作与回复）一根横线，长短 = 这一轮的内容量（对数）。
//
//   · 正在读的那一轮（对话流按阅读线判，见 conversation-flow 的 reading-line.ts）那根加深、长一点；滚得快、一帧掠过
//     好几轮时高亮一根一根地走过去，不跳；它始终待在不渐隐的那一段里（时间轴自己跟着挪，只挪够的距离）。
//   · 指针划上来：指针附近的横线像被吸过去一样伸长（高斯衰减），离指针最近的那根高亮，左边浮出那一轮的用户消息。
//     点一下跳到那一轮；滚轮照样滚对话。
//   · 总高度有上限，内容放不下时只画看得见的那一段，超出的一头渐隐成透明（遮罩，不是盖一层底色，换什么背景都对）。

import * as React from "react"
import { FileTextIcon, ImageIcon } from "lucide-react"

import { toast } from "@vantaloom/ui/components/sonner"
import { cn } from "@vantaloom/ui/lib/utils"
import { useConversation, useConversations, useConversationTimeline } from "../../builtin.conversations/ui/modules/conversation-data/api"
import type { FlowNavigator, FlowOverlayContext } from "../../builtin.conversations/ui/modules/conversation/extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { subscribeRoundJumps, takeRoundJump } from "./round-jump-requests"
import { buildRounds, followOffset, gravity, stepToward, tickLengths, type TimelineRound } from "./rounds"

/** 相邻两根横线的间距。 */
const PITCH = 8
/** 第一根之上、最后一根之下留的空。 */
const PAD = 12
/** 两头渐隐区的高度。 */
const FADE = 36
/** 横线长度（按内容量摊开）。 */
const MIN_LEN = 6
const MAX_LEN = 18
/** 正在读的那根多长一点。 */
const READING_BONUS = 4
/** 指针正对着的那根最多伸长多少；SIGMA = 引力波及的范围。 */
const PULL = 14
const SIGMA = 18
/** 横线画在这么宽的条上，按 scaleX 缩到各自的长度（只动 transform，合成层就能做）。 */
const LONGEST = MAX_LEN + READING_BONUS + PULL
/** 能悬停 / 点的那一条有多宽、离对话区右边多远。 */
const RAIL_WIDTH = 30
const RAIL_RIGHT = 6
/** 时间轴最高多高、最多占对话区高度的多少。 */
const MAX_RAIL = 560
const RAIL_SHARE = 0.72
/** 对话区窄于这个就不画（会压住正文）。 */
const MIN_AREA_WIDTH = 480
/** 高亮离目标超过这么多根先跳近，剩下的一根一根走。 */
const STEP_JUMP = 8
/** 可见范围之外多画几像素的横线（挪动时不露空）。 */
const OVERSCAN = 48
const CARD_WIDTH = 288
const CARD_GAP = 10
/** 卡片里最多放多少字（长消息只给开头，免得一条几万字的粘贴整段进 DOM）。 */
const CARD_TEXT_LIMIT = 600
/** 压测对照（地址栏 `?stress=…&notimeline=1`）：同一份构建里不画时间轴，单独量它的开销。 */
const HIDDEN_FOR_STRESS = typeof window !== "undefined" && new URLSearchParams(window.location.search).get("notimeline") === "1"

export function ConversationTimeline(context: FlowOverlayContext) {
  if (HIDDEN_FOR_STRESS) return null
  return <ConversationTimelineView {...context} />
}

function ConversationTimelineView({ conversation, navigator }: FlowOverlayContext) {
  const conversations = useConversations()
  const snapshot = useConversation(conversation.id)
  const indexedTicks = useConversationTimeline(conversation.id)
  const rounds = React.useMemo<TimelineRound[]>(() => {
    if (indexedTicks && indexedTicks.length > 0) {
      return indexedTicks.map((t) => ({
        id: t.id,
        volume: t.volume,
        user: {
          id: t.id,
          kind: "user",
          title: t.previewText ?? "",
          createdAt: t.startedAt,
          attachments: t.attachments,
        },
      }))
    }
    return buildRounds(snapshot.events)
  }, [indexedTicks, snapshot.events])
  const readingId = useFrameReading(navigator)
  const onHoverRound = React.useCallback(
    (roundId: string) => {
      conversations.requestRoundPreview?.(conversation.id, roundId)
    },
    [conversations, conversation.id]
  )
  const onJumpRound = React.useCallback(
    (roundId: string) => {
      const p = conversations.ensureRoundLoaded?.(conversation.id, roundId)
      if (p) {
        void p
          .then(() => {
            window.requestAnimationFrame(() => navigator.jumpTo(roundId))
          })
          .catch((err) => {
            toast.error(err instanceof Error ? err.message : String(err))
          })
      } else {
        navigator.jumpTo(roundId)
      }
    },
    [conversations, conversation.id, navigator]
  )
  // 别的插件请这个会话跳到某一轮（L55 会话链接，api.ts 的 requestRoundJump）：和点时间轴同一个跳法；一轮的会话不画轴，也照样跳。
  React.useEffect(() => {
    const take = () => {
      const roundId = takeRoundJump(conversation.id)
      if (roundId) onJumpRound(roundId)
    }
    take()
    return subscribeRoundJumps(take)
  }, [conversation.id, onJumpRound])
  if (rounds.length < 2) return null
  // 换会话整个重来（高亮不从上一个会话的位置一根根走过来）。
  return (
    <TimelineRail
      key={conversation.id}
      rounds={rounds}
      readingId={readingId}
      navigator={navigator}
      onHoverRound={onHoverRound}
      onJumpRound={onJumpRound}
    />
  )
}

/**
 * 读位：对话流在滚动事件里报，这里攒到下一帧再更新——在滚动事件里同步改时间轴的 DOM，对话流接着读几何就得
 * 多排一次版（压测：布局次数翻倍）。一帧之内变了好几次只取最后一次。
 */
function useFrameReading(navigator: FlowNavigator): string | undefined {
  const [reading, setReading] = React.useState(navigator.getReading)
  React.useEffect(() => {
    let frame = 0
    const update = () => {
      if (frame) return
      frame = window.requestAnimationFrame(() => {
        frame = 0
        setReading(navigator.getReading())
      })
    }
    const off = navigator.subscribeReading(update)
    update()
    return () => {
      off()
      if (frame) window.cancelAnimationFrame(frame)
    }
  }, [navigator])
  return reading
}

/** 高亮一根一根地走向目标（每帧一步，见 rounds.ts 的 stepToward）。 */
function useSteppedIndex(target: number): number {
  const [shown, setShown] = React.useState(target)
  React.useEffect(() => {
    if (shown === target) return undefined
    const frame = window.requestAnimationFrame(() => setShown((current) => stepToward(current, target, STEP_JUMP)))
    return () => window.cancelAnimationFrame(frame)
  }, [shown, target])
  return shown
}

function TimelineRail({
  rounds,
  readingId,
  navigator,
  onHoverRound,
  onJumpRound,
}: {
  rounds: readonly TimelineRound[]
  readingId: string | undefined
  navigator: FlowNavigator
  onHoverRound?: (roundId: string) => void
  onJumpRound?: (roundId: string) => void
}) {
  const _t = useT(NS)
  const stripRef = React.useRef<HTMLDivElement>(null)
  const railRef = React.useRef<HTMLDivElement>(null)
  // 对话区（浮层那一层）的尺寸：时间轴在它右边竖着居中，高度按它算上限。
  const [area, setArea] = React.useState({ width: 0, height: 0 })
  React.useLayoutEffect(() => {
    const layer = stripRef.current?.parentElement
    if (!layer) return undefined
    const update = () =>
      setArea((previous) =>
        previous.width === layer.clientWidth && previous.height === layer.clientHeight
          ? previous
          : { width: layer.clientWidth, height: layer.clientHeight }
      )
    update()
    const observer = new ResizeObserver(update)
    observer.observe(layer)
    return () => observer.disconnect()
  }, [])

  const lengths = React.useMemo(() => tickLengths(rounds, MIN_LEN, MAX_LEN), [rounds])
  const indexOf = React.useMemo(() => new Map(rounds.map((round, index) => [round.id, index])), [rounds])
  const target = readingId === undefined ? -1 : (indexOf.get(readingId) ?? -1)
  const shown = useSteppedIndex(target)

  const content = rounds.length * PITCH + 2 * PAD
  const view = Math.max(0, Math.min(content, MAX_RAIL, area.height * RAIL_SHARE))
  const railTop = Math.max(0, (area.height - view) / 2)
  const centerOf = (index: number) => PAD + index * PITCH + PITCH / 2
  // 时间轴自己的滚动位置：跟着正在读的那根（还没有读位时停在最新的一头）。
  const offsetRef = React.useRef(Number.POSITIVE_INFINITY)
  const offset =
    shown >= 0
      ? followOffset({ y: centerOf(shown), offset: Number.isFinite(offsetRef.current) ? offsetRef.current : 0, view, content, fade: FADE + PITCH })
      : Math.min(offsetRef.current, Math.max(0, content - view))
  offsetRef.current = offset

  // 指针：在时间轴内容里的 y（一帧最多更新一次）。
  const [pointer, setPointer] = React.useState<number | null>(null)
  const pendingPointerRef = React.useRef<number | null>(null)
  const pointerFrameRef = React.useRef(0)
  React.useEffect(() => () => window.cancelAnimationFrame(pointerFrameRef.current), [])
  const notePointer = (clientY: number | null) => {
    const rail = railRef.current
    pendingPointerRef.current = clientY === null || !rail ? null : clientY - rail.getBoundingClientRect().top + offsetRef.current
    if (pointerFrameRef.current) return
    pointerFrameRef.current = window.requestAnimationFrame(() => {
      pointerFrameRef.current = 0
      setPointer(pendingPointerRef.current)
    })
  }
  const hovered =
    pointer === null ? -1 : Math.min(rounds.length - 1, Math.max(0, Math.round((pointer - PAD - PITCH / 2) / PITCH)))
  React.useEffect(() => {
    if (hovered >= 0 && rounds[hovered]) {
      onHoverRound?.(rounds[hovered]!.id)
    }
  }, [hovered, rounds, onHoverRound])

  // 画出来的时候请对话流在右边让出一条（窄到会压住正文时才真让）。
  const visible = area.width >= MIN_AREA_WIDTH && view > 0
  React.useEffect(() => (visible ? navigator.reserveGutter() : undefined), [visible, navigator])

  // 悬停卡：指针离开后淡出（150ms）再卸，期间保留最后那一轮。
  const [card, setCard] = React.useState<{ index: number; open: boolean } | null>(null)
  if (hovered >= 0 && (card?.index !== hovered || !card.open)) setCard({ index: hovered, open: true })
  if (hovered < 0 && card?.open) setCard({ ...card, open: false })
  React.useEffect(() => {
    if (!card || card.open) return undefined
    const timer = window.setTimeout(() => setCard(null), 150)
    return () => window.clearTimeout(timer)
  }, [card])

  if (!visible) return <div ref={stripRef} hidden />

  const from = Math.max(0, Math.floor((offset - OVERSCAN - PAD) / PITCH))
  const to = Math.min(rounds.length, Math.ceil((offset + view + OVERSCAN - PAD) / PITCH))
  const ticks: React.ReactNode[] = []
  for (let index = from; index < to; index++) {
    const y = centerOf(index)
    const reading = index === shown
    let length = lengths[index]! + (reading ? READING_BONUS : 0)
    if (pointer !== null) length += PULL * gravity(y - pointer, SIGMA)
    ticks.push(
      <Tick
        key={rounds[index]!.id}
        y={y}
        // 取到 0.25px：离指针远的那些线长度不变，memo 就能跳过它们。
        length={Math.round(length * 4) / 4}
        tone={index === hovered ? "hover" : reading ? "reading" : "base"}
      />
    )
  }
  // 放不下时，看不见的那一头渐隐成透明（遮罩：换什么背景都对）。
  const fadeTop = offset > 0.5
  const fadeBottom = offset < content - view - 0.5
  const mask =
    fadeTop || fadeBottom
      ? `linear-gradient(to bottom, ${fadeTop ? "transparent" : "#000"} 0, #000 ${FADE}px, #000 calc(100% - ${FADE}px), ${fadeBottom ? "transparent" : "#000"} 100%)`
      : undefined

  const cardRound = card ? rounds[card.index] : undefined
  return (
    <div ref={stripRef} className="absolute inset-y-0 right-0" style={{ width: RAIL_WIDTH + RAIL_RIGHT }}>
      <div
        ref={railRef}
        role="navigation"
        aria-label={_t("rail.aria")}
        className="pointer-events-auto absolute cursor-pointer overflow-hidden"
        style={{ top: railTop, right: RAIL_RIGHT, width: RAIL_WIDTH, height: view, maskImage: mask, WebkitMaskImage: mask }}
        onPointerMove={(event) => notePointer(event.clientY)}
        onPointerLeave={() => notePointer(null)}
        onClick={() => {
          if (hovered >= 0) {
            const targetId = rounds[hovered]!.id
            if (onJumpRound) onJumpRound(targetId)
            else navigator.jumpTo(targetId)
          }
        }}
        onWheel={(event) => {
          // 时间轴盖在对话上：滚轮照样滚对话（按行 / 按页滚的设备换算成像素）。
          const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? area.height : 1
          navigator.scrollBy(event.deltaY * unit)
        }}
      >
        <div
          className="absolute inset-x-0 top-0 transition-transform duration-250 ease-smooth-out"
          style={{ height: content, transform: `translateY(${-offset}px)` }}
        >
          {ticks}
        </div>
      </div>
      {card && cardRound ? (
        <RoundCard
          round={cardRound}
          open={card.open}
          anchorY={railTop + centerOf(card.index) - offset}
          areaHeight={area.height}
        />
      ) : null}
    </div>
  )
}

/** 三种深浅：平常 / 正在读 / 指针下（用 opacity 表示，过渡在合成层上做，不用每帧重算样式）。 */
const TONE_OPACITY = { base: 0.25, reading: 0.75, hover: 1 } as const

/** 一根横线：按 scaleX 缩到自己的长度、按 opacity 变深浅（都只动合成层）。读位每走一根、指针每动一下，只有变了的几根重渲染。 */
const Tick = React.memo(function Tick({ y, length, tone }: { y: number; length: number; tone: keyof typeof TONE_OPACITY }) {
  return (
    <div
      data-tone={tone}
      className="absolute right-0 h-0.5 origin-right rounded-full bg-foreground transition-[transform,opacity] duration-150 ease-smooth-out"
      style={{ top: y - 1, width: LONGEST, transform: `scaleX(${length / LONGEST})`, opacity: TONE_OPACITY[tone] }}
    />
  )
})

function formatTime(atMs: number): string {
  const at = new Date(atMs)
  const now = new Date()
  const pad = (n: number) => (n < 10 ? `0${n}` : `${n}`)
  const hm = `${pad(at.getHours())}:${pad(at.getMinutes())}`
  const sameDay = at.getFullYear() === now.getFullYear() && at.getMonth() === now.getMonth() && at.getDate() === now.getDate()
  if (sameDay) return hm
  const sameYear = at.getFullYear() === now.getFullYear()
  return `${sameYear ? "" : `${at.getFullYear()}/`}${at.getMonth() + 1}/${at.getDate()} ${hm}`
}

/** 悬停那一轮的用户消息：竖直对着那根横线，夹在对话区里；淡入淡出，跟着指针换轮时平滑地挪过去。 */
function RoundCard({
  round,
  open,
  anchorY,
  areaHeight,
}: {
  round: TimelineRound
  open: boolean
  anchorY: number
  areaHeight: number
}) {
  const _t = useT(NS)
  const ref = React.useRef<HTMLDivElement>(null)
  const [height, setHeight] = React.useState(0)
  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const next = el.offsetHeight
    if (next !== height) setHeight(next)
  })
  const user = round.user
  const text = (user.title ?? "").length > CARD_TEXT_LIMIT ? `${(user.title ?? "").slice(0, CARD_TEXT_LIMIT)}…` : (user.title ?? "")
  const attachments = user.attachments ?? []
  const top = Math.min(Math.max(4, anchorY - height / 2), Math.max(4, areaHeight - height - 4))
  const time = typeof user.createdAt === "number" && user.createdAt > 0 ? formatTime(user.createdAt) : null
  return (
    <div
      ref={ref}
      aria-hidden
      className={cn(
        "pointer-events-none absolute top-0 rounded-xl border bg-popover p-3 text-popover-foreground shadow-float duration-150 ease-smooth-out",
        // 第一次量到高度之前不动画（不然一出现就从错的位置滑过来）。
        height ? "transition-[opacity,transform]" : "transition-none",
        open ? "opacity-100" : "opacity-0"
      )}
      style={{ right: RAIL_WIDTH + RAIL_RIGHT + CARD_GAP, width: CARD_WIDTH, transform: `translateY(${top}px)`, visibility: height ? undefined : "hidden" }}
    >
      {user.senderName || time ? (
        <div className="mb-1 flex min-w-0 items-center gap-2 text-caption text-muted-foreground">
          {user.senderName ? <span className="min-w-0 truncate font-medium text-foreground">{user.senderName}</span> : null}
          {time ? <span className="shrink-0 tabular-nums">{time}</span> : null}
        </div>
      ) : null}
      {text ? <p className="line-clamp-6 whitespace-pre-wrap break-words text-body">{text}</p> : null}
      {attachments.length > 0 ? (
        <div className="mt-2 flex min-w-0 flex-wrap gap-1.5">
          {attachments.slice(0, 3).map((attachment, index) => {
            const Icon = attachment.kind === "image" ? ImageIcon : FileTextIcon
            return (
              <span key={index} className="flex max-w-full min-w-0 items-center gap-1 rounded-md bg-muted px-1.5 py-0.5 text-caption">
                <Icon className="size-3 shrink-0" />
                <span className="min-w-0 truncate">{attachment.name}</span>
              </span>
            )
          })}
          {attachments.length > 3 ? (
            <span className="rounded-md bg-muted px-1.5 py-0.5 text-caption text-muted-foreground">
              {_t("card.more", { count: attachments.length - 3 })}
            </span>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}
