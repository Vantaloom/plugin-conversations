import * as React from "react"

import { CheckIcon, ChevronDownIcon } from "lucide-react"
import { Slot } from "@vantaloom/workbench-kernel"

import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"

// ⚠️ 刻意的模块循环引用（groups ⇄ dispatcher）：RoundGroupLine
// 递归渲染 <ConversationEvent>，而 dispatcher 的 roundgroup 分支又渲染
// 本文件的组件。ES module 循环引用在这里是合法且安全的——import 是 live binding，
// 双方都只在【渲染期】（函数组件调用时）解引用对方，绝不在模块求值期（顶层）
// 读取，因此不存在 TDZ/undefined 风险；TypeScript 与 bundler（Next/webpack）
// 均支持。依赖方向定死为 groups → dispatcher，勿在两文件的模块顶层互相取值。
import { formatRoundDuration, isRunningToolEvent } from "../helpers"
import { FadeText } from "./fade-text"
import { PathAwareTitle } from "../path-title-view"
import { useRowOpen } from "../../../modules/conversation-flow/row-open-state"
import { ToolInterruptionBadge } from "./tool-interruption"
import { ToolRunElapsed } from "./tool-run-elapsed"
import {
  reflectionPassed,
  toolLineState,
} from "../helpers/reflection-phase"
import { FlowLineButton } from "./flow-line"
import { ToolResultVisibilityContext } from "../shell-output"
import { ConversationEvent } from "./dispatcher"
import { FlowIdentityContext, FlowNestedContext } from "../identity"
import {
  getEventRowKey,
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  type AgentConversationFlowLabels,
  type AgentDeliverableContext,
} from "../types"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../../i18n"
import { FLOW_SLOTS, type RoundHeadContext } from "../../../modules/conversation-flow/extension-points"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { PanelLoadingState } from "@vantaloom/plugin-sdk/shared/loading-state"

export const LazyRoundLoaderContext = React.createContext<((roundId: string) => void) | undefined>(undefined)

/** 组里一行的高度（按块渲染时没挂上的块按它留位）。 */
const GROUP_LINE_PX = 26

/** 带上原来的下标（行 key 要用）。 */
function indexed<T>(items: readonly T[]): { child: T; index: number }[] {
  return items.map((child, index) => ({ child, index }))
}

