// ── HtmlView 卡片内 LaTeX 数学（0.14.31）──
//
// HtmlView 的 srcdoc 用 nonce CSP 封死一切正文脚本（0.14.24 安全定案），KaTeX
// 不可能在 iframe 里运行——唯一正确形态是宿主侧编译期渲染：DOMParser 解析
// 卡片 HTML（惰性文档，绝不执行脚本）、遍历文本节点找数学定界符、用 KaTeX
// renderToString 替换成静态 HTML、序列化回去；KATEX_INLINE_CSS 只在真的渲出
// 公式时并入 srcdoc <style>。与 flint 图表编译器同一哲学：一切都在进 iframe
// 之前变成静态 HTML+CSS。
//
// 定界符与 markdown.tsx 的规则对齐：$$..$$ / \[..\] 块级、\(..\) 行内、$..$
// 行内带 pandoc 防误伤（开 $ 后非空白、闭 $ 前非空白且后面不是数字——货币
// 永不配对）；\$ 是字面美元。<pre>/<code>/<style>/<script>/<textarea> 子树跳过
// （flint 图表块天然豁免）。

import { loadKatex } from "../../../modules/conversation-flow/api"

const MATH_HINT = /\$|\\\(|\\\[/

/** 快速探测：卡片 HTML 是否可能含数学（无命中 = 零成本走原样管线）。 */
export function htmlHasMathHint(html: string): boolean {
  return MATH_HINT.test(html)
}

type MathSegment =
  | { type: "text"; text: string }
  | { type: "math"; tex: string; display: boolean }

function scanMathSegments(text: string): MathSegment[] | null {
  const segments: MathSegment[] = []
  let plain = ""
  let found = false
  let i = 0
  const flushPlain = () => {
    if (plain) {
      segments.push({ type: "text", text: plain })
      plain = ""
    }
  }
  const pushMath = (tex: string, display: boolean) => {
    const trimmed = tex.trim()
    if (!trimmed) return false
    flushPlain()
    segments.push({ type: "math", tex: trimmed, display })
    found = true
    return true
  }
  while (i < text.length) {
    const ch = text[i]
    if (ch === "\\") {
      const next = text[i + 1]
      if (next === "[") {
        const close = text.indexOf("\\]", i + 2)
        if (close >= 0 && pushMath(text.slice(i + 2, close), true)) {
          i = close + 2
          continue
        }
      } else if (next === "(") {
        const close = text.indexOf("\\)", i + 2)
        if (close >= 0 && pushMath(text.slice(i + 2, close), false)) {
          i = close + 2
          continue
        }
      } else if (next === "$") {
        plain += "$"
        i += 2
        continue
      }
      plain += ch
      i++
      continue
    }
    if (ch === "$") {
      if (text.startsWith("$$", i)) {
        const close = text.indexOf("$$", i + 2)
        if (close >= 0 && pushMath(text.slice(i + 2, close), true)) {
          i = close + 2
          continue
        }
        plain += "$$"
        i += 2
        continue
      }
      const after = text[i + 1]
      if (after && !/\s/.test(after) && after !== "$") {
        let j = i + 1
        while (j < text.length) {
          if (text[j] === "$" && text[j - 1] !== "\\") break
          j++
        }
        if (j < text.length) {
          const before = text[j - 1]
          const following = text[j + 1]
          if (
            before &&
            !/\s/.test(before) &&
            (!following || !/\d/.test(following))
          ) {
            if (pushMath(text.slice(i + 1, j), false)) {
              i = j + 1
              continue
            }
          }
        }
      }
      plain += ch
      i++
      continue
    }
    plain += ch
    i++
  }
  if (!found) return null
  flushPlain()
  return segments
}

/**
 * 宿主侧渲染卡片 HTML 里的数学。返回替换后的 HTML；没有可渲染的数学（或环境
 * 不支持）返回 null——调用方沿用原 HTML 且不注入 KaTeX 样式。
 */
export async function renderHtmlViewMath(html: string): Promise<string | null> {
  if (!MATH_HINT.test(html)) return null
  if (typeof window === "undefined" || typeof DOMParser === "undefined") {
    return null
  }
  const katex = await loadKatex()
  if (!katex) return null
  const doc = new DOMParser().parseFromString(html, "text/html")
  const root = doc.body
  const walker = doc.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  const targets: Text[] = []
  let node: Node | null
  while ((node = walker.nextNode())) {
    const textNode = node as Text
    const parent = textNode.parentElement
    if (!parent || parent.closest("pre,code,script,style,textarea")) {
      continue
    }
    if (MATH_HINT.test(textNode.data)) {
      targets.push(textNode)
    }
  }
  if (targets.length === 0) return null
  let rendered = false
  for (const textNode of targets) {
    const segments = scanMathSegments(textNode.data)
    if (!segments) continue
    const frag = doc.createDocumentFragment()
    for (const seg of segments) {
      if (seg.type === "text") {
        frag.appendChild(doc.createTextNode(seg.text))
        continue
      }
      const span = doc.createElement("span")
      try {
        span.innerHTML = katex.renderToString(seg.tex, {
          displayMode: seg.display,
          throwOnError: false,
          output: "html",
        })
        rendered = true
      } catch {
        span.textContent = seg.display ? `$$${seg.tex}$$` : `$${seg.tex}$`
      }
      frag.appendChild(span)
    }
    textNode.parentNode?.replaceChild(frag, textNode)
  }
  if (!rendered) return null
  return root.innerHTML
}
