import * as React from "react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import anim1 from "./art/093932c5-anim.webp"
import still1 from "./art/093932c5-still.png"
import anim2 from "./art/2bc1aa46-anim.webp"
import still2 from "./art/2bc1aa46-still.png"
import anim3 from "./art/70b819f8-anim.webp"
import still3 from "./art/70b819f8-still.png"
import anim4 from "./art/70d3fbeb-anim.webp"
import still4 from "./art/70d3fbeb-still.png"
import anim5 from "./art/7afe73d9-anim.webp"
import still5 from "./art/7afe73d9-still.png"
import anim6 from "./art/84f96115-anim.webp"
import still6 from "./art/84f96115-still.png"
import { NS } from "./i18n"

// 桌宠：站在输入框右上角。每次打开随机挑一只；工作时循环动，空闲时定格，
// 点击再单独动一遍。素材在 art/：抠掉背景、裁到实际底边（脚），定格的 PNG 和会动的 WebP 各一张。
type Mascot = {
  still: string
  anim: string
  w: number
  h: number
  durationMs: number
  /** 视觉大小微调（默认 1）。用于身形密实、按高度归一化后仍显大的桌宠。 */
  scale?: number
}

const MASCOTS: Mascot[] = [
  { still: still1, anim: anim1, w: 323, h: 364, durationMs: 9270 },
  { still: still2, anim: anim2, w: 391, h: 437, durationMs: 5000 },
  { still: still3, anim: anim3, w: 258, h: 174, durationMs: 2410, scale: 0.6 },
  { still: still4, anim: anim4, w: 409, h: 294, durationMs: 2810 },
  { still: still5, anim: anim5, w: 480, h: 285, durationMs: 5670 },
  { still: still6, anim: anim6, w: 285, h: 315, durationMs: 6990 },
]

// 视觉大小归一化：以狐狸的大小为准，所有桌宠站同一高度；对特别宽的身形限制最大
// 宽度（避免比其它明显更大），此时按宽度缩放。素材已裁到实际底边（脚），配合
// object-bottom 让脚严格贴在输入框顶边（地面）。
const TARGET_HEIGHT = 72
const MAX_WIDTH = 108

function displaySize(mascot: Mascot): { width: number; height: number } {
  let height = TARGET_HEIGHT
  let width = Math.round((mascot.w * TARGET_HEIGHT) / mascot.h)
  if (width > MAX_WIDTH) {
    height = Math.round((height * MAX_WIDTH) / width)
    width = MAX_WIDTH
  }
  const scale = mascot.scale ?? 1
  return { width: Math.round(width * scale), height: Math.round(height * scale) }
}

export function ComposerMascot({
  running = false,
  seed,
}: {
  /** 会话运行中 → 循环动。 */
  running?: boolean
  /** 换一只的种子（一般传会话 id）：变化时重新随机。 */
  seed?: string
}) {
  const _t = useT(NS)
  // 初始渲染先不选（避免 SSR/hydration 抖动），挂载后随机；seed 变化再随机一遍。
  const [index, setIndex] = React.useState<number | null>(null)
  React.useEffect(() => {
    setIndex(Math.floor(Math.random() * MASCOTS.length))
  }, [seed])

  // 点击单独播放一遍。
  const [playingOnce, setPlayingOnce] = React.useState(false)
  const onceTimerRef = React.useRef<number | undefined>(undefined)
  React.useEffect(
    () => () => {
      if (onceTimerRef.current) window.clearTimeout(onceTimerRef.current)
    },
    []
  )

  const animating = running || playingOnce

  // 每次从「定格」切到「动」时 +1，作为 <img> 的 key 强制重挂载，让 APNG 从头播。
  const [playToken, setPlayToken] = React.useState(0)
  const prevAnimatingRef = React.useRef(false)
  React.useEffect(() => {
    if (animating && !prevAnimatingRef.current) {
      setPlayToken((token) => token + 1)
    }
    prevAnimatingRef.current = animating
  }, [animating])

  if (index === null) {
    return null
  }
  const mascot = MASCOTS[index]!
  const { width, height } = displaySize(mascot)

  function handleClick() {
    // 运行中本就在循环动；空闲时点击播放一遍。
    if (running || playingOnce) return
    setPlayingOnce(true)
    onceTimerRef.current = window.setTimeout(() => {
      setPlayingOnce(false)
    }, mascot.durationMs)
  }

  return (
    <Hint label={_t("mascot.hint")} side="top">
      <button
        type="button"
        onClick={handleClick}
        aria-label={_t("mascot.aria")}
        className="pointer-events-auto block cursor-pointer select-none rounded-md border-0 bg-transparent p-0 outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
        style={{ width, height }}
      >
        <img
          key={animating ? `anim-${playToken}` : "still"}
          src={animating ? mascot.anim : mascot.still}
          width={width}
          height={height}
          alt=""
          draggable={false}
          className="size-full object-contain object-bottom"
        />
      </button>
    </Hint>
  )
}
