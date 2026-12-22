import * as React from "react"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

import {
  htmlHasMathHint,
  renderHtmlViewMath,
} from "./html-view-math"
import { KATEX_INLINE_CSS } from "./katex-inline-css"

// ── HtmlView：自由 HTML 汇报（沙箱 iframe）──
//
// 唯一的消费者是汇报卡（report-card.tsx 渲染 kind:"report" 事件）。
//
// srcdoc 沙箱 iframe：仅 allow-scripts（绝不 allow-same-origin —— srcdoc 会
// 继承父源，等于把整个应用 DOM 交给插件 HTML）；CSP 锁死一切外部资源（脚本/
// 样式仅内联，图片仅 data:/blob:）——网络外泄面收敛到零，表单/弹窗一并禁用。
// 链接点击在沙箱内拦截、经 postMessage 交宿主打开（open-url 语义）；高度由
// 内容自报（ResizeObserver → postMessage），上限内自适应、超限内滚。主题：
// 宿主读 documentElement 的主题 CSS 变量快照注入 :root，MutationObserver 监
// 听主题切换重建 srcdoc——报告随明暗/jelly 即时换肤。预设组件类库
// （.card/.grid2/.stat/.badge/...）供外部插件的 HtmlView 使用；0.15.29 原生
// 汇报卡经 kitCss 参数换用去边框的 REPORT_KIT_CSS（report-card 组件），沙箱
// 机制两边共用。

export const HTMLVIEW_MAX_CHARS = 262144
export const HTMLVIEW_MIN_HEIGHT = 48
// 上限刻意压低（0.14.25 用户反馈减半）：汇报卡不该独占整个视口，超高内容在
// iframe 内部滚动（srcdoc 里注入了与应用一致的细滚动条样式，见 KIT_CSS 头部）。
export const HTMLVIEW_MAX_HEIGHT = 800
export const HTMLVIEW_DEFAULT_MAX_HEIGHT = 430
const HTMLVIEW_INITIAL_HEIGHT = 160

// 注入 srcdoc 的主题变量：语义 token 全套 + 品牌色（在场才注入）+ 字体/圆角。
// 运行时从 documentElement 计算样式读取——任何主题都拿到真实生效值。
const HTMLVIEW_THEME_VARS = [
  "--background",
  "--foreground",
  "--card",
  "--card-foreground",
  "--popover",
  "--popover-foreground",
  "--primary",
  "--primary-foreground",
  "--secondary",
  "--secondary-foreground",
  "--muted",
  "--muted-foreground",
  "--accent",
  "--accent-foreground",
  "--destructive",
  "--border",
  "--ring",
  "--color-sky-teal",
  "--color-vivid-violet",
  "--color-hot-pink",
  "--font-family-sans",
  "--font-family-mono",
  "--radius",
  // jelly 玻璃面一族（0.16.28）：汇报卡在极光背景上也要玻璃化——srcdoc body
  // 本就 transparent，宿主背景透进来，卡片/遮罩类拿这批变量对齐宿主观感。
  // 其他主题下它们同样有值（:root 有全套定义），注入无副作用。
  "--surface-card",
  "--surface-card-foreground",
  "--surface-card-border",
  "--surface-card-radius",
  "--overlay-background",
  "--overlay-backdrop-filter",
]

