import * as React from "react"
import { Loader2Icon } from "lucide-react"

import { shellOutputText, shellOutputAnchorOffset } from "@vantaloom/ui/lib/ansi"
import { cn } from "@vantaloom/ui/lib/utils"
import {
  mergeShellOutputPage,
  type ShellOutputBuffer,
  type ShellOutputReader,
  type ShellOutputReadOptions,
} from "./shell-output-window"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

export const ShellOutputContext = React.createContext<{
  reader?: ShellOutputReader
  memoryKey?: string
}>({})

export const ToolResultVisibilityContext = React.createContext(true)

type ReadingMemory = {
  buffer: ShellOutputBuffer | null
  top: number
  follow: boolean
}
const READING_MEMORY = new Map<string, ReadingMemory>()
const MEMORY_MAX_BYTES = 8 * 1024 * 1024

function rememberReading(key: string | undefined, memory: ReadingMemory) {
  if (!key) return
  READING_MEMORY.delete(key)
  READING_MEMORY.set(key, memory)
  let bytes = 0
  for (const value of READING_MEMORY.values())
    bytes += (value.buffer?.output.length ?? 0) * 2 + 256
  while (READING_MEMORY.size > 64 || bytes > MEMORY_MAX_BYTES) {
    const oldest = READING_MEMORY.keys().next().value as string | undefined
    if (!oldest) break
    bytes -= (READING_MEMORY.get(oldest)?.buffer?.output.length ?? 0) * 2 + 256
    READING_MEMORY.delete(oldest)
  }
}

type ShellOutputViewProps = {
  commandId?: string
  reader?: ShellOutputReader
  memoryKey?: string
  fallbackOutput?: string
  running: boolean
  failed?: boolean
  diagnostic?: string
  enabled?: boolean
  fill?: boolean
}

/** Shared by inline commands and picture-in-picture; folded rows do no log I/O. */
export function ShellOutputView(props: ShellOutputViewProps) {
  return (
    <ShellOutputWindow
      key={JSON.stringify([props.memoryKey, props.commandId, Boolean(props.reader)])}
      {...props}
    />
  )
}