// A whole completed round's mid-work, folded into one muted "工作了 Xm Ys"
// header. 2026-12-01 照参考图重做：箭头在最左（展开朝下、收起朝右），文字从 24px 起；
// 展开后左边一条细竖线从箭头尖下面一直画到内容底，里面的条目与标题文字左对齐、一条一行
// （26px 行高、同一种灰），尺寸见 conversation.css 的 .vtl-agent-round。
// Auto-collapsed: a finished turn shows just this header + the final report below it. The inner work — often a large pile of
// thinking / tools / intermediate reports — mounts LAZILY only after the first
// expand (everOpenedRef), so long conversations render cheap; once opened it
// stays mounted so re-expand is instant and the height animates. A little
// bottom padding leaves the "稍微隔一点点距离" gap before the final report.
function RoundGroupLine({
  event,
  labels,
  deliverable,
  onOpenFile,
  onBranchAssistantMessage,
  onRetry,
  onContinue,
}: {
  event: AgentConversationFlowEvent
  labels?: AgentConversationFlowLabels
  deliverable?: AgentDeliverableContext
  onOpenFile?: (file: AgentConversationFlowFile) => void
  onBranchAssistantMessage?: (event: AgentConversationFlowEvent) => void
  onRetry?: (event: AgentConversationFlowEvent) => void
  onContinue?: () => void
}) {
  const _t = useT(NS)
  // 同 ToolCallGroupLine：展开态归容器保管，行的卸载/重挂不再清空它。恢复出
  // 来就是展开态时，下面的 everOpenedRef 在同一次渲染里先被置真再被读，懒挂载
  // 逻辑照旧成立。
  const [open, setOpen] = useRowOpen(event.id)
  const parentVisible = React.useContext(ToolResultVisibilityContext)
  const requestLazyRound = React.useContext(LazyRoundLoaderContext)
  const everOpenedRef = React.useRef(false)
  if (open) {
    everOpenedRef.current = true
  }
  const children = event.groupedEvents ?? []
  const needsLazyLoad = Boolean(event.lazyRoundId && (event.lazyPending ?? event.groupedEvents === undefined))
  React.useEffect(() => {
    if (open && needsLazyLoad && event.lazyRoundId) {
      requestLazyRound?.(event.lazyRoundId)
    }
  }, [open, needsLazyLoad, event.lazyRoundId, requestLazyRound])
  // 正在跑的那一轮（helpers 的 buildLiveRound）：收起时标题是最新活动「正在读取 a.tsx」（泛光）；展开时是
  // 「工作中 Xm Ys」，里面实时长出工具调用与中间汇报，滚动区贴底跟随（往上翻了就不拽回去）。
  const live = Boolean(event.liveRound)
  const detached = Boolean(event.statusDetached)
  const roundHeadContext = React.useMemo<RoundHeadContext>(() => ({ event, live }), [event, live])
  const contentRef = React.useRef<HTMLDivElement>(null)
  const stickRef = React.useRef(true)
  React.useLayoutEffect(() => {
    const el = contentRef.current
    if (!live || !open || !el) return
    if (stickRef.current) el.scrollTop = el.scrollHeight
  })
  React.useEffect(() => {
    const el = contentRef.current
    if (!live || !open || !el || typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(() => {
      if (stickRef.current) el.scrollTop = el.scrollHeight
    })
    for (const child of Array.from(el.children)) observer.observe(child)
    return () => observer.disconnect()
  }, [live, open, everOpenedRef.current])

  // ── 组里滚动时：上 / 下还有内容的那一头真渐隐（mask，不贴渐变图）；中间汇报的小头像停在顶上 / 底下 ──
  // 头像不再挂在各自那一行里，而是组统一画在左边一列（量出每句话第一行的位置）：每个都是 position: sticky，
  // 第 i 个停在顶上 i 格、底下 (n-1-i) 格——滚出上边的依次叠在顶上，滚出下边的依次叠在底下，上下各还有几句
  // 一眼可数；点一下滚到那句话。组不够长不滚动时，sticky 不起作用，头像就在各自那句话旁边。
  const identity = React.useContext(FlowIdentityContext)
  const rowsRef = React.useRef<HTMLDivElement>(null)
  // from：来信行的发件会话 id（画对方的头像）；它自己说的话没有 from。
  const [markers, setMarkers] = React.useState<Array<{ id: string; top: number; from?: string }>>([])
  const [clip, setClip] = React.useState({ top: false, bottom: false })
  const updateClip = React.useCallback(() => {
    const el = contentRef.current
    if (!el) return
    const next = { top: el.scrollTop > 1, bottom: el.scrollHeight - el.scrollTop - el.clientHeight > 1 }
    setClip((prev) => (prev.top === next.top && prev.bottom === next.bottom ? prev : next))
  }, [])
  React.useLayoutEffect(() => {
    const host = rowsRef.current
    if (!host || !open) return
    const measure = () => {
      updateClip()
      if (!identity) return
      const base = host.getBoundingClientRect().top
      const next = Array.from(host.querySelectorAll<HTMLElement>(".vtl-msg-in-round")).map((row) => ({
        id: row.parentElement?.dataset.flowEventId ?? "",
        top: Math.round(row.getBoundingClientRect().top - base),
        from: row.dataset.markerFrom || undefined,
      }))
      setMarkers((prev) =>
        prev.length === next.length &&
        prev.every((m, i) => m.id === next[i]!.id && m.top === next[i]!.top && m.from === next[i]!.from)
          ? prev
          : next
      )
    }
    measure()
    if (typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(measure)
    observer.observe(host)
    // 滚动区自己变高变矮（窗口缩放、上限变了）也要重算哪一头还有内容。
    if (contentRef.current) observer.observe(contentRef.current)
    return () => observer.disconnect()
  }, [open, identity, children, updateClip])

  const jumpTo = (top: number) => {
    const el = contentRef.current
    if (!el) return
    stickRef.current = false
    el.scrollTo({ top: Math.max(0, top - 4), behavior: "smooth" })
  }

  return (
    <article
      className="vtl-agent-event-row vtl-agent-round"
      data-kind="roundgroup"
      data-open={open ? "true" : "false"}
      data-live={live ? "" : undefined}
    >
      <div className="vtl-agent-round-head-row">
      <Hint label={open ? (labels?.collapse ?? _t("action.collapse")) : (labels?.expand ?? _t("action.expand"))} side="top">
        <button
          type="button"
          className="vtl-agent-round-head"
          onClick={() => setOpen(!open)}
          aria-expanded={open}
        >
          <ChevronDownIcon aria-hidden />
          {live ? (
            open && !detached ? (
              <span className="truncate">
                {event.liveActivity ?? _t("phase.working")} <LiveElapsed startedAt={event.liveStartedAt} />
              </span>
            ) : (
              <FadeText className="vtl-agent-round-live">
                <span className="vtl-shiny-text">{event.liveActivity ?? _t("thinking.live")}</span>
              </FadeText>
            )
          ) : (
            <span className="truncate">{detached ? _t("round.process") : event.title}</span>
          )}
        </button>
      </Hint>
      <Slot<RoundHeadContext> id={FLOW_SLOTS.roundHeadInline} context={roundHeadContext} />
      </div>
      <Slot<RoundHeadContext> id={FLOW_SLOTS.roundHeadBelow} context={roundHeadContext} />
      <div
        className={cn(
          "grid overflow-hidden transition-[grid-template-rows,opacity] duration-250 ease-smooth-out",
          open ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0"
        )}
      >
        <div className="min-h-0 overflow-hidden">
          {everOpenedRef.current ? (
            <div
              ref={contentRef}
              className="vtl-agent-round-content"
              data-scroll-root=""
              data-clip-top={clip.top ? "" : undefined}
              data-clip-bottom={clip.bottom ? "" : undefined}
              onScroll={(e) => {
                const el = e.currentTarget
                stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8
                updateClip()
              }}
            >
              <div ref={rowsRef} className="vtl-agent-round-rows">
              {identity && markers.length > 0 ? (
                <div className="vtl-agent-round-markers">
                  {markers.map((marker, index) => {
                    const previous = index > 0 ? markers[index - 1]!.top + MARKER_OFFSET + MARKER_SIZE : 0
                    return (
                      <Hint key={marker.id || index} label={marker.from ? _t("action.jumpToMail") : _t("action.jumpToMessage")} side="right">
                        <button
                          type="button"
                          className="vtl-msg-marker"
                          aria-label={marker.from ? _t("action.jumpToMail") : _t("action.jumpToMessage")}
                          data-from={marker.from ? "" : undefined}
                          style={{
                            marginTop: marker.top + MARKER_OFFSET - previous,
                            top: index * MARKER_STEP,
                            bottom: (markers.length - 1 - index) * MARKER_STEP,
                          }}
                          onClick={() => jumpTo(marker.top)}
                        >
                          {marker.from
                            ? identity.renderPeerAvatar(marker.from, { size: 12 })
                            : identity.renderAvatar({ size: 12 })}
                        </button>
                      </Hint>
                    )
                  })}
                </div>
              ) : null}
              <FlowNestedContext.Provider value="round">
              <ToolResultVisibilityContext.Provider value={parentVisible && open}>
              {children.length > 0 && (
              <ChunkedRows items={indexed(children)} rowEstimate={GROUP_LINE_PX} render={({ child, index }) => (
                // 见 ToolCallGroupLine 里同样的透明壳说明。
                <div
                  key={getEventRowKey(child, index)}
                  className="contents"
                  data-flow-event-id={child.id}
                >
                <ConversationEvent
                  event={child}
                  autoOpen={false}
                  labels={labels}
                  deliverable={deliverable}
                  onOpenFile={onOpenFile}
                  onBranchAssistantMessage={onBranchAssistantMessage}
                  onRetry={onRetry}
                  onContinue={onContinue}
                />
                </div>
              )} />
              )}
              {(event.lazyLoading || needsLazyLoad) && (
                <PanelLoadingState compact delayMs={30} label={_t("phase.working")} />
              )}
              </ToolResultVisibilityContext.Provider>
              </FlowNestedContext.Provider>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </article>
  )
}

// 竖线上的定位点：16px 的圆（12px 头像 + 一圈底色挖断竖线），中心对准那句话的第一行字（正文行高 22.4，
// 第一行中心在这句话顶下约 11px ⇒ 往下 3px）；停在顶上 / 底下时相邻两个错开 12px（叠一点，省地方）。
const MARKER_SIZE = 16
const MARKER_OFFSET = 3
const MARKER_STEP = 12

// 单独占一行的「工作中 12s / 工作了 2m」：排版插件把它从过程组标题上挪开时才有（round-layout.ts）。
function RoundStatusLine({ event }: { event: AgentConversationFlowEvent }) {
  const _t = useT(NS)
  return (
    <article className="vtl-agent-event-row" data-kind="roundstatus" data-live={event.liveRound ? "" : undefined}>
      <div className="vtl-agent-round-status">
        {event.liveRound ? (
          <>
            <span className="vtl-shiny-text">{event.liveActivity ?? _t("phase.working")}</span> <LiveElapsed startedAt={event.liveStartedAt} />
          </>
        ) : (
          event.title
        )}
      </div>
    </article>
  )
}

// 「工作中 Xm Ys」：从这一轮开始的那一刻起每秒走一格。
function LiveElapsed({ startedAt }: { startedAt?: number }) {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  if (!startedAt) return null
  return <>{formatRoundDuration(Math.max(0, now - startedAt)) || "0s"}</>
}

function ExpandableEventLine({
  event,
  autoOpen,
  trailing,
  children,
}: {
  event: AgentConversationFlowEvent
  autoOpen: boolean
  /** 行尾自己能点的东西（见 FlowLineButton.trailing）。 */
  trailing?: React.ReactNode
  children: React.ReactNode
}) {
  // 还在跑：动词发光。是否可展开则要看**这一行现在有没有东西可看**——
  //
  // 原来的规则是「running ⇒ 一律不可展开」，理由写的是「内容尚未产生，展开
  // 只会给一个空盒」。这个前提对读文件之类的一次性调用成立，对命令**不成立**：
  // 后端有一整条实时进度链路（shellProgressInterval 每 2s 把输出尾部推成新
  // 帧），命令卡片里连「跟随最新输出」的滚动逻辑都写好了——可那条链路的产物
  // 谁也看不到，因为行被硬锁在收起态，直到命令结束才让点开。跑十分钟的构建/
  // 下载期间，用户面对的只有一行转圈的字。
  //
  // 所以判据换成「有没有内容」：有实时输出就能展开、能跟着看；真没有内容
  // （刚发出的调用）仍然锁住，展开一个空盒确实没有意义。
  const tl = useTranslateLabel()
  const running = isRunningToolEvent(event)
  // 命令行的整条状态（vantaloom_mail 第 8 期，#139）：运行中整条银色泛光、出错整条红，
  // 正常结束恢复原样。只给命令（有 shellMeta 的行）；别的工具照旧只让动词发光。
  // L75：危险反思中的调用（任何工具）整条黄，反思后取消整条红，放行的回到平常并在末尾加一个勾。
  const lineState = toolLineState(event, running)
  const _tl = useT(NS)
  const hasLiveContent =
    Boolean(event.detail?.trim()) || Boolean(event.files?.length) || Boolean(event.shellMeta?.command?.trim())
  // 本次挂载期间跑过的行不再吃 autoOpen 的自动展开。旧写法用
  // `if (running) setOpen(false)` 达到同样效果，代价是把它写死进了状态里；
  // 这里只改**默认值**，不写用户选择——写回等于替用户做了一个他没做过的
  // 收起决定，而且会把他真正的选择一起抹掉。缺了这一档，跑完的阅读行（尾部
  // 阅读串 autoOpen 恒真）会一条条自己弹开，流里就是一片抖动。
  const [ranHere, setRanHere] = React.useState(false)
  React.useEffect(() => {
    if (running) {
      setRanHere(true)
    }
  }, [running])
  // autoOpen 作为**默认值**下传（用户没碰过这一行就跟着它走），而不是像旧写法
  // 那样用 effect 把它同步进本地 state——那会在每次 autoOpen 变化时覆盖掉用户
  // 亲手展开的选择，而且行一卸载就全丢。
  const [openChoice, setOpen] = useRowOpen(
    event.id,
    autoOpen && !running && !ranHere
  )
  // 运行中且确实无内容可看 → 显示层压制成收起（不写回状态，用户的选择留着）。
  // 有实时内容时不压制：展开就能看着日志一行行长出来。
  const collapsedWhileEmpty = running && !hasLiveContent
  const open = openChoice && !collapsedWhileEmpty
  const parentVisible = React.useContext(ToolResultVisibilityContext)
  const contentRef = React.useRef<HTMLDivElement>(null)

  React.useEffect(() => {
    if (!open || (!autoOpen && !running) || !contentRef.current) {
      return
    }
    // 命令卡片里滚动的是输出块本身（卡片不裁切）；其余工具结果仍滚外层容器。
    // ShellToolResultView owns output-follow intent and the user's reading position.
    if (contentRef.current.querySelector(".vtl-shell-output")) return
    const scroller = contentRef.current.querySelector<HTMLElement>(".vtl-agent-tool-result")
    if (scroller) {
      scroller.scrollTop = scroller.scrollHeight
    }
  }, [autoOpen, children, event.detail, event.files?.length, open, running])

  return (
    <>
      <FlowLineButton
        data-line-state={lineState}
        expandable={!collapsedWhileEmpty}
        open={open}
        onToggle={() => setOpen(!open)}
        aria-disabled={collapsedWhileEmpty || undefined}
        trailing={trailing}
      >
        <span className={cn(running && !lineState && event.toolPhase !== "approving" && "vtl-shiny-text")}>
          {event.actionLabel ? tl(event.actionLabel, NS) : null}
        </span>
        <PathAwareTitle title={event.title} />
        {reflectionPassed(event) ? (
          <Hint label={_tl("reflection.passed")} side="top">
            {/* 包一层 inline-flex：预设样式让 svg 是 block，直接放在这行文字里会自己掉到下一行、被行高裁掉一半（12-17 真机）。 */}
            <span className="ml-1.5 inline-flex shrink-0 items-center text-muted-foreground">
              <CheckIcon aria-label={_tl("reflection.passed")} className="size-3.5" />
            </span>
          </Hint>
        ) : null}
        <ToolInterruptionBadge event={event} />
        {/* sleep 有自己的「已等待 X/N 秒」倒计时（下方），不叠加通用已跑时长。 */}
        {event.shellMeta?.kind !== "sleep" ? (
          <ToolRunElapsed
            running={running}
            phase={event.toolPhase}
            startedAtMs={event.shellMeta?.startedAtMs || event.startedAtMs}
          />
        ) : null}
        {event.shellMeta?.kind === "sleep" && event.shellMeta?.totalMs ? (
          <SleepWaitProgress
            totalMs={event.shellMeta.totalMs}
            startedAtMs={event.shellMeta.startedAtMs}
            running={
              // sleep 是阻塞等待，事件级 status 就是真值。旧写法优先读
              // shellMeta.status，而完成帧曾不带 ShellMeta——pending 帧的
              // "running" 永久残留，已完成的等待行晚挂载时从 0 重放整段
              // 计数动画（马后炮）。事件级终态在此优先，存量脏数据也归静。
              event.status === "running" || event.isStreaming === true
            }
          />
        ) : null}
      </FlowLineButton>
      <div
        className={cn(
          "grid overflow-hidden transition-[grid-template-rows,opacity,transform] duration-250 ease-smooth-out",
          open
            ? "translate-y-0 grid-rows-[1fr] opacity-100"
            : "-translate-y-1 grid-rows-[0fr] opacity-0"
        )}
      >
        <div ref={contentRef} className="min-h-0 overflow-hidden">
          <ToolResultVisibilityContext.Provider value={parentVisible && open}>
            {children}
          </ToolResultVisibilityContext.Provider>
        </div>
      </div>
    </>
  )
}

// SleepWaitProgress renders a live "，已等待 X/N 秒" counter for a running
// `sleep` tool entry. 计数锚定后端携带的真实等待起点 startedAtMs（与真实
// 等待同步：晚挂载/事件晚到时从 now-startedAt 的真实已过时长起步，绝不从
// 0 重放）；老事件没有该字段时退回挂载时刻。Settles to N/N when done.
function SleepWaitProgress({
  totalMs,
  startedAtMs,
  running,
}: {
  totalMs: number
  startedAtMs?: number
  running: boolean
}) {
  const _t = useT(NS)
  const totalSec = Math.max(1, Math.ceil(totalMs / 1000))
  const mountedAtRef = React.useRef<number>(Date.now())
  const anchor = startedAtMs ?? mountedAtRef.current
  const readElapsed = React.useCallback(
    () =>
      Math.min(totalSec, Math.max(0, Math.floor((Date.now() - anchor) / 1000))),
    [anchor, totalSec]
  )
  const [elapsedSec, setElapsedSec] = React.useState(readElapsed)
  React.useEffect(() => {
    if (!running) {
      setElapsedSec(totalSec)
      return
    }
    setElapsedSec(readElapsed())
    const id = window.setInterval(() => {
      setElapsedSec(readElapsed())
    }, 250)
    return () => window.clearInterval(id)
  }, [running, totalSec, readElapsed])
  const shown = running ? elapsedSec : totalSec
  return (
    <span className="text-muted-foreground">
      {_t("wait.prefix")} {shown}/{totalSec}  {_t("wait.secSuffix")}</span>
  )
}

export { RoundGroupLine, RoundStatusLine, ExpandableEventLine }