// 预设组件类库（工具描述教学的另一半）。fallback 值兜住变量缺席的极端情况；
// light-dark() 依赖 themeCss 里写入的 color-scheme。
const HTMLVIEW_KIT_CSS = [
  `*{box-sizing:border-box}html,body{margin:0;padding:0}`,
  // 统一细滚动条（逐字镜像 app/tokens.css 的全局滚动条）：超过
  // maxHeight 后内容在 iframe 内滚动，不能露出 UA 默认的粗滚动条。10px 轨道
  // + 3px 透明边 + content-box 裁剪 = 4px 圆角细 thumb 贴边。
  `*{scrollbar-color:var(--border,rgba(0,0,0,.18)) transparent;scrollbar-width:thin}`,
  `*::-webkit-scrollbar{width:10px;height:10px}`,
  `*::-webkit-scrollbar-track,*::-webkit-scrollbar-corner{background:transparent}`,
  `*::-webkit-scrollbar-thumb{background-color:var(--border,rgba(0,0,0,.18));border:3px solid transparent;border-radius:9999px;background-clip:content-box}`,
  `body{font-family:var(--font-family-sans,system-ui,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif);font-size:13px;line-height:1.65;color:var(--foreground,#18181b);background:transparent;-webkit-font-smoothing:antialiased;padding:2px 2px 6px}`,
  `h1{font-size:16px}h2{font-size:14.5px}h3{font-size:13.5px}`,
  `h1,h2,h3{font-weight:600;line-height:1.35;margin:0 0 8px}`,
  `:is(p,ul,ol,table,pre,.card,.grid2,.grid3,details)+:is(h1,h2,h3){margin-top:14px}`,
  `p{margin:0 0 8px}`,
  `a{color:var(--primary,#0075ff);text-decoration:none}a:hover{text-decoration:underline}`,
  `code{font-family:var(--font-family-mono,ui-monospace,SFMono-Regular,Consolas,monospace);font-size:12px;background:var(--muted,rgba(0,0,0,.05));border-radius:4px;padding:1px 4px}`,
  `pre{background:var(--muted,rgba(0,0,0,.04));border:1px solid var(--border,rgba(0,0,0,.1));border-radius:8px;padding:10px 12px;overflow-x:auto;margin:0 0 8px}`,
  `pre code{background:none;padding:0}`,
  `table{width:100%;border-collapse:collapse;font-size:12.5px;margin:0 0 8px}`,
  `th{text-align:left;font-weight:500;color:var(--muted-foreground,#71717a);border-bottom:1px solid var(--border,rgba(0,0,0,.1));padding:5px 8px}`,
  `td{border-bottom:1px solid var(--border,rgba(0,0,0,.08));padding:5px 8px}`,
  `tr:last-child td{border-bottom:none}`,
  `hr,.divider{border:none;border-top:1px solid var(--border,rgba(0,0,0,.1));margin:10px 0}`,
  `ul,ol{margin:0 0 8px;padding-left:20px}li{margin:2px 0}`,
  `img{max-width:100%;border-radius:8px}`,
  `blockquote{border-left:3px solid var(--border,rgba(0,0,0,.15));margin:0 0 8px;padding:2px 0 2px 10px;color:var(--muted-foreground,#71717a)}`,
  `.muted{color:var(--muted-foreground,#71717a)}.small{font-size:11.5px}`,
  `.card{background:var(--card,rgba(0,0,0,.02));border:1px solid var(--border,rgba(0,0,0,.1));border-radius:10px;padding:12px 14px;margin:0 0 8px;min-width:0}`,
  `.row{display:flex;flex-wrap:wrap;gap:8px;align-items:center}`,
  `.grid2{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:8px;margin:0 0 8px}`,
  `.grid3{display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:8px;margin:0 0 8px}`,
  `.stat{background:var(--card,rgba(0,0,0,.02));border:1px solid var(--border,rgba(0,0,0,.1));border-radius:10px;padding:10px 12px;min-width:0}`,
  `.stat b{display:block;font-size:20px;font-weight:600;line-height:1.25;font-variant-numeric:tabular-nums}`,
  `.stat span{display:block;margin-top:1px;font-size:11.5px;color:var(--muted-foreground,#71717a)}`,
  `.badge{display:inline-flex;align-items:center;gap:4px;border-radius:999px;padding:1px 8px;font-size:11px;line-height:1.6;background:var(--muted,rgba(0,0,0,.05));color:var(--muted-foreground,#52525b);border:1px solid var(--border,rgba(0,0,0,.08))}`,
  `.badge.ok{background:rgba(16,185,129,.13);color:light-dark(#047857,#34d399);border-color:rgba(16,185,129,.25)}`,
  `.badge.warn{background:rgba(245,158,11,.14);color:light-dark(#b45309,#fbbf24);border-color:rgba(245,158,11,.25)}`,
  `.badge.err{background:rgba(244,63,94,.12);color:light-dark(#be123c,#fb7185);border-color:rgba(244,63,94,.25)}`,
  `.badge.accent{background:var(--accent,rgba(0,117,255,.15));color:var(--accent-foreground,inherit);border-color:transparent}`,
  `.progress{height:6px;border-radius:999px;background:var(--muted,rgba(0,0,0,.07));overflow:hidden;margin:4px 0}`,
  `.progress>i{display:block;height:100%;border-radius:999px;background:var(--primary,#0075ff)}`,
  `details{border:1px solid var(--border,rgba(0,0,0,.1));border-radius:8px;padding:7px 12px;margin:0 0 8px}`,
  `summary{cursor:pointer;font-weight:500;user-select:none}`,
  `kbd{font-family:var(--font-family-mono,ui-monospace,monospace);font-size:11px;border:1px solid var(--border,rgba(0,0,0,.15));border-bottom-width:2px;border-radius:5px;padding:0 5px;background:var(--muted,rgba(0,0,0,.04))}`,
  `.btn{display:inline-flex;align-items:center;gap:6px;border:1px solid var(--border,rgba(0,0,0,.12));background:var(--card,#fff);color:var(--foreground,#18181b);border-radius:8px;padding:4px 12px;font-size:12.5px;font-family:inherit;cursor:pointer}`,
  `.btn:hover{background:var(--muted,rgba(0,0,0,.05))}`,
  // ── 图表类（历史 HtmlView 卡片与外部插件手写 SVG 仍可用；原生汇报卡的
  //    同款类库在 report-card/report-kit-css.ts，改类名两处同步）──
  // 类别色盘：品牌三色打头（跟随主题快照），其余 light-dark 自适应明暗。
  `:root{--ch1:var(--color-sky-teal,#0e9bab);--ch2:var(--color-vivid-violet,#7c5cff);--ch3:var(--color-hot-pink,#ff4d8d);--ch4:light-dark(#059669,#34d399);--ch5:light-dark(#d97706,#fbbf24);--ch6:light-dark(#0284c7,#38bdf8);--ch7:light-dark(#9333ea,#c084fc);--ch8:light-dark(#64748b,#94a3b8)}`,
  `.flint{margin:2px 0 10px}`,
  `.flint svg{display:block;width:100%;height:auto}`,
  `.flint-title,.flint figcaption{font-size:12px;font-weight:600;margin:0 0 6px;color:var(--foreground,#18181b)}`,
  `.flint .grid{stroke:var(--border,rgba(0,0,0,.12))}`,
  `.flint .axis,.flint .vlab{font-size:10px;fill:var(--muted-foreground,#71717a)}`,
  `.flint .vlab{font-variant-numeric:tabular-nums}`,
  `.flint-legend{display:flex;flex-wrap:wrap;gap:3px 14px;font-size:11px;color:var(--muted-foreground,#71717a);margin-top:6px;min-width:0}`,
  `.flint-legend .it{display:inline-flex;align-items:center;min-width:0}`,
  `.flint-legend i{width:9px;height:9px;border-radius:3px;display:inline-block;margin-right:5px;flex:none}`,
  `.flint-legend b{font-weight:500;color:var(--foreground,#18181b);margin-left:6px;font-variant-numeric:tabular-nums}`,
  `.flint-pie{display:flex;align-items:center;gap:4px 18px;flex-wrap:wrap}`,
  `.flint-pie svg{width:auto;flex:none}`,
  `.flint-pie .flint-legend{flex-direction:column;gap:4px;margin-top:0}`,
  `.flint-note{font-size:10.5px;color:var(--muted-foreground,#71717a);margin-top:2px}`,
  // ── SVG/CSS 动画（图表内置使用；.draw/.rise/.pop/.fade 同时是 agent 手写
  //    SVG 的通用动画类，.draw 要求元素带 pathLength="1000"；--i 控 stagger）──
  `@keyframes vtl-rise{from{transform:scaleY(.02)}}`,
  `@keyframes vtl-rise-x{from{transform:scaleX(.02)}}`,
  `@keyframes vtl-draw{to{stroke-dashoffset:0}}`,
  `@keyframes vtl-fade{from{opacity:0}}`,
  `@keyframes vtl-pop{from{opacity:0;transform:scale(.6)}}`,
  `.vt-bar,.rise{transform-box:fill-box;transform-origin:50% 100%;animation:vtl-rise .5s cubic-bezier(.22,.8,.36,1) both;animation-delay:calc(var(--i,0)*36ms)}`,
  `.vt-bar.dn{transform-origin:50% 0}`,
  `.vt-barx{transform-box:fill-box;transform-origin:0 50%;animation:vtl-rise-x .5s cubic-bezier(.22,.8,.36,1) both;animation-delay:calc(var(--i,0)*36ms)}`,
  `.vt-draw,.draw{stroke-dasharray:1000;stroke-dashoffset:1000;animation:vtl-draw .9s ease-out both;animation-delay:calc(var(--i,0)*120ms + 50ms)}`,
  `.vt-dot,.pop{transform-box:fill-box;transform-origin:50% 50%;animation:vtl-pop .35s ease both;animation-delay:calc(var(--i,0)*28ms + 250ms)}`,
  `.vt-fade,.fade{animation:vtl-fade .5s ease both;animation-delay:calc(var(--i,0)*36ms + 200ms)}`,
  `.vt-pie{transform-box:fill-box;transform-origin:50% 50%;animation:vtl-pop .5s cubic-bezier(.22,.8,.36,1) both}`,
  `.vt-sweep{animation-name:vtl-draw;animation-timing-function:ease-out;animation-fill-mode:both}`,
  `@media (prefers-reduced-motion:reduce){.flint *,.draw,.rise,.pop,.fade{animation-duration:0s!important;animation-delay:0s!important}}`,
].join("\n")

