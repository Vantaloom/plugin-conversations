// 原生汇报卡的沙箱预设 CSS（0.15.29 汇报卡去边框化，替代插件卡片
// HTMLVIEW_KIT_CSS 在汇报场景的旧「.card 边框盒」预设）。设计原则：
//   · 去边框：内容不出现「框中框」——.card 变成留白 + hairline 细分隔线
//     组织的「分节」，.stat/.details/pre 一律无边框，靠字号字重层级说话。
//   · hairline = --hairline（--border 混 45% 透明），亮/暗色都跟随主题 token。
//   · 响应式：iframe 的视口宽 = 卡片宽，@media 直接按卡宽降级——窄屏下
//     统计块字号收敛、表格横向滚动、网格自动堆叠。
//   · 图表类（.flint/.vt-*/.draw/.rise/.pop/.fade）与 chart-support/
//     chart-cartesian/chart-radial 的编译产物锁步，改类名多处必须同步；
//     工具描述（agenttools/report_present.go）的教学文案也与此锁步。

export const REPORT_KIT_CSS = [
  `*{box-sizing:border-box}html,body{margin:0;padding:0}`,
  // 统一细滚动条（逐字镜像 app/tokens.css 的全局滚动条）。
  `*{scrollbar-color:var(--border,rgba(0,0,0,.18)) transparent;scrollbar-width:thin}`,
  `*::-webkit-scrollbar{width:10px;height:10px}`,
  `*::-webkit-scrollbar-track,*::-webkit-scrollbar-corner{background:transparent}`,
  `*::-webkit-scrollbar-thumb{background-color:var(--border,rgba(0,0,0,.18));border:3px solid transparent;border-radius:9999px;background-clip:content-box}`,
  // hairline：分隔一律用它，不用实边框。
  `:root{--hairline:color-mix(in srgb,var(--border,rgba(0,0,0,.14)) 45%,transparent)}`,
  `body{font-family:var(--font-family-sans,system-ui,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif);font-size:13px;line-height:1.7;color:var(--foreground,#18181b);background:transparent;-webkit-font-smoothing:antialiased;padding:4px 2px 8px}`,
  // 标题层级：留白 + 字重组织信息，替代旧版的框。
  `h1{font-size:16.5px}h2{font-size:14.5px}h3{font-size:13.5px}`,
  `h1,h2,h3{font-weight:600;line-height:1.35;margin:0 0 8px;letter-spacing:.01em}`,
  `:is(p,ul,ol,table,pre,.card,.grid2,.grid3,details,.flint)+:is(h1,h2,h3){margin-top:18px}`,
  `p{margin:0 0 8px}`,
  `a{color:var(--primary,#0075ff);text-decoration:none}a:hover{text-decoration:underline}`,
  `code{font-family:var(--font-family-mono,ui-monospace,SFMono-Regular,Consolas,monospace);font-size:12px;background:var(--muted,rgba(0,0,0,.05));border-radius:4px;padding:1px 4px}`,
  // pre：只留柔和底色，无边框。
  `pre{background:var(--muted,rgba(0,0,0,.045));border-radius:8px;padding:10px 12px;overflow-x:auto;margin:0 0 8px}`,
  `pre code{background:none;padding:0}`,
  // 表格：hairline 行分隔，无外框；表头稍重。
  `table{width:100%;border-collapse:collapse;font-size:12.5px;margin:0 0 10px}`,
  `th{text-align:left;font-weight:500;color:var(--muted-foreground,#71717a);border-bottom:1px solid var(--hairline);padding:5px 8px}`,
  `td{border-bottom:1px solid var(--hairline);padding:5px 8px}`,
  `tr:last-child td{border-bottom:none}`,
  `hr,.divider{border:none;border-top:1px solid var(--hairline);margin:12px 0}`,
  `ul,ol{margin:0 0 8px;padding-left:20px}li{margin:2px 0}`,
  `img{max-width:100%;border-radius:8px}`,
  `blockquote{border-left:2px solid var(--hairline);margin:0 0 8px;padding:2px 0 2px 10px;color:var(--muted-foreground,#71717a)}`,
  `.muted{color:var(--muted-foreground,#71717a)}.small{font-size:11.5px}`,
  // .card = 内容分节（保留类名兼容 agent 已学的写法）：无边框无底色，
  // 相邻分节之间自动出现 hairline 分隔 + 呼吸留白。
  `.card{background:none;border:none;border-radius:0;padding:2px 0 10px;margin:0;min-width:0}`,
  `.card+.card{border-top:1px solid var(--hairline);padding-top:14px;margin-top:4px}`,
  `.card:last-child{padding-bottom:2px}`,
  `.row{display:flex;flex-wrap:wrap;gap:8px;align-items:center}`,
  `.grid2{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:8px 18px;margin:0 0 10px}`,
  `.grid3{display:grid;grid-template-columns:repeat(auto-fit,minmax(110px,1fr));gap:8px 18px;margin:0 0 10px}`,
  // .stat = 无框指标块：大数字 + 小说明，纯排版层级。
  `.stat{background:none;border:none;border-radius:0;padding:4px 0;min-width:0}`,
  `.stat b{display:block;font-size:21px;font-weight:600;line-height:1.25;font-variant-numeric:tabular-nums;letter-spacing:-.01em}`,
  `.stat span{display:block;margin-top:2px;font-size:11.5px;color:var(--muted-foreground,#71717a)}`,
  `.badge{display:inline-flex;align-items:center;gap:4px;border-radius:999px;padding:1px 8px;font-size:11px;line-height:1.6;background:var(--muted,rgba(0,0,0,.05));color:var(--muted-foreground,#52525b)}`,
  `.badge.ok{background:rgba(16,185,129,.13);color:light-dark(#047857,#34d399)}`,
  `.badge.warn{background:rgba(245,158,11,.14);color:light-dark(#b45309,#fbbf24)}`,
  `.badge.err{background:rgba(244,63,94,.12);color:light-dark(#be123c,#fb7185)}`,
  `.badge.accent{background:var(--accent,rgba(0,117,255,.15));color:var(--accent-foreground,inherit)}`,
  `.progress{height:6px;border-radius:999px;background:var(--muted,rgba(0,0,0,.07));overflow:hidden;margin:4px 0}`,
  `.progress>i{display:block;height:100%;border-radius:999px;background:var(--primary,#0075ff)}`,
  // details：无框折叠段，summary 常规字重 + hover 提示。
  `details{border:none;border-radius:0;padding:4px 0;margin:0 0 8px}`,
  `summary{cursor:pointer;font-weight:500;user-select:none;color:var(--foreground,#18181b)}`,
  `summary:hover{color:var(--primary,#0075ff)}`,
  `details[open]>summary{margin-bottom:6px}`,
  `details>*:not(summary){margin-left:2px}`,
  `kbd{font-family:var(--font-family-mono,ui-monospace,monospace);font-size:11px;border:1px solid var(--hairline);border-bottom-width:2px;border-radius:5px;padding:0 5px;background:var(--muted,rgba(0,0,0,.04))}`,
  `.btn{display:inline-flex;align-items:center;gap:6px;border:1px solid var(--border,rgba(0,0,0,.12));background:var(--card,#fff);color:var(--foreground,#18181b);border-radius:8px;padding:4px 12px;font-size:12.5px;font-family:inherit;cursor:pointer}`,
  `.btn:hover{background:var(--muted,rgba(0,0,0,.05))}`,
  // 图表编译失败的降级块（chart-compile.ts）：hairline 左标线，无框。
  `.chart-error{border-left:2px solid var(--hairline);padding:4px 0 4px 10px;margin:0 0 8px}`,
  // ── 图表（chart-compile 编译产物的渲染面）──
  // 类别色盘：品牌三色打头（跟随主题快照），其余 light-dark 自适应明暗。
  `:root{--ch1:var(--color-sky-teal,#0e9bab);--ch2:var(--color-vivid-violet,#7c5cff);--ch3:var(--color-hot-pink,#ff4d8d);--ch4:light-dark(#059669,#34d399);--ch5:light-dark(#d97706,#fbbf24);--ch6:light-dark(#0284c7,#38bdf8);--ch7:light-dark(#9333ea,#c084fc);--ch8:light-dark(#64748b,#94a3b8)}`,
  `.flint{margin:2px 0 12px}`,
  `.flint svg{display:block;width:100%;height:auto}`,
  `.flint-title,.flint figcaption{font-size:12px;font-weight:600;margin:0 0 6px;color:var(--foreground,#18181b)}`,
  `.flint .grid{stroke:var(--hairline)}`,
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
  // ── 窄卡降级（iframe 视口宽 = 卡片宽，直接按卡宽响应）──
  // 统计块字号收敛、表格横向滚动（宽表不挤爆窄卡）、横排改纵排。
  `@media (max-width:420px){.stat b{font-size:18px}table{display:block;max-width:100%;overflow-x:auto;white-space:nowrap}}`,
  `@media (max-width:340px){.grid2,.grid3{grid-template-columns:1fr}.row{align-items:flex-start}}`,
].join("\n")
