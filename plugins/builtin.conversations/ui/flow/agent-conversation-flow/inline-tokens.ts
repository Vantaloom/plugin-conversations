// 行内 Markdown 的解析（纯函数）：markdown.tsx 按它画，row-layout 按它算高——两边用同一份解析结果，
// 算出来的行高才和画出来的一致。规则原样搬自从前 markdown.tsx 里边解析边画的 renderInlineMarkdown：
// 嵌套的部分（粗体 / 斜体 / 删除线 / 行内代码的内容）照旧在**切出来的那段字**上递归解析（`_` 在词中间不算
// 强调这类判据看的是这段字里的前一个字符），只是每个 token 记下它在整段原文里的位置（start），流式淡入按它算。

import { reconcileDeclaredArtifactType } from "./deliverable-kind"
import { type FileRef, findFileRefs, parseFileRefTarget } from "./file-refs"
import { parseMachineAddress } from "./path-title"
import { parseSessionLink } from "./session-links"

export type ArtifactType = "image" | "video" | "file" | "service"

export type InlineToken =
  | { kind: "text"; text: string; start: number }
  /** [[artifact:类型 地址|标签]]（只在有交付物上下文时解析）。地址是 artifact://<id> 时是会话产物（artifactIdOf）。 */
  | { kind: "artifact"; type: ArtifactType; target: string; label: string; start: number }
  /** 正文里认出来的文件引用（file-refs.ts，只在有交付物上下文时认）：text 是原文。 */
  | { kind: "file"; text: string; ref: FileRef; start: number }
  /** ![alt](src) */
  | { kind: "image"; label: string; target: string; start: number }
  /** <https://…> */
  | { kind: "autolink"; url: string; start: number }
  /** [文字](目标)：画成图片 / 交付物 chip / 链接由渲染层按目标与上下文定（linkRendering）。 */
  | { kind: "link"; label: string; target: string; start: number }
  | { kind: "math"; tex: string; start: number }
  | { kind: "strong-em" | "strong" | "em" | "del"; children: InlineToken[]; start: number }
  /** 行内代码：content 原样（不再解析 Markdown）；跨机地址只显示路径（machinePath）；整段是文件路径时带 fileRef。 */
  | { kind: "code"; content: string; machinePath?: string; fileRef?: FileRef; start: number }

const INLINE_MATH_MAX = 400

// 解析行内数学:\(..\)、\[..\](段中内嵌)、$$..$$(段中内嵌)、$..$。
// $..$ 采用 pandoc 式防误伤规则:开 $ 后必须紧跟非空白;闭 $ 前必须非空白、
// 后必须非数字("价格 $5,共 $10" 永不配对)。
export function parseInlineMath(text: string, cursor: number): { tex: string; end: number } | null {
  if (text.startsWith("\\(", cursor) || text.startsWith("\\[", cursor)) {
    const closer = text[cursor + 1] === "(" ? "\\)" : "\\]"
    const close = text.indexOf(closer, cursor + 2)
    if (close === -1) return null
    const tex = text.slice(cursor + 2, close).trim()
    return tex ? { tex, end: close + 2 } : null
  }
  if (text[cursor] !== "$") return null
  if (text[cursor + 1] === "$") {
    const close = text.indexOf("$$", cursor + 2)
    if (close === -1) return null
    const tex = text.slice(cursor + 2, close).trim()
    return tex ? { tex, end: close + 2 } : null
  }
  const first = text[cursor + 1]
  if (!first || first === " " || first === "\t") return null
  const limit = Math.min(text.length, cursor + 1 + INLINE_MATH_MAX)
  let idx = cursor + 1
  while (idx < limit) {
    const found = text.indexOf("$", idx)
    if (found === -1 || found >= limit) return null
    const before = text[found - 1]
    const after = text[found + 1]
    if (before !== " " && before !== "\t" && (after === undefined || !/[0-9]/.test(after))) {
      const tex = text.slice(cursor + 1, found).trim()
      return tex ? { tex, end: found + 1 } : null
    }
    idx = found + 1
  }
  return null
}

const IMAGE_EXTENSIONS = [".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp"]

