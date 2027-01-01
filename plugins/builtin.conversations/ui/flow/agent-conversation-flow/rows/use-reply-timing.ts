import * as React from "react"

type ReplyTiming = {
  id: string
  targetAt: number
  revealedAt?: number
  streamEndedAt?: number
}

async function report({ id, targetAt, revealedAt, streamEndedAt }: ReplyTiming) {
  let event: string | undefined
  if (globalThis.crypto?.subtle) {
    try {
      // Same short SHA-256 as the host's reply_final_write record.
      const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(id))
      event = Array.from(new Uint8Array(digest, 0, 8), (byte) =>
        byte.toString(16).padStart(2, "0")
      ).join("")
    } catch {
      // A restricted WebView can still report timings without an identifier.
    }
  }
  console.info("[conversation-timing]", { event, targetAt, revealedAt, streamEndedAt })
}

// The reveal can catch up well before the streaming flag clears. Remember
// the latest React commit for each, then report just once per streamed row.
export function useReplyTiming(id: string, target: string, streaming: boolean, revealing: boolean) {
  const current = React.useRef<ReplyTiming | null>(null)
  React.useLayoutEffect(() => {
    if (current.current?.id !== id) current.current = null
    if (current.current) {
      current.current.targetAt = Date.now()
      current.current.revealedAt = undefined
    }
  }, [id, target])
  React.useLayoutEffect(() => {
    if (streaming && !current.current) current.current = { id, targetAt: Date.now() }
    const timing = current.current
    if (!timing) return
    if (!revealing) timing.revealedAt ??= Date.now()
    if (!streaming) timing.streamEndedAt ??= Date.now()
    if (timing.revealedAt !== undefined && timing.streamEndedAt !== undefined) {
      current.current = null
      void report(timing)
    }
  }, [id, target, streaming, revealing])
}