function ShellOutputWindow({
  commandId,
  reader,
  memoryKey,
  fallbackOutput = "",
  running,
  failed = false,
  diagnostic: taskDiagnostic,
  enabled = true,
  fill = false,
}: ShellOutputViewProps) {
  const _t = useT(NS)
  // 同一行可能先读运行中的实时输出、跑完再读存档（commandId 不同、偏移体系不同）：记忆按两者一起区分。
  const readingKey = memoryKey && commandId ? `${memoryKey}|${commandId}` : memoryKey
  const remembered = React.useRef(
    reader && readingKey ? READING_MEMORY.get(readingKey) : undefined
  )
  const [buffer, setBuffer] = React.useState<ShellOutputBuffer | null>(
    () => remembered.current?.buffer ?? null
  )
  const [follow, setFollow] = React.useState(
    () => remembered.current?.follow ?? true
  )
  const [pending, setPending] = React.useState(false)
  const [error, setError] = React.useState<string | null>(null)
  const [retry, setRetry] = React.useState(0)
  const viewportRef = React.useRef<HTMLPreElement>(null)
  const readingTopRef = React.useRef(remembered.current?.top ?? 0)
  const ownScrollTopRef = React.useRef<number | null>(null)
  const bufferRef = React.useRef(buffer)
  const followRef = React.useRef(follow)
  const requestRef = React.useRef<AbortController | null>(null)
  const requestOwnerRef = React.useRef<"poll" | "manual">("poll")
  const lastRequestRef = React.useRef<{
    direction: "latest" | "append" | "prepend"
    options: ShellOutputReadOptions
  }>({ direction: "latest", options: {} })
  const prependAnchor = React.useRef<{
    offset: number
    relativeTop: number
  } | null>(null)
  const restoreTop = React.useRef(remembered.current?.top)
  const enabledRef = React.useRef(enabled)
  enabledRef.current = enabled
  bufferRef.current = buffer
  followRef.current = follow

  const remember = React.useCallback(() => {
    // A historical/readonly row uses its captured event text. It must not
    // restore or overwrite a live reader's later output under the same key.
    if (!reader) return
    if (enabledRef.current && viewportRef.current) readingTopRef.current = viewportRef.current.scrollTop
    rememberReading(readingKey, {
      buffer: bufferRef.current,
      top: readingTopRef.current,
      follow: followRef.current,
    })
  }, [reader, readingKey])
  React.useLayoutEffect(() => () => remember(), [remember])

  const cancelRequest = React.useCallback(() => {
    const active = requestRef.current
    if (!active) return
    requestRef.current = null
    active.abort()
    // The cancelled request's finally no longer owns requestRef. Release its
    // loading state here so pausing reading never disables the manual controls.
    setPending(false)
  }, [])

  const load = React.useCallback(
    async (
      direction: "latest" | "append" | "prepend",
      options: ShellOutputReadOptions = {},
      manual = false
    ) => {
      if (!enabled || !reader || !commandId) return false
      if (requestRef.current) {
        // A manual read (older / latest / retry) preempts a background poll.
        if (!manual || requestOwnerRef.current !== "poll") return false
        cancelRequest()
      }
      const controller = new AbortController()
      requestRef.current = controller
      requestOwnerRef.current = manual ? "manual" : "poll"
      lastRequestRef.current = { direction, options }
      const timeout = window.setTimeout(() => controller.abort(), 12000)
      // Background polls stay silent; only the first read and manual reads
      // show loading and lock the controls.
      if (manual || !bufferRef.current) setPending(true)
      try {
        const page = await reader(commandId, {
          limit: 64 * 1024,
          ...options,
          signal: controller.signal,
        })
        if (controller.signal.aborted) return false
        const previous = bufferRef.current
        // An unreadable log may still come with the in-memory tail. Show that
        // tail unless real log pages are already on screen: they can't be
        // replaced by an unpageable tail.
        if (page.outputError && (previous?.pageable || !page.source)) throw new Error(page.outputError)
        const next = mergeShellOutputPage(previous, page, direction)
        const node = viewportRef.current
        if (direction === "prepend" && previous && node) {
          const retainedIndex = next.pages.indexOf(previous.pages[0]!)
          const text = node.firstChild
          if (retainedIndex >= 0 && text?.nodeType === Node.TEXT_NODE) {
            const range = document.createRange()
            range.setStart(text, 0)
            range.collapse(true)
            prependAnchor.current = {
              offset: shellOutputAnchorOffset(
                next.pages
                  .slice(0, retainedIndex)
                  .map((item) => item.output)
                  .join(""),
                next.pages.slice(retainedIndex).map((item) => item.output).join("")
              ),
              relativeTop:
                range.getBoundingClientRect().top -
                node.getBoundingClientRect().top,
            }
          }
        }
        bufferRef.current = next
        setBuffer(next)
        setError(page.outputError ?? null)
        return !page.outputError
      } catch (cause) {
        if (!controller.signal.aborted || requestRef.current === controller) {
          setError(
            controller.signal.aborted
              ? _t("shell.timeoutRetry")
              : cause instanceof Error
                ? cause.message
                : _t("shell.errorRetry")
          )
        }
        return false
      } finally {
        window.clearTimeout(timeout)
        if (requestRef.current === controller) {
          requestRef.current = null
          setPending(false)
        }
      }
    },
    [enabled, reader, commandId, cancelRequest]
  )

  React.useEffect(() => {
    if (!enabled || !reader || !commandId || (!follow && bufferRef.current))
      return
    let cancelled = false
    let timer: number | undefined
    const poll = async () => {
      const current = bufferRef.current
      const direction = current?.pageable ? "append" : "latest"
      const ok = await load(
        direction,
        current?.pageable ? { after: current.end } : {}
      )
      if (cancelled) return
      if (!ok || running || bufferRef.current?.hasMore) {
        timer = window.setTimeout(
          poll,
          !ok ? 4000 : bufferRef.current?.hasMore ? 250 : 1500
        )
      }
    }
    void poll()
    return () => {
      cancelled = true
      if (timer) window.clearTimeout(timer)
      if (requestOwnerRef.current === "poll") {
        cancelRequest()
      }
    }
  }, [enabled, reader, commandId, follow, running, load, retry, cancelRequest])

  React.useEffect(
    () => () => cancelRequest(),
    [enabled, reader, commandId, cancelRequest]
  )

  const output = React.useMemo(
    () => shellOutputText(buffer?.output ?? fallbackOutput),
    [buffer?.output, fallbackOutput]
  )
  const diagnostic = React.useMemo(
    () =>
      shellOutputText(
        taskDiagnostic ||
          buffer?.diagnostic ||
          (failed && buffer && !output ? fallbackOutput : "")
      ),
    [taskDiagnostic, buffer, failed, output, fallbackOutput]
  )
  const setReadingTop = React.useCallback((node: HTMLPreElement, top: number) => {
    node.scrollTop = top
    ownScrollTopRef.current = node.scrollTop
    readingTopRef.current = node.scrollTop
  }, [])
  React.useLayoutEffect(() => {
    const node = viewportRef.current
    if (!enabled || !node) {
      restoreTop.current = readingTopRef.current
      remember()
      return
    }
    if (prependAnchor.current) {
      const previous = prependAnchor.current
      const text = node.firstChild
      if (text?.nodeType === Node.TEXT_NODE) {
        const range = document.createRange()
        range.setStart(text, Math.min(previous.offset, text.textContent?.length ?? 0))
        range.collapse(true)
        // Measure the retained text, not the net scrollHeight: a full window
        // can prepend one page while trimming an equally tall newer page.
        // Starting from the current scrollTop also respects browser anchoring.
        const relativeTop =
          range.getBoundingClientRect().top - node.getBoundingClientRect().top
        setReadingTop(node, node.scrollTop + relativeTop - previous.relativeTop)
      }
      prependAnchor.current = null
    } else if (followRef.current) {
      // Following wins over a position saved while folded; drop it so a later
      // re-render (e.g. the command finishing) can't jump back to it.
      restoreTop.current = undefined
      setReadingTop(node, node.scrollHeight)
    } else if (restoreTop.current !== undefined) {
      setReadingTop(node, restoreTop.current)
      restoreTop.current = undefined
    }
    remember()
  }, [enabled, output, running, remember, setReadingTop])

  React.useLayoutEffect(() => {
    const node = viewportRef.current
    if (!enabled || !node) return
    const observer = new ResizeObserver(() => {
      if (followRef.current) setReadingTop(node, node.scrollHeight)
      remember()
    })
    observer.observe(node)
    return () => observer.disconnect()
  }, [enabled, remember, setReadingTop])

  const onScroll = React.useCallback(() => {
    if (!enabled || !viewportRef.current) return
    const node = viewportRef.current
    const ownTop = ownScrollTopRef.current
    ownScrollTopRef.current = null
    // A layout scroll is our own echo. In particular, catching up multiple
    // pages must not pause itself just because the current page hasMore.
    if (ownTop !== null && Math.abs(node.scrollTop - ownTop) < 1) {
      remember()
      return
    }
    const next =
      node.scrollHeight - node.scrollTop - node.clientHeight < 24 &&
      !bufferRef.current?.hasMore
    followRef.current = next
    setFollow(next)
    remember()
  }, [enabled, remember])

  const latest = React.useCallback(async () => {
    if (requestRef.current && requestOwnerRef.current === "manual") return
    followRef.current = true
    if (await load("latest", {}, true)) {
      if (viewportRef.current)
        setReadingTop(viewportRef.current, viewportRef.current.scrollHeight)
    }
    setFollow(true)
    setRetry((value) => value + 1)
  }, [load, setReadingTop])

  return (
    <div
      className={cn("relative flex min-h-0 flex-col", fill && "h-full flex-1")}
      data-shell-output-state={
        error
          ? "error"
          : pending && !buffer
            ? "loading"
            : output || diagnostic
              ? "output"
              : running
                ? "empty-running"
                : "empty-completed"
      }
    >
      {reader && commandId ? (
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-3 px-2 py-1 text-micro text-muted-foreground">
          {buffer?.pageable && buffer.hasEarlier ? (
            <button
              type="button"
              disabled={pending}
              className="min-h-[26px] hover:text-foreground disabled:opacity-50"
              onClick={() => {
                followRef.current = false
                setFollow(false)
                void load("prepend", { before: buffer.start }, true)
              }}
            >
              {_t("shell.loadEarlier")}</button>
          ) : (
            <span>
              {buffer && !buffer.pageable && buffer.hasEarlier
                ? _t("shell.tailOnly")
                : _t("shell.title")}
            </span>
          )}
          {!follow || buffer?.hasMore ? (
            <button
              type="button"
              disabled={pending}
              className="min-h-[26px] hover:text-foreground disabled:opacity-50"
              onClick={() => void latest()}
            >
              {!follow ? _t("shell.pausedJumpLatest") : _t("shell.viewLatest")}
            </button>
          ) : (
            <span>
              {pending ? _t("shell.reading") : running ? _t("shell.liveFollow") : _t("shell.ended")}
            </span>
          )}
        </div>
      ) : null}
      {error ? (
        <div
          role="status"
          className="flex shrink-0 items-center justify-between gap-2 px-2 py-1 text-caption text-destructive"
        >
          <span>{buffer ? _t("shell.staleError", { error }) : error}</span>
          <button
            type="button"
            disabled={pending}
            onClick={() => {
              const previous = lastRequestRef.current
              void load(previous.direction, previous.options, true)
            }}
            className="min-h-[26px] shrink-0 underline"
          >
            {_t("action.retry")}</button>
        </div>
      ) : null}
      {diagnostic ? (
        <div role="status" data-shell-diagnostic className="shrink-0 whitespace-pre-wrap px-2 py-1 text-caption text-destructive">
          {diagnostic}
        </div>
      ) : null}
      <pre
        ref={viewportRef}
        onScroll={onScroll}
        className={cn(
          "vtl-shell-output",
          fill && "min-h-0 flex-1 overflow-auto px-3 py-2"
        )}
        data-live={running ? "true" : undefined}
      >
        {output ||
          (pending && !buffer ? (
            <span className="inline-flex items-center gap-1">
              <Loader2Icon className="size-3 animate-spin" />
              {_t("shell.loading")}</span>
          ) : error ? (
            ""
          ) : running ? (
            _t("shell.runningEmpty")
          ) : (
            _t("shell.endedEmpty")
          ))}
      </pre>
    </div>
  )
}
