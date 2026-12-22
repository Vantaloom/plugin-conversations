// 交互视图（#260）的纯逻辑：解析汇报嵌套生成的产出、拼沙箱文档。
//
// 汇报工具进入嵌套生成后，要动手（输入、调参数、拖动、动画、地图、3D、小工具）的就写交互视图——
// 以 `@interactive` 开头、按固定顺序分节：
//
//   @interactive
//   @title 房贷月供计算器
//   @height 420
//   @placeholder 正在搭计算器…
//   @css
//   …
//   @html
//   …
//   @js
//   …
//   @end
//
// 只有 @interactive 是必须的；别的缺了按空处理。规范见 docs/interactive-view-spec.md。

export const INTERACTIVE_MARKER = "@interactive"

export type InteractiveViewSource = {
  title: string
  height: number
  placeholder: string
  css: string
  html: string
  js: string
  /** 产出里出现了 @end（模型写完了）。流式中途 / 被截断时为 false。 */
  ended: boolean
}

/** 高度的上下限（像素）：太矮看不全，太高会把整条对话流撑开。 */
export const INTERACTIVE_MIN_HEIGHT = 80
export const INTERACTIVE_MAX_HEIGHT = 1400
const DEFAULT_HEIGHT = 360

/** 这段汇报产出是不是交互视图（流式第一帧就能判断）。 */
export function isInteractiveSource(source: string): boolean {
  return source.trimStart().startsWith(INTERACTIVE_MARKER)
}

export function clampInteractiveHeight(value: number): number {
  if (!Number.isFinite(value)) return DEFAULT_HEIGHT
  return Math.min(INTERACTIVE_MAX_HEIGHT, Math.max(INTERACTIVE_MIN_HEIGHT, Math.round(value)))
}

type Section = "css" | "html" | "js"

/**
 * 解析产出。容错优先：未知的 `@xxx` 行当正文、分节可以缺、重复的分节拼在一起、模型偶尔
 * 包上的 ``` 围栏剥掉。解析永远不抛错——解析失败的后果是「没东西画」，而不是一屏报错。
 */