// 主题变量快照 → :root CSS。监听 documentElement 的 class/data-theme/style
// 变更（next-themes 切换、jelly 换肤都会动这些），变更即重算 → srcdoc 重建。
function useHtmlViewThemeCss(): string {
  const [css, setCss] = React.useState("")
  React.useEffect(() => {
    const root = document.documentElement
    const compute = () => {
      const style = getComputedStyle(root)
      const decls: string[] = []
      for (const name of HTMLVIEW_THEME_VARS) {
        const value = style.getPropertyValue(name).trim()
        if (value) {
          decls.push(`${name}:${value}`)
        }
      }
      // 0.16.29：jelly 不再蕴含 dark（拆成 jelly亮/jelly暗），明暗只看 .dark。
      const dark = root.classList.contains("dark")
      setCss(
        `:root{${decls.join(";")}}html{color-scheme:${dark ? "dark" : "light"}}`
      )
    }
    compute()
    const observer = new MutationObserver(compute)
    observer.observe(root, {
      attributes: true,
      // data-vtl-theme 必须在列：果冻开关切换时 class 不变，只有这个属性动
      // ——漏了它 = 换肤后汇报卡冻在旧主题（0.16.28 根修，0.16.29 拆亮暗后
      // 依旧成立：CSS 变量快照要跟着 jelly 开关重算）。
      attributeFilter: ["class", "data-theme", "data-vtl-theme", "style"],
    })
    return () => observer.disconnect()
  }, [])
  return css
}

