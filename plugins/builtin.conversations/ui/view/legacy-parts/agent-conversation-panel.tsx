// 对话舞台骨架（对话视图 内部拼装层）：
//   · 对话流参数只经 `flow` 透传给 `CONVERSATION_SEAMS.flow`；
//   · 输入框参数只经 `composer` 透传给 `CONVERSATION_SEAMS.composer`（不传 `composer` = 只读会话，对话流铺到底）；
//   · 本层只负责两块缝的上下叠放、底部高度测量（ResizeObserver → flow.bottomInset 与渐变遮罩）、回到底部按钮与流式 tps 速率计。

import * as React from "react"
import { ArrowDownIcon } from "lucide-react"

import type {
  AgentInputComposerProps,
  AgentInputComposerSubmitPayload,
} from "../../modules/composer/api"
import type {
  AgentConversationFlowEvent,
  AgentConversationFlowHandle,
  AgentConversationFlowProps,
} from "../../modules/conversation-flow/api"
import { CONVERSATION_SEAMS } from "../../modules/conversation/extension-points"
import { cn } from "@vantaloom/ui/lib/utils"
import { Seam } from "@vantaloom/workbench-kernel"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../i18n"

// 对话流与输入框的阅读限宽。flow 内层基类的 max-w 经 tailwind-merge 被这里的后到者覆盖。
const FLOW_MAX_WIDTH_CLASS = "max-w-[42.5rem]"
const NO_EVENTS: readonly AgentConversationFlowEvent[] = []

// 流式输出的 token 估算（tps 计数用）：CJK ≈ 1 字/token，其余 ≈ 4 字符/token。
function estimateStreamTokens(text: string): number {
  let cjk = 0
  let other = 0
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) >= 0x2e80) cjk++
    else other++
  }
  return cjk + Math.round(other / 4)
}

export type AgentConversationPanelHandle = {
  scrollToEvent: (eventId: string) => void
  /** 跳到某一轮，让它落在阅读线上（时间轴用，见 conversation-flow 的 reading-line.ts）。 */
  scrollToReading: (eventId: string) => void
  /** 按用户滚动的方式滚对话流（盖在对话上的浮层把滚轮转过来）。 */
  scrollBy: (dy: number) => void
  scrollToBottom: () => void
}

export type ConversationStageFlowProps = Omit<
  AgentConversationFlowProps,
  "ref" | "className" | "bottomInset" | "contentClassName" | "labels" | "onAtBottomChange"
>

export type ConversationStageComposerProps = Omit<
  AgentInputComposerProps,
  "className" | "minRows" | "maxRows" | "submitOnEnter" | "statusIndicator" | "labels"
>

export type AgentConversationPanelProps = {
  /** 对话流缝（CONVERSATION_SEAMS.flow）的参数。 */
  flow: ConversationStageFlowProps
  /** 输入框缝（CONVERSATION_SEAMS.composer）的参数；省略时为只读会话（不画底部渐变、停靠卡与输入框）。 */
  composer?: ConversationStageComposerProps
  /** 输入框实例键（草稿切换 / 回退写回时重新挂载输入框）。 */
  composerInstanceKey?: string
  /** 输入框上方独立停靠面板（CONVERSATION_SLOTS.composerDock）。 */
  composerDockPanel?: React.ReactNode
  /** 盖在对话流上的浮层（CONVERSATION_SLOTS.flowOverlay，如时间轴）。 */
  flowOverlay?: React.ReactNode
  /** 对话流在右边给浮层让出一条（类名 vtl-flow-overlay-gutter）。 */
  flowGutter?: boolean
}

export const AgentConversationPanel = React.forwardRef<
  AgentConversationPanelHandle,
  AgentConversationPanelProps