export function parseInteractiveSource(source: string): InteractiveViewSource {
  const out: InteractiveViewSource = {
    title: "",
    height: DEFAULT_HEIGHT,
    placeholder: "",
    css: "",
    html: "",
    js: "",
    ended: false,
  }
  const text = source.replace(/\r\n?/g, "\n")
  const start = text.indexOf(INTERACTIVE_MARKER)
  if (start < 0) return out
  const lines = text.slice(start + INTERACTIVE_MARKER.length).split("\n")
  const buffers: Record<Section, string[]> = { css: [], html: [], js: [] }
  let current: Section | null = null
  for (const rawLine of lines) {
    const line = rawLine.trim()
    if (/^```/.test(line)) continue
    const directive = /^@(title|height|placeholder|css|html|js|end)\b\s*(.*)$/i.exec(line)
    if (directive) {
      const name = directive[1]!.toLowerCase()
      const rest = (directive[2] ?? "").trim()
      if (name === "end") {
        out.ended = true
        break
      }
      if (name === "title") {
        out.title = rest.slice(0, 80)
        current = null
        continue
      }
      if (name === "height") {
        const value = Number.parseInt(rest, 10)
        if (Number.isFinite(value)) out.height = clampInteractiveHeight(value)
        current = null
        continue
      }
      if (name === "placeholder") {
        out.placeholder = rest.slice(0, 120)
        current = null
        continue
      }
      current = name as Section
      if (rest) buffers[current].push(rest)
      continue
    }
    if (current) buffers[current].push(rawLine)
  }
  out.css = buffers.css.join("\n").trim()
  out.html = buffers.html.join("\n").trim()
  out.js = buffers.js.join("\n").trim()
  return out
}

/** 视图能不能挂起来：至少要有 HTML 或脚本。 */
export function interactiveRenderable(view: InteractiveViewSource): boolean {
  return view.html.trim() !== "" || view.js.trim() !== ""
}

/** 宿主主题注入进沙箱的变量（名字是对模型的契约，见规范）。 */
export type InteractiveTheme = {
  dark: boolean
  vars: Record<string, string>
  fontFamily: string
}

/** 嵌在 <script> 里的文本不能出现 </script，否则沙箱文档在那一处就断了。 */
function escapeScript(code: string): string {
  return code.replace(/<\/script/gi, "<\\/script").replace(/<!--/g, "<\\!--")
}

function escapeStyle(css: string): string {
  return css.replace(/<\/style/gi, "<\\/style")
}

/**
 * 拼沙箱文档（iframe srcdoc）。安全面靠的是 iframe 的 sandbox（只有 allow-scripts，
 * 没有同源）+ 这里的 CSP：只放行 https / wss / data / blob——本机运行时（http://127.0.0.1）
 * 够不着，宿主的存储与接口也够不着。错误一律在沙箱里接住、报给宿主，绝不渲染成一屏报错。
 */
export function buildInteractiveDocument(view: InteractiveViewSource, theme: InteractiveTheme, channel: string): string {
  const vars = Object.entries(theme.vars)
    .filter(([name, value]) => /^--[a-z0-9-]+$/i.test(name) && value && !/[;{}<>]/.test(value))
    .map(([name, value]) => `${name}:${value};`)
    .join("")
  const csp =
    "default-src https: data: blob: 'unsafe-inline' 'unsafe-eval'; " +
    "script-src https: data: blob: 'unsafe-inline' 'unsafe-eval'; " +
    "style-src https: data: 'unsafe-inline'; " +
    "img-src https: data: blob:; font-src https: data:; media-src https: data: blob:; " +
    "connect-src https: wss: data: blob:; worker-src blob: data:; frame-src 'none'; form-action 'none'; base-uri 'none'"
  const channelLiteral = JSON.stringify(channel)
  const bridge = `(function(){
var CH=${channelLiteral};var sent=0;
function post(m){try{m.channel=CH;parent.postMessage(m,"*")}catch(e){}}
function report(kind,msg){if(sent>=20)return;sent++;post({type:"error",kind:kind,message:String(msg||"").slice(0,400)})}
window.addEventListener("error",function(e){var t=e&&e.target;if(t&&t!==window&&(t.src||t.href)){report("resource","加载失败："+(t.src||t.href));return}report("script",(e&&e.message)||"脚本出错");if(e&&e.preventDefault)e.preventDefault()},true);
window.addEventListener("unhandledrejection",function(e){var r=e&&e.reason;report("promise",(r&&(r.message||r))||"异步出错");if(e&&e.preventDefault)e.preventDefault()});
var lastAsk=0;
window.vantaloom={
 ask:function(text){var now=Date.now();if(now-lastAsk<1500)return;lastAsk=now;post({type:"ask",text:String(text||"").slice(0,4000)})},
 openLink:function(url){url=String(url||"");if(/^https:\\/\\//i.test(url))post({type:"open",url:url.slice(0,2000)})},
 reportError:function(msg){report("script",msg)}
};
window.__vtReport=report;
function size(){var b=document.body,h=Math.max(b?b.scrollHeight:0,document.documentElement.scrollHeight);post({type:"height",value:h})}
window.addEventListener("load",size);
try{new ResizeObserver(size).observe(document.documentElement)}catch(e){setInterval(size,500)}
})();`
  const base = `:root{${vars}color-scheme:${theme.dark ? "dark" : "light"};}
*,*::before,*::after{box-sizing:border-box}
html,body{margin:0;padding:0;background:transparent;color:var(--vt-fg,inherit);font-family:${theme.fontFamily || "system-ui,sans-serif"};font-size:14px;line-height:1.5}
body{padding:12px 4px}
button,input,select,textarea{font:inherit;color:inherit}
button{cursor:pointer;border:1px solid var(--vt-border);background:var(--vt-surface);border-radius:var(--vt-radius);padding:4px 10px}
button:hover{background:var(--vt-muted)}
input,select,textarea{border:1px solid var(--vt-border);background:var(--vt-bg);border-radius:var(--vt-radius);padding:4px 8px}
input[type=range]{accent-color:var(--vt-accent);padding:0;border:0;background:transparent}
a{color:var(--vt-accent)}
@media (prefers-reduced-motion: reduce){*{animation-duration:.01ms!important;transition-duration:.01ms!important}}`
  return `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${csp}">
<meta name="viewport" content="width=device-width,initial-scale=1">
<script>${escapeScript(bridge)}</script>
<style>${escapeStyle(base)}</style>
<style>${escapeStyle(view.css)}</style>
</head><body>
${view.html}
<script>try{
${escapeScript(view.js)}
}catch(e){window.__vtReport&&window.__vtReport("script",e&&e.message?e.message:e)}</script>
</body></html>`
}

/** 沙箱发回来的消息（宿主只认这几种，其余丢掉）。 */
export type InteractiveMessage =
  | { type: "height"; value: number }
  | { type: "ask"; text: string }
  | { type: "open"; url: string }
  | { type: "error"; kind: string; message: string }

export function readInteractiveMessage(data: unknown, channel: string): InteractiveMessage | null {
  if (!data || typeof data !== "object") return null
  const msg = data as Record<string, unknown>
  if (msg.channel !== channel) return null
  switch (msg.type) {
    case "height":
      return typeof msg.value === "number" && Number.isFinite(msg.value) ? { type: "height", value: msg.value } : null
    case "ask":
      return typeof msg.text === "string" && msg.text.trim() ? { type: "ask", text: msg.text.slice(0, 4000) } : null
    case "open":
      return typeof msg.url === "string" && /^https:\/\//i.test(msg.url) ? { type: "open", url: msg.url.slice(0, 2000) } : null
    case "error":
      return {
        type: "error",
        kind: typeof msg.kind === "string" ? msg.kind.slice(0, 20) : "script",
        message: typeof msg.message === "string" ? msg.message.slice(0, 400) : "",
      }
  }
  return null
}