// 每次渲染生成一枚不可预测 nonce。CSP 用它白名单我们自己的 reporter 脚本；
// agent 写进正文的内联 <script> 拿不到 nonce → 被 CSP 拒绝执行。这是封死
// 「脚本自导航外泄」的关键——CSP 的 default-src/script-src 只管资源加载与脚本
// 执行，**管不了帧自身的 location 导航**，所以唯一可靠的堵法是让 agent 的
// 脚本根本跑不起来。
function htmlViewNonce(): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  let out = ""
  for (let i = 0; i < bytes.length; i += 1) {
    out += bytes[i]!.toString(16).padStart(2, "0")
  }
  return out
}

// 剥掉正文里的 <meta http-equiv=...>（尤其 refresh）：meta refresh 触发的是
// 帧导航，不受 script-src nonce 约束，是封脚本之后剩下的另一条导航外泄向量。
function stripHtmlViewMeta(html: string): string {
  return html.replace(/<meta\b[^>]*\bhttp-equiv\b[^>]*>/gi, "")
}

// 高度自报 + 链接拦截脚本。放 <head>（agent HTML 里未闭合的 <script> 也吞不
// 掉它）；click 用捕获阶段委托，冒泡被内容脚本 stopPropagation 也拦得住。脚本
// 标签带 nonce → 唯一被 CSP 放行执行的脚本。
function buildHtmlViewReporter(id: string, nonce: string): string {
  return (
    `<script nonce="${nonce}">(function(){` +
    `var ID=${JSON.stringify(id)};` +
    // 高度用 body.scrollHeight 优先：documentElement.scrollHeight 恒 ≥ 视口高，
    // 内容收缩（details 折叠等）后永远回不去（sticky-tall 经典坑）；标准模式
    // 下 body 高度 auto = 真实内容高。+1 兜滚动条取整（React 侧另有死区吸收）。
    'var post=function(){try{var b=document.body,d=document.documentElement;var h=(b?b.scrollHeight:(d?d.scrollHeight:0))+1;parent.postMessage({vtlHtmlView:ID,height:h},"*")}catch(e){}};' +
    'addEventListener("load",function(){post();try{new ResizeObserver(post).observe(document.documentElement);if(document.body){new ResizeObserver(post).observe(document.body)}}catch(e){}setTimeout(post,60);setTimeout(post,360)});' +
    'document.addEventListener("click",function(e){var t=e.target;while(t&&t.getAttribute){var href=t.tagName==="A"?t.getAttribute("href"):null;if(href!==null){e.preventDefault();if(/^https?:\\/\\//i.test(href)){try{parent.postMessage({vtlHtmlView:ID,openUrl:href},"*")}catch(err){}}return}t=t.parentElement}},true);' +
    "})()</scr" +
    "ipt>"
  )
}

