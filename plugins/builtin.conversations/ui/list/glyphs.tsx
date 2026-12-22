"use client"

// 「会话」「工程」的左轨图标和智能体的小图标。

import * as React from "react"
import { cn } from "@vantaloom/ui/lib/utils"
import type { StatefulGlyphProps } from "@vantaloom/plugin-sdk/shared/sidebar-icons"

const HOUSE_CONTOUR =
  "M11.26 3.75a1.12 1.12 0 0 1 1.48 0l8.06 7.12a.62.62 0 0 1-.41 1.08H18.4v6.95a1.85 1.85 0 0 1-1.85 1.85h-9.1A1.85 1.85 0 0 1 5.6 18.9v-6.95H3.61a.62.62 0 0 1-.41-1.08l8.06-7.12Z"

const FOLDER_CONTOUR =
  "M3.5 7.2A1.8 1.8 0 0 1 5.3 5.4h3.95a1.4 1.4 0 0 1 1.1.53l1.35 1.67h7a1.8 1.8 0 0 1 1.8 1.8v8.3a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8V7.2Z"

export function RailHomeGlyph({
  active = false,
  className,
}: StatefulGlyphProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cn("size-[18px] shrink-0", className)}
    >
      <path
        d={HOUSE_CONTOUR}
        fill={active ? "currentColor" : "none"}
        stroke="currentColor"
        strokeWidth={active ? 0.55 : 1.75}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}

export function RailProjectFolderGlyph({
  active = false,
  className,
}: StatefulGlyphProps) {
  const maskId = React.useId()
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cn("size-[18px] shrink-0", className)}
    >
      {active ? (
        <>
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path d="M3.5 9.8h17" stroke="black" strokeWidth={1.5} />
            </mask>
          </defs>
          <path
            d={FOLDER_CONTOUR}
            fill="currentColor"
            stroke="currentColor"
            strokeWidth={0.45}
            strokeLinejoin="round"
            mask={`url(#${maskId})`}
          />
        </>
      ) : (
        <path
          d={FOLDER_CONTOUR}
          stroke="currentColor"
          strokeWidth={1.75}
          strokeLinejoin="round"
        />
      )}
    </svg>
  )
}

/** 自定义智能体：2×2 四个圆（会话面板标题行、会话行小标、筛选项共用）。 */
export function AgentsGlyph({ className }: { className?: string }) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      aria-hidden="true"
      className={cn("size-[18px] shrink-0", className)}
    >
      <circle cx="7.25" cy="7.25" r="3.25" />
      <circle cx="16.75" cy="7.25" r="3.25" />
      <circle cx="7.25" cy="16.75" r="3.25" />
      <circle cx="16.75" cy="16.75" r="3.25" />
    </svg>
  )
}
