import * as React from "react"
import { RefreshCwIcon } from "lucide-react"

import { DotMatrixLoader } from "./dot-matrix-loader"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"
import { errorTooltipText, formatOutputStall, redactErrorDetail } from "./status-tail-text"

/**
 * 对话里的一行状态：运行中钉在最后一条消息下方的「尾巴」，以及（#121 起）重试用完
 * 后落进转录的那条错误行——两者同一种长相。
 *
 *  - "retry": dot-matrix anim (RED) + `正在进行重试...（x/N）` + `HTTP 403`（有状态码
 *    时）+ 点击复制错误，悬停查看详情和建议（#120）。两者都先隐藏凭据。
 *  - "failed"（#121）: 同上，但点阵是静止的红色 ×（终态，不该还在动）+ 调用方给的
 *    标签（「重试次数耗尽（3/3）」/「请求失败」）+ 相邻同类折叠的「× N」+ 可选的
 *    重试图标按钮（只有结束最近一次运行的那条错误才给）。
 *  - "working": dot-matrix anim (muted) + a label derived from current activity.
 *    While the run is waiting on the model (`outputSince` set) and no token has
 *    arrived for 5s, the label gets「，已经 x 秒未输出」(#120) — the one signal
 *    that tells "stuck" apart from "still writing". Never shown while a tool runs
 *    or a subagent is awaited: the backend only reports outputSince inside a
 *    model call.
 *
 * **永远一行**（#121）：一行放不下时先藏掉「HTTP xxx」，还放不下就让标签截断——
 * 复制与重试这两个能点的东西永远在。
 */
export type ConversationStatusTailProps = {
  mode: "retry" | "working" | "failed"
  /** working: the derived activity label (e.g. 思考中). failed: 整行的标签。 */
  label?: string
  /** working: which activity, to pick a distinct dot-matrix animation. */
  activity?: "thinking" | "working" | "executing"
  /** retry: 1-based current attempt. */
  retryAttempt?: number
  /** retry: configured max retries. */
  retryMax?: number
  retryAtMs?: number
  /** retry / failed: the full error text to copy to clipboard on click (not displayed). */
  errorDetail?: string
  /** retry / failed: upstream HTTP status, shown as「HTTP 403」before the copy affordance. */
  httpStatus?: number
  /** failed: 相邻同类错误折叠后的次数（≥2 时显示「× N」）。 */
  repeatCount?: number
  /** failed: 给了就在行尾放一个重试图标。 */
  onRetry?: () => void
  /**
   * working: local epoch ms of the last model token, set only while the run is
   * waiting on the model (backend `liveness` frames). null/undefined = not in a
   * model call (or an old runtime that doesn't report it) → never shows a stall.
   */
  outputSince?: number | null
  className?: string
}

// Each status gets its own dot-matrix motion so the four states read distinctly
// at a glance: thinking = gentle pulse, working = left-to-right wave, executing =
// orbiting sweep, retrying = stark binary flicker.
const STATUS_TAIL_VARIANT = {
  thinking: "pulse",
  working: "wave",
  executing: "orbit",
  retrying: "binary",
} as const

// Size the 3×3 grid to exactly one font-height square (3 dots + 2 gaps = 1em on
// each axis), so the matrix is as tall/wide as the text glyphs. Inline custom
// props override the CVA size presets.
const ONE_EM_GRID = {
  "--vtl-dot-size": "0.2em",
  "--vtl-dot-gap": "0.2em",
} as React.CSSProperties

