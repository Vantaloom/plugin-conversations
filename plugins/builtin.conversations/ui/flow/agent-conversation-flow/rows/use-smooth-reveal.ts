import * as React from "react"

const REVEAL_TAU_STREAMING = 0.32
const REVEAL_TAU_ENDING = 0.12
const REVEAL_MIN_CPS = 90
const REVEAL_MAX_DT = 0.1

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  )
}

export function useSmoothReveal(target: string, streaming: boolean): string {
  const targetRef = React.useRef(target)
  const revealedRef = React.useRef(target.length)
  const streamingRef = React.useRef(streaming)
  const rafRef = React.useRef<number | null>(null)
  const lastTsRef = React.useRef(0)
  const reduceRef = React.useRef(false)
  const [count, setCount] = React.useState(target.length)
  const countRef = React.useRef(count)
  countRef.current = count
  streamingRef.current = streaming

  const stop = React.useCallback(() => {
    if (rafRef.current != null) {
      cancelAnimationFrame(rafRef.current)
      rafRef.current = null
    }
  }, [])

  const tick = React.useCallback((ts: number) => {
    const last = lastTsRef.current || ts
    let dt = (ts - last) / 1000
    lastTsRef.current = ts
    if (dt > REVEAL_MAX_DT) dt = REVEAL_MAX_DT
    if (dt < 0) dt = 0
    const full = targetRef.current.length
    const gap = full - revealedRef.current
    if (gap <= 0) {
      revealedRef.current = full
      rafRef.current = null
      return
    }
    const tau = streamingRef.current ? REVEAL_TAU_STREAMING : REVEAL_TAU_ENDING
    let advance = gap * (1 - Math.exp(-dt / tau))
    const floor = REVEAL_MIN_CPS * dt
    if (advance < floor) advance = floor
    revealedRef.current = Math.min(full, revealedRef.current + advance)
    const next = Math.floor(revealedRef.current)
    if (next !== countRef.current) {
      countRef.current = next
      setCount(next)
    }
    rafRef.current =
      revealedRef.current < full ? requestAnimationFrame(tick) : null
  }, [])

  const start = React.useCallback(() => {
    if (reduceRef.current || rafRef.current != null) return
    lastTsRef.current = 0
    rafRef.current = requestAnimationFrame(tick)
  }, [tick])

  React.useEffect(() => {
    reduceRef.current = prefersReducedMotion()
  }, [])

  React.useEffect(() => {
    const prev = targetRef.current
    targetRef.current = target
    const snapTo = (n: number) => {
      stop()
      revealedRef.current = n
      if (countRef.current !== n) {
        countRef.current = n
        setCount(n)
      }
    }
    if (reduceRef.current || !target.startsWith(prev)) {
      snapTo(target.length)
      return
    }
    if (revealedRef.current < target.length) start()
  }, [target, start, stop])

  React.useEffect(() => {
    if (!reduceRef.current && revealedRef.current < targetRef.current.length) {
      start()
    }
  }, [streaming, start])

  React.useEffect(() => stop, [stop])

  return target.slice(0, Math.min(count, target.length))
}