function buildHtmlViewSrcdoc(
  html: string,
  themeCss: string,
  kitCss: string,
  id: string,
  nonce: string
): string {
  // script-src 用 nonce（不含 'unsafe-inline'）= 只有我们的 reporter 能执行，
  // agent 的内联脚本一律被拒。default-src 'none' + 收紧的 img/font/media = 无
  // 外部资源加载。配合 sandbox="allow-scripts"（无 same-origin/forms/popups/
  // top-navigation）与 stripHtmlViewMeta，导航/外泄向量收敛到零。
  const csp = `default-src 'none'; script-src 'nonce-${nonce}'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:`
  return (
    '<!doctype html><html><head><meta charset="utf-8">' +
    '<meta name="viewport" content="width=device-width, initial-scale=1">' +
    `<meta http-equiv="Content-Security-Policy" content="${csp}">` +
    `<style>${themeCss}\n${kitCss}</style>` +
    buildHtmlViewReporter(id, nonce) +
    `</head><body>${stripHtmlViewMeta(html)}</body></html>`
  )
}

export function PluginHtmlView({
  html,
  title,
  maxHeight,
  truncated,
  openUrl,
  kitCss,
}: {
  html: string
  title?: string
  maxHeight: number
  truncated: boolean
  openUrl: (url: string) => void
  /**
   * 预设组件类库 CSS 覆盖（0.15.29 原生汇报卡）：沙箱/CSP/主题/高度自报机制
   * 全部共用，仅换正文预设样式。缺省 = 插件卡片的 HTMLVIEW_KIT_CSS。
   */
  kitCss?: string
}) {
  const id = React.useId()
  const iframeRef = React.useRef<HTMLIFrameElement>(null)
  const [contentHeight, setContentHeight] = React.useState(
    HTMLVIEW_INITIAL_HEIGHT
  )
  // openUrl 闭包每次渲染都新——经 ref 读最新，message 监听器不用反复重挂。
  const openUrlRef = React.useRef(openUrl)
  openUrlRef.current = openUrl
  const themeCss = useHtmlViewThemeCss()
  // nonce 经 effect 客户端生成（SSR 首帧为空、不渲染 iframe，避免 srcDoc 属性
  // 的 hydration 不匹配；nonce 就绪后才挂 iframe——没 nonce 时 reporter 也无
  // 法执行，渲染 iframe 无意义）。
  const [nonce, setNonce] = React.useState("")
  React.useEffect(() => {
    setNonce(htmlViewNonce())
  }, [])

  // 卡片内 LaTeX（0.14.31）：CSP 封死 iframe 内脚本 ⇒ 数学只能在宿主侧编译期
  // 渲染（html-view-math.ts，DOMParser 惰性文档 + KaTeX renderToString）。无
  // 定界符 = 零成本同步路径；有定界符 = 渲染完成前 iframe 保持骨架（KaTeX
  // 首次加载后模块级缓存，后续卡片瞬时）。mathState.src 钉住来源防流式竞态。
  const mathNeeded = React.useMemo(() => htmlHasMathHint(html), [html])
  const [mathState, setMathState] = React.useState<{
    src: string
    html: string | null
  } | null>(null)
  React.useEffect(() => {
    if (!mathNeeded) {
      return
    }
    let alive = true
    void renderHtmlViewMath(html).then((out: string | null) => {
      if (alive) {
        setMathState({ src: html, html: out })
      }
    })
    return () => {
      alive = false
    }
  }, [html, mathNeeded])
  const mathReady =
    !mathNeeded || (mathState !== null && mathState.src === html)
  const effectiveHtml = !mathNeeded
    ? html
    : mathState && mathState.src === html
      ? (mathState.html ?? html)
      : html
  const mathCssActive = Boolean(
    mathNeeded && mathState && mathState.src === html && mathState.html
  )

  React.useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      const iframe = iframeRef.current
      if (!iframe || event.source !== iframe.contentWindow) {
        return
      }
      const data = event.data as {
        vtlHtmlView?: unknown
        height?: unknown
        openUrl?: unknown
      } | null
      if (!data || data.vtlHtmlView !== id) {
        return
      }
      if (
        typeof data.height === "number" &&
        Number.isFinite(data.height) &&
        data.height > 0
      ) {
        const next = Math.ceil(data.height)
        // 死区：±2px 抖动不触发状态更新。吸收滚动条取整，并挡住「内容含 100vh/
        // height:100% 元素 → iframe 高度 → 内容 scrollHeight → +1」的自反馈单调
        // 增长（否则会一路涨到 maxHeight）。
        setContentHeight((prev) => (Math.abs(next - prev) > 2 ? next : prev))
      }
      if (
        typeof data.openUrl === "string" &&
        /^https?:\/\//i.test(data.openUrl)
      ) {
        openUrlRef.current(data.openUrl)
      }
    }
    window.addEventListener("message", onMessage)
    return () => window.removeEventListener("message", onMessage)
  }, [id])

  const srcdoc = React.useMemo(
    () =>
      nonce && mathReady
        ? buildHtmlViewSrcdoc(
            effectiveHtml,
            mathCssActive ? `${themeCss}\n${KATEX_INLINE_CSS}` : themeCss,
            kitCss ?? HTMLVIEW_KIT_CSS,
            id,
            nonce
          )
        : "",
    [effectiveHtml, mathReady, mathCssActive, themeCss, kitCss, id, nonce]
  )
  const height = Math.min(
    Math.max(contentHeight, HTMLVIEW_MIN_HEIGHT),
    maxHeight
  )

  if (!srcdoc) {
    return (
      <div
        data-slot="plugin-card-htmlview"
        className="w-full min-w-0 animate-pulse rounded-md bg-muted/40"
        style={{ height: HTMLVIEW_INITIAL_HEIGHT }}
      />
    )
  }

  return (
    <div data-slot="plugin-card-htmlview" className="w-full min-w-0">
      <iframe
        ref={iframeRef}
        // 无障碍名字用 aria-label，不用 title（那会弹浏览器原生提示，L56）。
        aria-label={title || t(NS, "report.cardTitle")}
        srcDoc={srcdoc}
        sandbox="allow-scripts"
        className="block w-full border-0 bg-transparent"
        style={{ height, transition: "height var(--motion-duration-quick) var(--motion-ease-smooth-out)" }}
      />
      {truncated ? (
        <p className="mt-1 text-caption text-muted-foreground">
          {t(NS, "report.truncated")}
        </p>
      ) : null}
    </div>
  )
}
