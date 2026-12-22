import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"
import { MESSAGES } from "./i18n"

// 会话头像（2026-12-01 用户从 docs/research/bot-avatars-2026-12 里挑定：纯几何、对称，不画脸；「阶梯」没要）。
// 每个会话按 id 各算一个形状、一个色相（11 × 12 种组合），同一个会话永远是同一个头像。
// 只用两种颜色：浅一档的「底」(.s) 与饱和的「芯」(.c)，都从色相 --h 推出来，深浅两套主题各推一遍
// （app/avatar.css）。形状画在 24×24 的格子里，显示时裁掉四边各 1 格，小尺寸下更饱满。

interface AvatarShape {
  id: string
  name: string
  body: React.ReactNode
}

const SHAPES: AvatarShape[] = [
  {
    id: "ring-core",
    name: MESSAGES.zh["glyph.ringCore"],
    body: (
      <>
        <circle className="s" cx="12" cy="12" r="9.5" />
        <circle className="c" cx="12" cy="12" r="4" />
      </>
    ),
  },
  {
    id: "square-diamond",
    name: MESSAGES.zh["glyph.diamond"],
    body: (
      <>
        <rect className="s" x="3" y="3" width="18" height="18" rx="4.5" />
        <path className="c r" d="M12 6.4 17.6 12 12 17.6 6.4 12z" />
      </>
    ),
  },
  {
    id: "triangle-core",
    name: MESSAGES.zh["glyph.triCore"],
    body: (
      <>
        <path className="s r" d="M12 4 20.6 19.6H3.4z" />
        <circle className="c" cx="12" cy="14.3" r="3" />
      </>
    ),
  },
  {
    id: "hex",
    name: MESSAGES.zh["glyph.hex"],
    body: (
      <>
        <path className="s r" d="M12 2.6 20.1 7.3v9.4L12 21.4 3.9 16.7V7.3z" />
        <path className="c r" d="M16.4 12 14.2 15.8H9.8L7.6 12l2.2-3.8h4.4z" />
      </>
    ),
  },
  {
    id: "lens",
    name: MESSAGES.zh["glyph.doubleCircle"],
    body: (
      <>
        <circle className="s" cx="8.6" cy="12" r="6.4" />
        <circle className="s" cx="15.4" cy="12" r="6.4" />
        <path className="c" d="M12 6.45A6.4 6.4 0 0 1 12 17.55 6.4 6.4 0 0 1 12 6.45z" />
      </>
    ),
  },
  {
    id: "clover",
    name: MESSAGES.zh["glyph.fourLeaf"],
    body: (
      <>
        <circle className="s" cx="12" cy="7.3" r="4.7" />
        <circle className="s" cx="16.7" cy="12" r="4.7" />
        <circle className="s" cx="12" cy="16.7" r="4.7" />
        <circle className="s" cx="7.3" cy="12" r="4.7" />
        <circle className="c" cx="12" cy="12" r="3" />
      </>
    ),
  },
  {
    id: "arch",
    name: MESSAGES.zh["glyph.archCore"],
    body: (
      <>
        <path
          className="s"
          d="M3.5 19V12a8.5 8.5 0 0 1 17 0v7a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 19z"
        />
        <circle className="c" cx="12" cy="12" r="3.6" />
      </>
    ),
  },
  {
    id: "octagram",
    name: MESSAGES.zh["glyph.octaStar"],
    body: (
      <>
        <rect className="s" x="5.5" y="5.5" width="13" height="13" rx="1.6" />
        <rect className="s" x="5.5" y="5.5" width="13" height="13" rx="1.6" transform="rotate(45 12 12)" />
        <circle className="c" cx="12" cy="12" r="3" />
      </>
    ),
  },
  {
    id: "halves",
    name: MESSAGES.zh["glyph.twinSemi"],
    body: (
      <>
        <path className="c" d="M3 11a9 9 0 0 1 18 0z" />
        <path className="s" d="M3 13a9 9 0 0 0 18 0z" />
      </>
    ),
  },
  {
    id: "checker",
    name: MESSAGES.zh["glyph.checker"],
    body: (
      <>
        <rect className="c" x="3.5" y="3.5" width="8" height="8" rx="2.2" />
        <rect className="s" x="12.5" y="3.5" width="8" height="8" rx="2.2" />
        <rect className="s" x="3.5" y="12.5" width="8" height="8" rx="2.2" />
        <rect className="c" x="12.5" y="12.5" width="8" height="8" rx="2.2" />
      </>
    ),
  },
  {
    id: "gems",
    name: MESSAGES.zh["glyph.triDiamond"],
    body: (
      <>
        <path className="s r" d="M6.2 7.8 10.4 12 6.2 16.2 2 12z" />
        <path className="s r" d="M17.8 7.8 22 12l-4.2 4.2-4.2-4.2z" />
        <path className="c r" d="M12 5.4 18.6 12 12 18.6 5.4 12z" />
      </>
    ),
  },
]

/** 色相（oklch 的 h）。避开 90–130：黄绿在深色主题下压暗会发闷。 */
const HUES = [230, 285, 25, 195, 340, 165, 55, 260, 310, 140, 5, 80]

function hash(text: string, seed: number): number {
  let h = 2166136261 ^ seed
  for (const ch of text) {
    h ^= ch.codePointAt(0)!
    h = Math.imul(h, 16777619)
  }
  return h >>> 0
}

export interface ConversationAvatarSpec {
  shape: AvatarShape
  hue: number
}

/** 会话 id → 头像（形状与色相是两个独立的散列，互不牵连）。 */
export function conversationAvatarSpec(conversationId: string): ConversationAvatarSpec {
  return {
    shape: SHAPES[hash(conversationId, 1) % SHAPES.length]!,
    hue: HUES[hash(conversationId, 7) % HUES.length]!,
  }
}

export function ConversationAvatar({
  conversationId,
  size = 24,
  animate = false,
  className,
}: {
  conversationId: string
  size?: number
  /** 等待动画（还没开口时）：每种形状各自一种动法，见 app/avatar.css。 */
  animate?: boolean
  className?: string
}) {
  const { shape, hue } = conversationAvatarSpec(conversationId)
  return (
    <svg
      className={cn("vtl-avatar", className)}
      viewBox="1 1 22 22"
      width={size}
      height={size}
      style={{ "--h": hue } as React.CSSProperties}
      aria-hidden
      data-shape={shape.id}
      data-animate={animate ? "" : undefined}
    >
      {shape.body}
    </svg>
  )
}
