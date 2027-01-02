// 「需要你的输入」卡：标题行（右上角高风险标记、倒计时、几条里的第几条与左右箭头）→ 原文（默认 4 行，点一下拉长到固定
// 高度可滚动，再点缩回）→ 理由（整段写出来）→ 附言 + 拒绝 / 同意。附言框里按 Enter = 同意（同意钮上的键帽就是说这个）；
// Shift+Enter 不拦。高风险的不抢焦点，也不能按 Enter 同意。卡里按 ← → 切换上一条 / 下一条（附言框里有字时留给光标移动）。

import * as React from "react"
import { BotIcon, ChevronDownIcon, ChevronLeftIcon, ChevronRightIcon } from "lucide-react"

import { Badge } from "@vantaloom/ui/components/badge"
import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { Kbd } from "@vantaloom/ui/components/kbd"
import { cn } from "@vantaloom/ui/lib/utils"
import { ShellCommandText } from "../modules/conversation-flow/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import type { InputRequest, InputRequestBodyProps } from "../modules/input-requests/extension-points"
import { NS } from "./i18n"

export function InputRequestCard({
  conversationId,
  request,
  origin,
  Body,
  position,
  total,
  onPrev,
  onNext,
  onDone,
  onDecide,
}: {
  /** 这条请求所在的会话（子代理的请求是子会话）：自带内容的来源按它回应。 */
  conversationId: string
  request: InputRequest
  /** 子代理会话的请求：子代理的名字（标题行标出来）。 */
  origin?: string
  /** 来源自带的卡片内容；不给 = 默认的原文 + 理由 + 附言、拒绝 / 同意。 */
  Body?: React.ComponentType<InputRequestBodyProps>
  /** 这是第几条（从 1 起）；只有一条时不显示计数与箭头。 */
  position: number
  total: number
  onPrev: () => void
  onNext: () => void
  /** 这条处理完了（藏起来、跳到下一条）。 */
  onDone: InputRequestBodyProps["onDone"]
  onDecide: (decision: "approve" | "reject", note: string) => void
}) {
  const _t = useT(NS)
  const [note, setNote] = React.useState("")
  const [expanded, setExpanded] = React.useState(false)
  const bodyRef = React.useRef<HTMLDivElement>(null)
  const noteRef = React.useRef<HTMLInputElement>(null)
  const overflows = useCollapsedOverflow(bodyRef, expanded, request.body)

  const highRisk = request.highRisk === true
  // 新请求出现时，焦点不在任何输入处（没在打字）就落到附言框，按 Enter 即可同意；正在输入框里打字时不抢焦点。
  React.useEffect(() => {
    if (highRisk) return
    const active = document.activeElement
    if (!active || active === document.body) noteRef.current?.focus({ preventScroll: true })
  }, [request.id, highRisk])

  const decide = (decision: "approve" | "reject") => {
    onDone()
    onDecide(decision, note.trim())
  }
  const canToggle = overflows || expanded

  return (
    <section
      aria-label={_t("card.title")}
      className="mb-1.5 w-full rounded-2xl border border-border bg-popover p-1 shadow-float contain-inline-size"
      onKeyDown={(event) => {
        if (total < 2 || (event.key !== "ArrowLeft" && event.key !== "ArrowRight")) return
        const target = event.target as HTMLElement
        if (target === noteRef.current && note) return
        event.preventDefault()
        if (event.key === "ArrowLeft") onPrev()
        else onNext()
      }}
    >
      <header className="flex min-w-0 items-center gap-2 px-2.5 pb-1 pt-1.5">
        <span className="shrink-0 text-body font-medium text-foreground">{_t("card.title")}</span>
        {origin ? (
          <Hint label={_t("origin.subagent", { name: origin })} side="top">
            <span
              data-slot="input-request-origin"
              className="flex min-w-0 max-w-48 shrink items-center gap-1 rounded-md bg-muted px-1.5 py-0.5 text-caption text-muted-foreground"
            >
              <BotIcon aria-hidden className="size-3 shrink-0" />
              <span className="truncate">{origin}</span>
            </span>
          </Hint>
        ) : null}
        {request.caption ? (
          <Hint label={request.caption} side="top">
            <span className="min-w-0 truncate text-label text-muted-foreground">{request.caption}</span>
          </Hint>
        ) : null}
        <span className="flex-1" />
        {highRisk ? <Badge variant="destructive">{_t("risk.high")}</Badge> : null}
        {request.deadline ? <Countdown deadline={request.deadline} /> : null}
        {total > 1 ? (
          <span className="flex shrink-0 items-center gap-0.5">
            <Button type="button" size="icon-xs" variant="ghost" aria-label={_t("nav.prev")} onClick={onPrev}>
              <ChevronLeftIcon />
            </Button>
            <span className="text-caption tabular-nums text-muted-foreground/70">
              {position}/{total}
            </span>
            <Button type="button" size="icon-xs" variant="ghost" aria-label={_t("nav.next")} onClick={onNext}>
              <ChevronRightIcon />
            </Button>
          </span>
        ) : null}
      </header>

      {Body ? (
        <Body conversationId={conversationId} request={request} onDone={onDone} />
      ) : (
      <>
      <div
        role={canToggle ? "button" : undefined}
        tabIndex={canToggle ? 0 : undefined}
        aria-expanded={canToggle ? expanded : undefined}
        aria-label={canToggle ? (expanded ? _t("body.collapse") : _t("body.expand")) : undefined}
        onClick={canToggle ? () => setExpanded((v) => !v) : undefined}
        onKeyDown={
          canToggle
            ? (event) => {
                if (event.key === "Enter" || event.key === " ") {
                  event.preventDefault()
                  setExpanded((v) => !v)
                }
              }
            : undefined
        }
        className={cn(
          "relative mx-1 rounded-lg bg-muted/60 outline-none focus-visible:ring-2 focus-visible:ring-ring/40",
          canToggle && "cursor-pointer"
        )}
      >
        <div
          ref={bodyRef}
          className={cn(
            "whitespace-pre-wrap break-all px-2.5 py-1.5 font-mono text-label leading-5 text-foreground/90",
            "transition-[max-height] duration-250 ease-smooth-out",
            expanded ? "max-h-60 overflow-y-auto" : "max-h-20 overflow-hidden"
          )}
        >
          {request.bodyKind === "shell" ? <ShellCommandText command={request.body} /> : request.body}
        </div>
        {canToggle ? (
          <ChevronDownIcon
            aria-hidden
            className={cn(
              "absolute right-1.5 bottom-1.5 size-3.5 text-muted-foreground transition-transform duration-150",
              expanded && "rotate-180"
            )}
          />
        ) : null}
      </div>

      {request.reason ? (
        <p data-slot="input-request-reason" className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words px-2.5 pt-1.5 text-sm text-muted-foreground">
          {request.reason}
        </p>
      ) : null}

      <div className="flex min-w-0 items-center gap-1.5 px-1 pb-0.5 pt-1.5">
        <Input
          ref={noteRef}
          value={note}
          onChange={(event) => setNote(event.target.value)}
          onKeyDown={(event) => {
            if (highRisk || event.key !== "Enter" || event.shiftKey || event.nativeEvent.isComposing) return
            event.preventDefault()
            decide("approve")
          }}
          placeholder={_t("note.placeholder")}
          aria-label={_t("note.placeholder")}
          className="h-7 flex-1"
        />
        <Button type="button" size="sm" variant="outline" onClick={() => decide("reject")}>
          {_t("action.reject")}
        </Button>
        <Button
          type="button"
          size="sm"
          onKeyDown={(event) => {
            // 焦点移到按钮后，浏览器仍会把 Enter 转成一次点击。
            if (highRisk && event.key === "Enter") {
              event.preventDefault()
              event.stopPropagation()
            }
          }}
          onClick={() => decide("approve")}
        >
          {_t("action.approve")}
          {highRisk ? null : <Kbd className="h-4 bg-primary-foreground/15 text-primary-foreground/80">Enter</Kbd>}
        </Button>
      </div>
      </>
      )}
    </section>
  )
}

/** 「12s 后放行」：每秒走一次，到 0 停（到点由后端按设置决定，卡片随事件更新消失）。 */
function Countdown({ deadline }: { deadline: NonNullable<InputRequest["deadline"]> }) {
  const _t = useT(NS)
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  const left = Math.max(0, Math.ceil((deadline.atMs - now) / 1000))
  return (
    <span
      className={cn(
        "shrink-0 text-caption tabular-nums",
        left <= 10 ? (deadline.action === "reject" ? "text-destructive" : "text-warning-ink") : "text-muted-foreground"
      )}
    >
      {_t(`countdown.${deadline.action}`, { seconds: left })}
    </span>
  )
}

/** 收起时（4 行高）正文放不放得下；放不下才可以点开。宽度变了重算。 */
function useCollapsedOverflow(ref: React.RefObject<HTMLDivElement | null>, expanded: boolean, content: string): boolean {
  const [overflows, setOverflows] = React.useState(false)
  React.useLayoutEffect(() => {
    const el = ref.current
    if (!el || expanded) return
    const measure = () => setOverflows(el.scrollHeight > el.clientHeight + 1)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [ref, expanded, content])
  return overflows
}
