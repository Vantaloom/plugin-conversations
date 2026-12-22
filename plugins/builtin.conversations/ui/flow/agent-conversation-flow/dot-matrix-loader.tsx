"use client"

import type * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"

import { cn } from "@vantaloom/ui/lib/utils"

const dotMatrixLoaderVariants = cva("vtl-dot-matrix-loader", {
  variants: {
    size: {
      xs: "[--vtl-dot-size:3px] [--vtl-dot-gap:3px]",
      sm: "[--vtl-dot-size:3.5px] [--vtl-dot-gap:3.5px]",
      default: "[--vtl-dot-size:4px] [--vtl-dot-gap:4px]",
      lg: "[--vtl-dot-size:5px] [--vtl-dot-gap:5px]",
      xl: "[--vtl-dot-size:6px] [--vtl-dot-gap:6px]",
    },
    tone: {
      default: "text-current",
      muted: "text-muted-foreground",
      primary: "text-primary",
      inverse: "text-primary-foreground",
      destructive: "text-destructive",
    },
    variant: {
      pulse: "vtl-dot-matrix-loader-pulse",
      wave: "vtl-dot-matrix-loader-wave",
      orbit: "vtl-dot-matrix-loader-orbit",
      binary: "vtl-dot-matrix-loader-binary",
    },
  },
  defaultVariants: {
    size: "default",
    tone: "default",
    variant: "pulse",
  },
})

const DOT_COUNT = 9

const variantDelays = {
  pulse: [0, 90, 180, 270, 360, 450, 540, 630, 720],
  wave: [0, 80, 160, 80, 160, 240, 160, 240, 320],
  orbit: [0, 130, 260, 910, 1040, 390, 780, 650, 520],
  binary: [0, 210, 420, 630, 140, 350, 560, 70, 280],
} as const

function DotMatrixLoader({
  className,
  size,
  tone,
  variant,
  animated = true,
  speed = 1,
  style,
  "aria-label": ariaLabel = "Loading",
  ...props
}: React.ComponentProps<"span"> &
  VariantProps<typeof dotMatrixLoaderVariants> & {
    animated?: boolean
    speed?: number
  }) {
  const safeSpeed = Number.isFinite(speed) && speed > 0 ? speed : 1
  const duration = Math.round(1120 / safeSpeed)
  const delays = variantDelays[variant ?? "pulse"]

  return (
    <span
      role="status"
      aria-label={ariaLabel}
      data-animated={animated ? "true" : "false"}
      className={cn(dotMatrixLoaderVariants({ size, tone, variant }), className)}
      style={
        {
          "--vtl-dot-duration": `${duration}ms`,
          ...style,
        } as React.CSSProperties
      }
      {...props}
    >
      {Array.from({ length: DOT_COUNT }, (_, index) => (
        <span
          key={index}
          aria-hidden="true"
          className="vtl-dot-matrix-loader-dot"
          style={{ "--vtl-dot-delay": `${delays[index]}ms` } as React.CSSProperties}
        />
      ))}
    </span>
  )
}

export { DotMatrixLoader, dotMatrixLoaderVariants }
