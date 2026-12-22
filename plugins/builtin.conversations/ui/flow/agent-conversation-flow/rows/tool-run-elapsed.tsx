import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"

// 运行中工具行的「已跑多久」实时标（#33）。
//
// 工具一发起就落 status:"running" 占位行，动词加流光表示「在跑」，但流光之外没有
// 「它跑了多久」的实感——短命工具一闪而过无所谓，长命的（写大文件、慢命令、慢
// 搜索）就显得像卡住了。这个标补上实时秒数：
//
//   锚点优先用后端携带的真实起点 startedAtMs（晚挂载/事件晚到也从真实已过时长
//   起步，绝不从 0 重放，与 SleepWaitProgress 同姿态）；没有就退回挂载时刻
//   ——占位帧到达即挂载，挂载时刻 ≈ 起点，只有把正在跑的行滚出再滚回才有偏差，
//   而正在跑的行通常就在底部可见。
//
//   过了 STUCK_MS（默认 30 秒）还在跑 ⇒ 视觉升一档（由 muted 转为 warning 色 +
//   「较久」字样），让「久到该看一眼」一眼可见。不做逐工具「终止」按钮：能单独
//   叫停的只有 shell/后台命令，那条路已有画中画的停止；通用内联工具停不了单条，
//   停的是整轮（composer 的停止按钮）。

const STUCK_MS = 30_000

function formatElapsed(totalSec: number): string {
  if (totalSec < 60) return t(NS, "elapsed.sec", { sec: totalSec })
  const m = Math.floor(totalSec / 60)
  const s = totalSec % 60
  return s === 0 ? t(NS, "elapsed.min", { min: m }) : t(NS, "elapsed.minSec", { min: m, sec: s })
}

export function ToolRunElapsed({
  startedAtMs,
  running,
  phase,
  className,
}: {
  startedAtMs?: number
  /** 只在 running 时走计时；false 时整个不渲染（完成行不留残标）。 */
  running: boolean
  phase?: string
  className?: string
}) {
  const _t = useT(NS)
  // 反思后放行（reflected）的命令接着真正执行：照常计时。
  const timing = running && (!phase || phase === "executing" || phase === "reflected")
  // 惰性 useState 初始化器（只跑一次、纯）而不是 useRef(Date.now())——后者在每次
  // 渲染都调一次不纯的 Date.now()，React Compiler 会告警。
  const [mountedAt] = React.useState(() => Date.now())
  const anchor = startedAtMs ?? mountedAt
  const readMs = React.useCallback(
    () => Math.max(0, Date.now() - anchor),
    [anchor]
  )
  const [elapsedMs, setElapsedMs] = React.useState(readMs)

  React.useEffect(() => {
    if (!timing) return
    setElapsedMs(readMs())
    // 1 秒刻度足够（秒级显示），不必像倒计时那样 250ms。
    const id = window.setInterval(() => setElapsedMs(readMs()), 1000)
    return () => window.clearInterval(id)
  }, [timing, readMs])

  if (!timing) return null
  // 跑满 1 秒才显示——短命工具一闪而过不该先闪一个「0 秒」。
  if (elapsedMs < 1000) return null

  const totalSec = Math.floor(elapsedMs / 1000)
  const stuck = elapsedMs >= STUCK_MS
  return (
    <span
      className={cn(
        "shrink-0 tabular-nums",
        stuck ? "text-warning" : "text-muted-foreground/70",
        className
      )}
      // 无障碍：实时秒数不进朗读流（礼貌且不打断），只作视觉。
      aria-hidden
    >
      · {formatElapsed(totalSec)}
      {stuck ? _t("elapsed.long") : ""}
    </span>
  )
}
