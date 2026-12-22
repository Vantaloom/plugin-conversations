// 交互视图（#260）：汇报嵌套生成选了「交互」形态时的渲染。
//
// 模型写的 HTML / CSS / JS 跑在 sandbox="allow-scripts"（无同源）的 iframe 里：拿不到宿主的
// 存储、cookie 与接口；CSP 只放行 https / wss（本机运行时是 http://127.0.0.1，够不着）。
// 它能做的就是画、算、联网取公开数据，以及通过桥：
//   · vantaloom.ask(text)     —— 把一句追问**填进输入框**（用户自己按发送，绝不自动发出）
//   · vantaloom.openLink(url) —— 只放行 https，交给宿主的外链确认
//
// 「出错不打乱布局」：沙箱里的报错全部被接住、报给这里，只在角上亮一个小标记，点开才看
// 详情；流式期间只显示占位，写完才挂沙箱（不渲染半截页面）；画不出来就一行弱提示。
// 规范见 docs/interactive-view-spec.md。

import * as React from "react"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { AlertTriangleIcon, MousePointerClickIcon, RotateCcwIcon } from "lucide-react"

import { cn } from "@vantaloom/ui/lib/utils"

import {
  buildInteractiveDocument,
  clampInteractiveHeight,
  interactiveRenderable,
  isInteractiveSource,
  parseInteractiveSource,
  readInteractiveMessage,
  type InteractiveTheme,
} from "./interactive-view-model"
import type { AgentConversationFlowEvent } from "../../modules/conversation-flow/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

/** 宿主主题 → 沙箱变量（名字是对模型的契约）。 */
const THEME_MAP: Array<[string, string]> = [
  ["--vt-bg", "--background"],
  ["--vt-fg", "--foreground"],
  ["--vt-surface", "--card"],
  ["--vt-muted", "--muted"],
  ["--vt-muted-fg", "--muted-foreground"],
  ["--vt-border", "--border"],
  ["--vt-accent", "--primary"],
  ["--vt-accent-fg", "--primary-foreground"],
  ["--vt-danger", "--destructive"],
  ["--vt-ok", "--success"],
  ["--vt-warn", "--warning"],
  ["--vt-radius", "--radius"],
  ["--vt-ch1", "--ch1"],
  ["--vt-ch2", "--ch2"],
  ["--vt-ch3", "--ch3"],
  ["--vt-ch4", "--ch4"],
  ["--vt-ch5", "--ch5"],
  ["--vt-ch6", "--ch6"],
  ["--vt-ch7", "--ch7"],
  ["--vt-ch8", "--ch8"],
]

function readHostTheme(): InteractiveTheme {
  if (typeof window === "undefined") return { dark: false, vars: {}, fontFamily: "" }
  const root = document.documentElement
  const style = window.getComputedStyle(root)
  const vars: Record<string, string> = {}
  for (const [target, source] of THEME_MAP) {
    const value = style.getPropertyValue(source).trim()
    if (value) vars[target] = value
  }
  return {
    dark: root.classList.contains("dark"),
    vars,
    fontFamily: window.getComputedStyle(document.body).fontFamily,
  }
}

type SandboxError = { kind: string; message: string }

/** 交互视图里要宿主做的事：「问问这个」填进输入框、打开链接。缺哪个，桥上那条消息就忽略。 */
interface InteractiveViewHost {
  fillComposer?: (text: string) => void
  openUrl?: (url: string) => void
}

/** 事件 payload 里模型写的那段内容（字段名沿用旧后端的 `vtl`；新后端定了再改）。 */
function interactiveSourceOf(event: AgentConversationFlowEvent): string {
  const raw = (event.payload as { vtl?: unknown } | undefined)?.vtl
  return typeof raw === "string" ? raw : ""
}

/** kind:"view" 且内容以 `@interactive` 开头（规范见 docs/interactive-view-spec.md）。 */
function isInteractiveViewEvent(event: AgentConversationFlowEvent): boolean {
  return event.kind === "view" && isInteractiveSource(interactiveSourceOf(event))
}