export function isImageTarget(target: string) {
  const noQuery = target.split(/[?#]/, 1)[0] ?? target
  const lower = noQuery.toLowerCase()
  if (lower.startsWith("data:image/")) return true
  return IMAGE_EXTENSIONS.some((ext) => lower.endsWith(ext))
}

export function deliverableFilename(target: string) {
  const noQuery = (target.split(/[?#]/, 1)[0] ?? target).replace(/[\\/]+$/, "")
  const segments = noQuery.split(/[\\/]/)
  const last = segments[segments.length - 1]
  return last && last.trim() ? last.trim() : target
}

export function isWebTarget(target: string): boolean {
  return /^(https?:|mailto:)/i.test(target)
}

/**
 * 一个 link token 画成什么：会话 token（宿主给了会话链接的办法、目标是精确形状的会话链接，见 session-links.ts）/ 图片 /
 * 文件引用 token（有上下文、目标是文件，见 file-refs.ts）/ 普通链接。
 */
export function linkRendering(target: string, hasDeliverable: boolean, hasSessionLinks = false): "session" | "image" | "file" | "anchor" {
  if (hasSessionLinks && parseSessionLink(target)) return "session"
  if (isImageTarget(target)) return "image"
  if (hasDeliverable && !isWebTarget(target) && parseFileRefTarget(target, "link")) return "file"
  return "anchor"
}

const ARTIFACT_SCHEME = "artifact://"

/** 产物标记的地址 artifact://<id> → 产物 id（别的地址给 undefined）。 */
export function artifactIdOf(target: string): string | undefined {
  if (!target.startsWith(ARTIFACT_SCHEME)) return undefined
  const id = target.slice(ARTIFACT_SCHEME.length).trim()
  return id || undefined
}

/** 纯文字 token 里认出来的文件引用拆成单独的 token（位置照原文算）。 */
function splitFileRefs(tokens: InlineToken[]): InlineToken[] {
  let out: InlineToken[] | undefined
  tokens.forEach((token, index) => {
    const matches = token.kind === "text" ? findFileRefs(token.text) : []
    if (!out) {
      if (matches.length === 0) return
      out = tokens.slice(0, index)
    }
    if (token.kind !== "text" || matches.length === 0) {
      out.push(token)
      return
    }
    let at = 0
    for (const match of matches) {
      if (match.start > at) out.push({ kind: "text", text: token.text.slice(at, match.start), start: token.start + at })
      out.push({ kind: "file", text: token.text.slice(match.start, match.end), ref: match.ref, start: token.start + match.start })
      at = match.end
    }
    if (at < token.text.length) out.push({ kind: "text", text: token.text.slice(at), start: token.start + at })
  })
  return out ?? tokens
}

// ── [[artifact:...]] 轮次产物交付 token ──
// Explicit deliverable markers the agent is TAUGHT to emit in its final report
// (see the backend deliverableGuidance): [[artifact:<type> <address>[|label]]].
// Types accept English keywords and their Chinese aliases. The address runs to
// the closing "]]" (so spaces in paths survive); an optional "|label" suffix
// overrides the display name.
const ARTIFACT_TOKEN_TYPES: Record<string, ArtifactType> = {
  image: "image",
  图片: "image",
  video: "video",
  视频: "video",
  file: "file",
  文件: "file",
  service: "service",
  服务: "service",
}

export function parseArtifactToken(
  text: string,
  cursor: number
): { type: ArtifactType; target: string; label: string; end: number } | null {
  if (!text.startsWith("[[", cursor)) return null
  const close = text.indexOf("]]", cursor + 2)
  if (close === -1) return null
  const inner = text.slice(cursor + 2, close)
  const match = /^\s*artifact\s*[:：]\s*(\S+)\s+([\s\S]+)$/i.exec(inner)
  if (!match) return null
  const type = ARTIFACT_TOKEN_TYPES[(match[1] ?? "").toLowerCase()]
  if (!type) return null
  const payload = (match[2] ?? "").trim()
  const pipe = payload.indexOf("|")
  const target = (pipe >= 0 ? payload.slice(0, pipe) : payload).trim()
  const label = pipe >= 0 ? payload.slice(pipe + 1).trim() : ""
  if (!target) return null
  // 按扩展名纠正 image / video 的错标（agent 会把 .gif 标成 video，GIF 被塞进 <video> 解不出来）。
  // 在渲染层修而不是只改提示词：历史消息里已经写错的类型不会自己变。
  return { type: reconcileDeclaredArtifactType(type, target), target, label, end: close + 2 }
}

// Parse a markdown link/image starting at `cursor` (text[cursor] is "[" for a
// link or text[cursor]==="!" with text[cursor+1]==="[" for an image). Returns
// the parsed pieces and the index just past the closing ")", or null if the
// syntax isn't a complete link/image (so the "[" / "!" is treated as text).
export function parseLinkOrImage(
  text: string,
  cursor: number
): { isImage: boolean; label: string; target: string; end: number } | null {
  const isImage = text[cursor] === "!" && text[cursor + 1] === "["
  const labelStart = cursor + (isImage ? 2 : 1)
  const labelEnd = text.indexOf("]", labelStart)
  if (labelEnd === -1 || text[labelEnd + 1] !== "(") return null
  const targetEnd = text.indexOf(")", labelEnd + 2)
  if (targetEnd === -1) return null
  const label = text.slice(labelStart, labelEnd)
  const rawTarget = text.slice(labelEnd + 2, targetEnd).trim()
  // [文字](网址 "标题")：标题不进 href（以前整串当网址，链接点了打不开）。
  const titled = /^(\S+)\s+(["'])[^]*\2$/.exec(rawTarget)
  const target = titled ? titled[1]! : rawTarget
  if (!target) return null
  return { isImage, label, target, end: targetEnd + 1 }
}

// 行内强调（2026-12-01 补上）：`*斜体*` / `_斜体_`。开头后面不能是空白、结尾前面不能是空白；
// `_` 不在词中间生效（user_id、snake_case 照原样）；跳过 `**`（那是粗体的边）。
const WORD_CHAR = /[\p{L}\p{N}]/u

function parseEmphasis(text: string, cursor: number): { content: string; end: number } | null {
  const mark = text[cursor]!
  const next = text[cursor + 1] ?? ""
  if (!next.trim() || next === mark) return null
  if (mark === "_" && WORD_CHAR.test(text[cursor - 1] ?? "")) return null
  for (let k = cursor + 1; k < text.length; k++) {
    if (text[k] !== mark) continue
    if (text[k + 1] === mark) {
      k += 1
      continue
    }
    if (!(text[k - 1] ?? "").trim()) continue
    if (mark === "_" && WORD_CHAR.test(text[k + 1] ?? "")) continue
    return { content: text.slice(cursor + 1, k), end: k + 1 }
  }
  return null
}

// 反斜杠转义：`\*` `\`` `\#` … 显示成那个字符本身。`\(` `\[` 不在里面——它们是行内 / 块级公式的定界符。
const ESCAPABLE = new Set(["\\", "`", "*", "_", "{", "}", "]", "#", "+", "-", ".", "!", "~", "|", "<", ">", ")"])

/**
 * 解析一段行内 Markdown。`deliverable` = 这段字有没有交付物上下文（有才认 [[artifact:…]] 与文件引用）。
 * `base` 是这段字在整段原文里的起点（递归时用，外面不用传）。
 */
export function parseInlineMarkdown(text: string, deliverable: boolean, base = 0): InlineToken[] {
  const tokens: InlineToken[] = []
  let cursor = 0
  const pushText = (value: string, at: number) => {
    if (!value) return
    const last = tokens[tokens.length - 1]
    // 相邻的纯文字并成一段（画出来一样，算宽少走几次）。
    if (last?.kind === "text" && last.start + last.text.length === base + at) last.text += value
    else tokens.push({ kind: "text", text: value, start: base + at })
  }

  while (cursor < text.length) {
    if (text[cursor] === "\\" && ESCAPABLE.has(text[cursor + 1] ?? "")) {
      // 转义符不画：转义的那个字符单独一段（不和前面的字并，它在原文里的位置隔了一个反斜杠）。
      tokens.push({ kind: "text", text: text[cursor + 1]!, start: base + cursor + 1 })
      cursor += 2
      continue
    }

    // 交付物 token 先于链接解析，"[[" 不会掉进链接分支；流式里没闭合的照原样当字显示，不闪半个 chip。
    if (deliverable && text[cursor] === "[" && text[cursor + 1] === "[") {
      const artifact = parseArtifactToken(text, cursor)
      if (artifact) {
        tokens.push({ kind: "artifact", type: artifact.type, target: artifact.target, label: artifact.label, start: base + cursor })
        cursor = artifact.end
        continue
      }
    }

    if (text[cursor] === "!" && text[cursor + 1] === "[") {
      const parsed = parseLinkOrImage(text, cursor)
      if (parsed) {
        tokens.push({ kind: "image", label: parsed.label, target: parsed.target, start: base + cursor })
        cursor = parsed.end
        continue
      }
    }

    // CommonMark 自动链接 <https://…>：Codex 常这么写网址，不认就会把尖括号连网址原样露在正文里。
    if (text[cursor] === "<") {
      const autolink = /^<(https?:\/\/[^\s<>]+)>/i.exec(text.slice(cursor, cursor + 2048))
      if (autolink) {
        tokens.push({ kind: "autolink", url: autolink[1]!, start: base + cursor })
        cursor += autolink[0].length
        continue
      }
    }

    if (text[cursor] === "[") {
      const parsed = parseLinkOrImage(text, cursor)
      if (parsed) {
        tokens.push({ kind: "link", label: parsed.label, target: parsed.target, start: base + cursor })
        cursor = parsed.end
        continue
      }
    }

    if (text[cursor] === "$" || text.startsWith("\\(", cursor) || text.startsWith("\\[", cursor)) {
      const math = parseInlineMath(text, cursor)
      if (math) {
        tokens.push({ kind: "math", tex: math.tex, start: base + cursor })
        cursor = math.end
        continue
      }
    }

    if (text.startsWith("***", cursor)) {
      const end = text.indexOf("***", cursor + 3)
      if (end > cursor + 3) {
        tokens.push({ kind: "strong-em", children: parseInlineMarkdown(text.slice(cursor + 3, end), deliverable, base + cursor + 3), start: base + cursor })
        cursor = end + 3
        continue
      }
    }

    if (text.startsWith("~~", cursor)) {
      const end = text.indexOf("~~", cursor + 2)
      if (end > cursor + 2) {
        tokens.push({ kind: "del", children: parseInlineMarkdown(text.slice(cursor + 2, end), deliverable, base + cursor + 2), start: base + cursor })
        cursor = end + 2
        continue
      }
    }

    if ((text[cursor] === "*" || text[cursor] === "_") && !text.startsWith("**", cursor)) {
      const emphasis = parseEmphasis(text, cursor)
      if (emphasis) {
        tokens.push({ kind: "em", children: parseInlineMarkdown(emphasis.content, deliverable, base + cursor + 1), start: base + cursor })
        cursor = emphasis.end
        continue
      }
    }

    if (text.startsWith("**", cursor)) {
      const end = text.indexOf("**", cursor + 2)
      const content = end === -1 ? text.slice(cursor + 2) : text.slice(cursor + 2, end)
      if (content.length > 0) {
        tokens.push({ kind: "strong", children: parseInlineMarkdown(content, deliverable, base + cursor + 2), start: base + cursor })
      }
      cursor = end === -1 ? text.length : end + 2
      continue
    }

    if (text[cursor] === "`") {
      let ticks = 1
      while (text[cursor + ticks] === "`") ticks += 1
      const end = text.indexOf("`".repeat(ticks), cursor + ticks)
      let content = end === -1 ? text.slice(cursor + ticks) : text.slice(cursor + ticks, end)
      // 用两个反引号包起来的（里面本身有反引号）：两头各一个垫的空格去掉。
      if (ticks > 1 && content.length > 2 && content.startsWith(" ") && content.endsWith(" ")) {
        content = content.slice(1, -1)
      }
      if (content.length > 0) {
        // 跨机地址（machine://<32 位 id>/路径）：收掉机器 id，只留路径（完整地址进悬停说明，「复制」取的仍是原文）。
        const machine = parseMachineAddress(content)
        const fileRef = deliverable && !machine ? parseFileRefTarget(content, "code") : null
        tokens.push(
          machine
            ? { kind: "code", content, machinePath: machine.path, start: base + cursor + 1 }
            : fileRef
              ? { kind: "code", content, fileRef, start: base + cursor + 1 }
              : { kind: "code", content, start: base + cursor + 1 }
        )
      }
      cursor = end === -1 ? text.length : end + ticks
      continue
    }

    const specials = [
      text.indexOf("**", cursor),
      text.indexOf("*", cursor),
      text.indexOf("_", cursor),
      text.indexOf("~~", cursor),
      text.indexOf("\\", cursor),
      text.indexOf("`", cursor),
      // A "[" or "!" later in the run may begin a link/image, so it ends the
      // plain-text slice; if it turns out not to be one, the next loop iteration
      // emits it as text (cursor advances by the unmatched char below).
      text.indexOf("[", cursor),
      text.indexOf("![", cursor),
      // 数学定界符也终止纯文本段。
      text.indexOf("$", cursor),
      text.indexOf("\\(", cursor),
      text.indexOf("\\[", cursor),
      text.indexOf("<http", cursor),
    ]
    let nextSpecial = text.length
    for (const index of specials) if (index >= 0 && index < nextSpecial) nextSpecial = index

    // Guard against a stall: the special char at the cursor didn't parse as anything above — emit it as text.
    if (nextSpecial === cursor) {
      pushText(text[cursor] ?? "", cursor)
      cursor += 1
      continue
    }
    pushText(text.slice(cursor, nextSpecial), cursor)
    cursor = nextSpecial
  }
  return deliverable ? splitFileRefs(tokens) : tokens
}