>(function AgentConversationPanel(
  {
    flow,
    composer,
    composerInstanceKey,
    composerDockPanel,
    flowOverlay,
    flowGutter = false,
  },
  handleRef
) {
  const _t = useT(NS)
  const composerDockRef = React.useRef<HTMLDivElement>(null)
  const composerCoreRef = React.useRef<HTMLDivElement>(null)
  const flowHandleRef = React.useRef<AgentConversationFlowHandle>(null)
  const [composerDockHeight, setComposerDockHeight] = React.useState(168)
  const [composerCoreHeight, setComposerCoreHeight] = React.useState(168)
  const [atBottom, setAtBottom] = React.useState(true)

  const hideComposer = !composer
  const events = flow.events ?? NO_EVENTS
  const running = Boolean(flow.running)

  // ── 实时 tps（输出 token/秒）——运行中显示在模型按钮左边。
  const [tps, setTps] = React.useState<number | null>(null)
  const [tpsTick, setTpsTick] = React.useState(0)
  const tpsRef = React.useRef<{
    base: number
    lastId?: string
    lastLen: number
    samples: Array<{ t: number; total: number }>
  }>({ base: 0, lastLen: 0, samples: [] })

  React.useEffect(() => {
    if (!running) return undefined
    const id = window.setInterval(() => setTpsTick((n) => n + 1), 1000)
    return () => window.clearInterval(id)
  }, [running])

  React.useEffect(() => {
    if (!running) {
      tpsRef.current = { base: 0, lastLen: 0, samples: [] }
      setTps(null)
      return
    }
    let streaming: (typeof events)[number] | undefined
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i]!
      if (
        event.isStreaming &&
        (event.kind === "assistant" || event.kind === "done" || event.kind === "thought")
      ) {
        streaming = event
        break
      }
    }
    const state = tpsRef.current
    if (streaming && streaming.id !== state.lastId) {
      state.base += state.lastLen
      state.lastId = streaming.id
      state.lastLen = 0
    }
    if (streaming) {
      const len = estimateStreamTokens(`${streaming.title ?? ""}${streaming.detail ?? ""}`)
      state.lastLen = Math.max(state.lastLen, len)
    }
    const total = state.base + state.lastLen
    const now = Date.now()
    state.samples.push({ t: now, total })
    while (state.samples.length > 0 && now - state.samples[0]!.t > 5000) {
      state.samples.shift()
    }
    const first = state.samples[0]
    if (first && now - first.t >= 800) {
      const rate = ((total - first.total) / (now - first.t)) * 1000
      setTps(Math.max(0, Math.round(rate)))
    }
  }, [events, running, tpsTick])

  React.useImperativeHandle(
    handleRef,
    () => ({
      scrollToEvent: (eventId: string) => {
        if (eventId) flowHandleRef.current?.scrollToEvent(eventId)
      },
      scrollToReading: (eventId: string) => {
        if (eventId) flowHandleRef.current?.scrollToReading(eventId)
      },
      scrollBy: (dy: number) => {
        flowHandleRef.current?.scrollBy(dy)
      },
      scrollToBottom: () => {
        flowHandleRef.current?.scrollToBottom()
      },
    }),
    []
  )

  React.useLayoutEffect(() => {
    const composerDock = composerDockRef.current
    const composerCore = composerCoreRef.current
    if (!composerDock || !composerCore) return undefined

    function updateComposerDockHeight() {
      setComposerDockHeight(Math.ceil(composerDock!.getBoundingClientRect().height))
      setComposerCoreHeight(Math.ceil(composerCore!.getBoundingClientRect().height))
    }

    updateComposerDockHeight()
    const observer = new ResizeObserver(updateComposerDockHeight)
    observer.observe(composerDock)
    observer.observe(composerCore)
    return () => observer.disconnect()
  }, [hideComposer])

  const dockSpace = hideComposer ? 0 : composerDockHeight

  const flowLabels = React.useMemo(
    () => ({
      recall: _t("flow.recall"),
      branch: _t("flow.branch"),
      copy: _t("flow.copyPrompt"),
      copyReply: _t("flow.copy"),
      more: _t("flow.more"),
      expand: _t("flow.expand"),
      collapse: _t("flow.collapse"),
      completed: _t("flow.done"),
      thinking: _t("flow.running"),
    }),
    [_t]
  )

  const composerLabels = React.useMemo(
    () => ({
      placeholder: _t("composer.placeholder"),
      mode: _t("composer.mode"),
      model: _t("composer.model"),
      attach: _t("composer.addContext"),
      removeChip: _t("composer.removeContext"),
      removeAttachment: _t("composer.removeAttachment"),
      contextUsage: _t("composer.contextUsage"),
      contextUsed: _t("composer.used"),
      contextTokenSummary: _t("composer.usedRatio"),
      contextWindowUnknown: _t("composer.windowUnknown"),
      contextUsedOnly: _t("composer.usedOnly"),
      toolCalls: _t("composer.inputTokens"),
      userMessages: _t("composer.outputTokens"),
      otherContext: _t("composer.completedTurns"),
      compressContext: _t("composer.compact"),
      compressPrecise: _t("composer.exact"),
      compressExtreme: _t("composer.effortMax"),
      send: _t("composer.send"),
      stop: _t("composer.stop"),
    }),
    [_t]
  )

  function handleSubmit(payload: AgentInputComposerSubmitPayload) {
    const trimmedValue = payload.value.trim()
    const hasAttachments = (payload.attachments?.length ?? 0) > 0
    if (!trimmedValue && !hasAttachments) {
      return false
    }
    return composer?.onSubmit?.({
      value: trimmedValue,
      modelId: composer.hideComposerOptions
        ? (payload.modelId ?? composer.modelId)
        : payload.modelId,
      permissionModeId: payload.permissionModeId ?? composer.permissionModeId,
      effort: payload.effort,
      attachments: payload.attachments,
    })
  }

  return (
    <section className="vtl-agent-conversation-panel relative flex size-full min-h-0 min-w-0 flex-col overflow-hidden bg-transparent">
      <Seam<AgentConversationFlowProps>
        id={CONVERSATION_SEAMS.flow}
        props={{
          ...flow,
          events: flow.events ?? [],
          ref: flowHandleRef,
          className: flowGutter ? "vtl-flow-overlay-gutter" : undefined,
          bottomInset: dockSpace + 16,
          contentClassName: FLOW_MAX_WIDTH_CLASS,
          onAtBottomChange: setAtBottom,
          labels: flowLabels,
        }}
      />
      {events.length === 0 &&
      !running &&
      !flow.hasEarlier &&
      !flow.loadingEarlier &&
      !flow.hasMore &&
      !flow.loadingLater ? (
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-x-0 top-0 z-10 flex items-center justify-center"
          style={{ bottom: dockSpace + 8 }}
        >
          <EmptyState />
        </div>
      ) : null}
      {flowOverlay ? (
        <div
          className="pointer-events-none absolute inset-x-0 top-0 z-20"
          style={{ bottom: dockSpace + 8 }}
        >
          {flowOverlay}
        </div>
      ) : null}
      <button
        type="button"
        aria-label={_t("flow.scrollBottom")}
        onClick={() => flowHandleRef.current?.scrollToBottom()}
        style={{ bottom: dockSpace + 12 }}
        className={cn(
          "pointer-events-auto absolute left-1/2 z-30 -translate-x-1/2 flex size-9 items-center justify-center rounded-full border bg-popover text-popover-foreground shadow-raised transition-opacity hover:bg-muted active:bg-muted",
          atBottom && "pointer-events-none opacity-0"
        )}
      >
        <ArrowDownIcon className="size-4" />
      </button>
      {composer ? (
        <>
          <div
            aria-hidden
            style={{
              height: composerCoreHeight + 56,
              background:
                "linear-gradient(to top, var(--background) 0%, var(--background) calc(100% - 40px), transparent 100%)",
            }}
            className="vtl-agent-composer-fade pointer-events-none absolute inset-x-0 bottom-0 z-10"
          />
          <div
            ref={composerDockRef}
            className="pointer-events-none absolute inset-x-0 bottom-0 z-20 flex justify-center px-4 pb-4"
          >
            <div
              className={cn(
                "vtl-agent-composer-dock pointer-events-auto relative w-full",
                FLOW_MAX_WIDTH_CLASS
              )}
            >
              {/* 输入框右上角的小人（z-10）、审批卡和提问卡（z-20）、输入框的命令菜单（z-30）在同一个层叠上下文里排：
                  卡片挡住小人，菜单盖住卡片。所以这一层和输入框自己都不能带 z。 */}
              <div>{composerDockPanel}</div>
              <div ref={composerCoreRef} className="relative w-full">
                <Seam<AgentInputComposerProps>
                  key={composerInstanceKey}
                  id={CONVERSATION_SEAMS.composer}
                  props={{
                    ...composer,
                    className: "relative w-full",
                    submitOnEnter: true,
                    minRows: 1,
                    maxRows: 8,
                    statusIndicator:
                      running && tps !== null ? (
                        <Hint label={_t("flow.speedHint")} side="top">
                          <span className="shrink-0 text-caption tabular-nums text-muted-foreground/70">
                            {tps} tps
                          </span>
                        </Hint>
                      ) : undefined,
                    labels: composerLabels,
                    onSubmit: handleSubmit,
                  }}
                />
              </div>
            </div>
          </div>
        </>
      ) : null}
    </section>
  )
})