function InteractiveViewRow({
  event,
  source,
  host,
}: {
  event: AgentConversationFlowEvent
  source: string
  host?: InteractiveViewHost
}): React.ReactElement {
  const _t = useT(NS)
  const view = React.useMemo(() => parseInteractiveSource(source), [source])
  const streaming = Boolean(event.isStreaming) || event.status === "running"
  const title = view.title || _t("label.interactiveView")

  if (streaming) {
    return (
      <div className="vtl-flow-view">
        <div
          className="flex items-center gap-2 rounded-xl border border-dashed border-border/70 px-3 py-3 text-label text-muted-foreground"
          style={{ minHeight: Math.min(view.height, 160) }}
        >
          <MousePointerClickIcon className="size-4 shrink-0" aria-hidden />
          <strong className="vtl-shiny-text font-medium">{view.placeholder || _t("view.generating", { title })}</strong>
        </div>
      </div>
    )
  }
  if (!interactiveRenderable(view)) {
    // 没东西可画（被截断在 HTML 之前 / 模型只写了个头）：一行弱提示，不占地方、不刷红。
    return (
      <div className="vtl-flow-view">
        <p className="text-caption text-muted-foreground">「{title}{_t("view.incomplete")}</p>
      </div>
    )
  }
  return <InteractiveSandbox view={view} title={title} host={host} />
}

function InteractiveSandbox({
  view,
  title,
  host,
}: {
  view: ReturnType<typeof parseInteractiveSource>
  title: string
  host?: InteractiveViewHost
}): React.ReactElement {
  const _t = useT(NS)
  const iframeRef = React.useRef<HTMLIFrameElement>(null)
  const [runKey, setRunKey] = React.useState(0)
  // 频道名：每个实例、每次重新运行各不相同（真正的把关是「消息来源必须是这个 iframe」）。
  const instanceId = React.useId()
  const channel = `vt-${instanceId}-${runKey}`
  const [height, setHeight] = React.useState(() => clampInteractiveHeight(view.height))
  const [errors, setErrors] = React.useState<SandboxError[]>([])
  const [showErrors, setShowErrors] = React.useState(false)
  const doc = React.useMemo(
    () => buildInteractiveDocument(view, readHostTheme(), channel),
    [view, channel]
  )

  React.useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!iframeRef.current || event.source !== iframeRef.current.contentWindow) return
      const message = readInteractiveMessage(event.data, channel)
      if (!message) return
      switch (message.type) {
        case "height":
          setHeight(clampInteractiveHeight(message.value))
          break
        case "ask":
          host?.fillComposer?.(message.text)
          break
        case "open":
          host?.openUrl?.(message.url)
          break
        case "error":
          // 同一条报错只记一次（循环里反复抛的同一个错会刷屏）。
          setErrors((current) =>
            current.length >= 20 || current.some((item) => item.message === message.message)
              ? current
              : [...current, { kind: message.kind, message: message.message }]
          )
          break
      }
    }
    window.addEventListener("message", onMessage)
    return () => window.removeEventListener("message", onMessage)
  }, [channel, host])

  const rerun = () => {
    setErrors([])
    setShowErrors(false)
    setRunKey((key) => key + 1)
  }

  return (
    <div className="vtl-flow-view group/interactive relative">
      <div className="mb-1 flex min-h-6 items-center gap-2">
        <span className="min-w-0 flex-1 truncate text-caption text-muted-foreground">{title}</span>
        {errors.length > 0 ? (
          <Hint label={_t("view.scriptError")} side="top">
            <button
              type="button"
              onClick={() => setShowErrors((open) => !open)}
              className="flex items-center gap-1 rounded-full px-1.5 py-0.5 text-caption text-warning-ink transition-colors duration-150 hover:bg-muted"
            >
              <AlertTriangleIcon className="size-3" aria-hidden />
              {_t("view.scriptErrorPrefix")} {errors.length}
            </button>
          </Hint>
        ) : null}
        <Hint label={_t("view.rerun")} side="top">
          <button
            type="button"
            onClick={rerun}
            className="rounded-md p-1 text-muted-foreground opacity-0 transition-opacity duration-150 group-hover/interactive:opacity-100 hover:text-foreground focus-visible:opacity-100"
            aria-label={_t("view.rerun")}
          >
            <RotateCcwIcon className="size-3.5" />
          </button>
        </Hint>
      </div>
      {showErrors && errors.length > 0 ? (
        <ul className="mb-1.5 max-h-28 overflow-y-auto rounded-lg bg-muted/60 px-2.5 py-1.5 text-caption text-muted-foreground">
          {errors.map((error, index) => (
            <Hint key={index} label={error.message} side="top">
              <li className={cn("truncate", index > 0 && "mt-0.5")}>
                {error.message || _t("view.noDetails")}
              </li>
            </Hint>
          ))}
        </ul>
      ) : null}
      <iframe
        key={runKey}
        ref={iframeRef}
        /* hint-allow: iframe-a11y */
        title={title}
        srcDoc={doc}
        // 只有脚本：没有同源（拿不到宿主存储 / cookie / 接口）、不能弹窗、不能导航顶层、不能提交表单。
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        className="block w-full rounded-lg border-0 bg-transparent"
        style={{ height }}
      />
    </div>
  )
}

export { InteractiveViewRow, interactiveSourceOf, isInteractiveViewEvent }