function ConversationStatusTail({
  mode,
  label,
  activity,
  retryAttempt,
  retryMax,
  retryAtMs,
  errorDetail,
  httpStatus,
  repeatCount,
  onRetry,
  outputSince,
  className,
}: ConversationStatusTailProps) {
  const _t = useT(NS)
  const isRetry = mode === "retry"
  const isFailed = mode === "failed"
  const isError = isRetry || isFailed
  const text = isRetry
    ? retryMax ? _t("tail.retrying", { attempt: retryAttempt ?? 1, max: retryMax }) : _t("tail.unbounded", { attempt: retryAttempt ?? 1 })
    : (label ?? (isFailed ? _t("error.requestFailed") : _t("phase.working")))
  const stall = useOutputStall(mode === "working" ? outputSince : null)
  const loaderVariant = isError
    ? STATUS_TAIL_VARIANT.retrying
    : STATUS_TAIL_VARIANT[activity ?? "working"]
  const repeat = isFailed && repeatCount && repeatCount > 1 ? repeatCount : 0
  const detail = React.useMemo(() => isError ? redactErrorDetail(errorDetail ?? "") : "", [isError, errorDetail])
  const hint = httpStatus === 401 || httpStatus === 403 ? "tail.auth" :
    httpStatus === 429 ? "tail.limit" : httpStatus && httpStatus >= 500 ? "tail.upstream" :
    httpStatus === 400 || httpStatus === 404 || httpStatus === 424 ? "tail.config" : "tail.unknown"
  const [now, setNow] = React.useState(Date.now)
  React.useEffect(() => {
    if (!isRetry || !retryAtMs || retryAtMs <= Date.now()) return
    setNow(Date.now())
    const timer = window.setInterval(() => {
      const ts = Date.now()
      setNow(ts)
      if (ts >= retryAtMs) window.clearInterval(timer)
    }, 1000)
    return () => window.clearInterval(timer)
  }, [isRetry, retryAtMs])
  const wait = isRetry && retryAtMs && retryAtMs > now
    ? _t("tail.wait", { seconds: Math.ceil((retryAtMs - now) / 1000) }) : ""

  const [copied, setCopied] = React.useState(false)
  const resetTimer = React.useRef<number | undefined>(undefined)
  React.useEffect(() => {
    return () => {
      if (resetTimer.current !== undefined) {
        window.clearTimeout(resetTimer.current)
      }
    }
  }, [])

  const onCopy = React.useCallback(() => {
    const value = detail
    if (!value) {
      return
    }
    void copyTextToClipboard(value).then((ok) => {
      if (!ok) return
      setCopied(true)
      if (resetTimer.current !== undefined) {
        window.clearTimeout(resetTimer.current)
      }
      resetTimer.current = window.setTimeout(() => setCopied(false), 1800)
    })
  }, [detail])

  const showCopy = isError && Boolean((errorDetail ?? "").trim())
  const hasStatus = isError && typeof httpStatus === "number"

  const rowRef = React.useRef<HTMLDivElement>(null)
  const labelRef = React.useRef<HTMLSpanElement>(null)
  const statusRef = React.useRef<HTMLSpanElement>(null)
  const hideStatus = useHideWhenTight(
    rowRef,
    labelRef,
    statusRef,
    hasStatus,
    `${text}|${wait}|${stall}|${copied}|${repeat}|${httpStatus}|${Boolean(onRetry)}`
  )

  return (
    <div
      ref={rowRef}
      data-slot="conversation-status-tail"
      data-mode={mode}
      // 落进转录的错误行不是播报区：它是一条记录，重读时不该被念出来。
      aria-live={isFailed ? undefined : "polite"}
      className={cn(
        // 只有标签能缩（截断）；其余每一段都 shrink-0 + 不折行。
        "flex min-w-0 flex-nowrap items-center gap-x-2 text-sm leading-6",
        isError ? "text-destructive" : "text-muted-foreground",
        className
      )}
    >
      <DotMatrixLoader
        variant={loaderVariant}
        tone={isError ? "destructive" : "muted"}
        animated={!isFailed}
        // 终态：静止的点阵只点亮两条对角线，拼成一个 ×（styles/dot-matrix-loader.css）。
        data-glyph={isFailed ? "x" : undefined}
        className="shrink-0"
        style={ONE_EM_GRID}
        aria-label={text}
      />
      <span ref={labelRef} className="min-w-0 truncate">
        {text}
        {wait && <span aria-hidden="true" className="tabular-nums"> · {wait}</span>}
        {/* 每秒都在变：不进 aria-live 的播报（否则读屏每秒念一遍）。 */}
        {stall ? (
          <span aria-hidden="true" className="tabular-nums">
            {stall}
          </span>
        ) : null}
      </span>
      {repeat ? (
        <span
          className="shrink-0 whitespace-nowrap tabular-nums"
          aria-label={_t("tail.repeat", { count: repeat })}
        >
          × {repeat}
        </span>
      ) : null}
      {hasStatus && !hideStatus ? (
        <span
          ref={statusRef}
          className="shrink-0 font-medium whitespace-nowrap tabular-nums"
        >
          HTTP {httpStatus}
        </span>
      ) : null}
      {showCopy ? (
        <Hint
          label={_t(hint) + "\n\n" + errorTooltipText(detail)}
          align="start"
          className="max-h-[60vh] max-w-[min(36rem,calc(100vw-2rem))] font-mono leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]"
        >
          <button
            type="button"
            onClick={onCopy}
            aria-label={_t("tail.copyError")}
            className="shrink-0 cursor-pointer rounded-sm whitespace-nowrap text-destructive/80 underline decoration-dotted underline-offset-2 transition-colors hover:text-destructive"
          >
            {copied ? _t("tail.errorCopied") : _t("tail.clickToCopyError")}
          </button>
        </Hint>
      ) : null}
      {isFailed && onRetry ? (
        <Hint label={_t("action.retry")}>
          <button
            type="button"
            onClick={onRetry}
            aria-label={_t("action.retry")}
            className="relative inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-md text-destructive/80 transition-colors after:absolute after:-inset-1 hover:bg-destructive/10 hover:text-destructive"
          >
            <RefreshCwIcon className="size-3.5" />
          </button>
        </Hint>
      ) : null}
    </div>
  )
}

/**
 * 一行放不下时藏掉可有可无的那一段（这里是「HTTP xxx」）。
 *
 * 判据是「整行的自然宽度 > 可用宽度」：标签是可截断的，它会先缩——所以不能看
 * 容器溢出（标签一缩就永远不溢出），要把标签按它不截断时的宽度（scrollWidth）
 * 算进去。藏掉之后记住那一段有多宽，容器变宽到放得下时再放回来。
 */
function useHideWhenTight(
  rowRef: React.RefObject<HTMLDivElement | null>,
  labelRef: React.RefObject<HTMLSpanElement | null>,
  optionalRef: React.RefObject<HTMLSpanElement | null>,
  enabled: boolean,
  contentKey: string
): boolean {
  const [hidden, setHidden] = React.useState(false)
  const optionalWidth = React.useRef(0)

  React.useLayoutEffect(() => {
    const row = rowRef.current
    if (!enabled || !row) {
      if (hidden) setHidden(false)
      return undefined
    }
    const measure = () => {
      const label = labelRef.current
      if (!label) return
      const style = getComputedStyle(row)
      const gap = parseFloat(style.columnGap) || 0
      let natural = 0
      const children = Array.from(row.children) as HTMLElement[]
      children.forEach((child, index) => {
        const width =
          child === label ? label.scrollWidth : child.getBoundingClientRect().width
        natural += width + (index > 0 ? gap : 0)
      })
      const available = row.clientWidth
      if (!hidden) {
        if (natural > available + 0.5 && optionalRef.current) {
          optionalWidth.current =
            optionalRef.current.getBoundingClientRect().width + gap
          setHidden(true)
        }
      } else if (natural + optionalWidth.current <= available) {
        setHidden(false)
      }
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(row)
    return () => observer.disconnect()
  }, [rowRef, labelRef, optionalRef, enabled, hidden, contentKey])

  return enabled && hidden
}

/**
 * 「，已经 x 秒未输出」：outputSince 存在时每秒重算一次，不到门限是空串。
 * outputSince 一变（新 token 到了）立刻重算，不等下一秒。
 */
function useOutputStall(outputSince: number | null | undefined): string {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    if (typeof outputSince !== "number") {
      return undefined
    }
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [outputSince])
  return typeof outputSince === "number"
    ? formatOutputStall(now - outputSince)
    : ""
}

export { ConversationStatusTail }
