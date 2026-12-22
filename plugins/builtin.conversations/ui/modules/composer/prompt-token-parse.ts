// prompt token 的**纯解析层**，没有 React、没有 JSX；渲染层（chip 组件、图标、浮层）留在 prompt-tokens.tsx 里。
//
// 拆出来是为了钉住一条不变量：**分段是无损的**，所有 segment 的 text/raw 依序
// 拼接必须逐字节等于原文。用户消息「发送前后一个字不动」这条承诺就架在它上面——
// 一旦某个 token 的正则吃掉了它不该吃的字符，用户打的字就会凭空少一截。

/**
 * 头部专属命令（仅全文第 0 位）：内置的 /compact，以及智能体自己报的斜杠命令（ACP available_commands：
 * /plan、/review、/mcp:deploy……——ACP 规定命令只在文首、以「/名字 参数」发出）。命名空间形态（`/model:` `/skill:`
 * `/command:` `/canvas:`）不在这里（#114）：它们落成各自的 token；筛选途中的 `/model ` 是纯文本。
 */
export const HEAD_COMMAND_REGEX = /^\/(?!(?:model|skill|command|canvas)(?:[:\s]|$))([A-Za-z][\w:.-]*)(?=\s|$)/
/**
 * 切换模型（#114）：`/model:"渠道名:模型名"`，头部专属（全文第 0 位）。显示成
 * `#模型:渠道名:模型名`。一律引号形态（渠道名常带空格）；裸形态只为兜住名字里
 * 本来就带引号的那种。发送拦截（plugins/acp/model-command.ts 的 parseModelCommand）与这里同一条文法。
 */
export const MODEL_COMMAND_REGEX = /^\/model:(?:"([^"]+)"|([^\s"]+))/
/** 技能命令（文档形态，含前导边界组；扫描器用 ANCHORED 变体）。 */
export const SKILL_COMMAND_REGEX = /(^|\s)\/skill:([a-zA-Z0-9_-]+)/
/**
 * 设计画布引用（文档形态）。按**名字**引用而不是 id：用户在菜单里选的是名字，
 * token 也该显示名字——把 `cv_a1b2c3` 摆进消息里既难认、也不像人写的东西。
 * 名称含空白或引号时走引号形态，与 `@"路径"` 成对。
 *
 * **裸形态刻意排除中英文句读**（，。！？；：、,;）：`/canvas:夜航音乐，帮我看看`
 * 必须解成「夜航音乐」，而不是把后半句一起吞进画布名。
 *
 * ⚠️ **这条文法在三处必须逐字同源**：本文件的分段器、composer 侧产出 token 的
 * `canvasTokenLiteral`（prompt-command-providers.ts）、以及后端注入的解析正则
 * （server/prompt_token_canvas.go）。任何一处漂了，用户看到的 chip 与模型收到的
 * 引用就会对不上——而这种错不会报错，只会静默引用错一块画布。
 */
export const CANVAS_COMMAND_REGEX =
  /(^|\s)\/canvas:(?:"([^"]+)"|([^\s"，。！？；：、,;]+))/
/**
 * 智能体命令（插件斜杠命令 / 工程工作流触发器，#79）：`/command:<名字>`。命名
 * 空间让分段器认得出它而不必知道有哪些命令——以前补全落的是裸 `/名字`，分段器
 * 无从判断，于是 Tab 之后它一直是普通文本。名字文法与发送拦截
 * （agent-conversation-workspace 的 sendChatMessage）同源：字母开头，字母数字
 * `_` `-`。命令只在文首生效。
 */
export const COMMAND_TOKEN_REGEX = /(^|\s)\/command:([A-Za-z][A-Za-z0-9_-]*)/
/** 引号文件路径（文档形态，含前导边界组）。 */
export const QUOTED_FILE_REGEX = /(^|\s)@"([^"]+)"/
/** 裸 @ 引用（文档形态，含前导边界组；是否成 chip 再看 isBareAtChipBody）。 */
export const BARE_AT_REGEX = /(^|\s)@([^\s]+)/

// 扫描器在「已确认边界」的位置上做前缀匹配用的锚定变体。
const ANCHORED_SKILL_REGEX = /^\/skill:([a-zA-Z0-9_-]+)/
const ANCHORED_COMMAND_REGEX = /^\/command:([A-Za-z][A-Za-z0-9_-]*)/
const ANCHORED_CANVAS_REGEX = /^\/canvas:(?:"([^"]+)"|([^\s"，。！？；：、,;]+))/
const ANCHORED_QUOTED_FILE_REGEX = /^@"([^"]+)"/
/** Git 引用（右侧 Git 卡片「放进对话」）：`@git:"仓库 · 东西"`，原文整段发给 agent；chip 只显示「Git:东西」。 */
const ANCHORED_GIT_REGEX = /^@git:"([^"]+)"/
/** 拼一个 Git token（引号会被换成「」，免得截断 token）。 */
export function gitTokenRaw(repo: string, what?: string): string {
  const clean = (text: string) => text.replace(/"/g, "”")
  return `@git:"${clean(repo)}${what ? ` · ${clean(what)}` : ""}"`
}
/** 会话引用（侧边栏会话拖入输入框）：`@chat:"标题 · 会话id"`，原文整段发给 agent；chip 显示「@标题」。 */
const ANCHORED_QUOTED_CHAT_REGEX = /^@chat:"([^"]+)"/
export function chatTokenRaw(conversationId: string, title?: string): string {
  const clean = (text: string) => text.replace(/[\r\n]+/g, " ").replace(/"/g, "”").trim()
  const cleanId = clean(conversationId)
  const cleanTitle = title ? clean(title) : ""
  if (!cleanTitle) return `@chat:${cleanId}`
  return `@chat:"${cleanTitle} · ${cleanId}"`
}

/** 拼一个文件或文件夹的 `@"路径"` 引用 token（文件夹自动补尾部分隔符，让芯片显示文件夹图标）。 */
export function fileTokenRaw(path: string, isFolder = false): string {
  const clean = path.replace(/[\r\n]+/g, " ").replace(/"/g, "”").trim()
  if (!clean) return ""
  const sep = clean.includes("\\") ? "\\" : "/"
  const normalized = isFolder && !/[\\/]$/.test(clean) ? `${clean}${sep}` : clean
  return `@"${normalized}"`
}
const ANCHORED_BARE_AT_REGEX = /^@([^\s]+)/
/** 附件位置标记：`[pic_3]` / `[file_2]`（label = pic_3）。 */
const ANCHORED_ATTACH_REGEX = /^\[((?:pic|file)_\d{1,3})\]/
/** 引用标记：`[quote_1]`。 */
const ANCHORED_QUOTE_TOKEN_REGEX = /^\[(quote_\d{1,3})\]/

export const CHAT_REF_PREFIX = "chat:"

export type PromptTokenKind =
  | "slash-head"
  | "model"
  | "skill"
  | "command"
  | "canvas"
  | "file"
  | "chat"
  | "attach"
  | "quote"
  | "git"

/** attach token 的外部解析结果（用户气泡按 label 提供缩略图/名字）。 */
export type PromptTokenAttachmentMeta = {
  /** 图片的 data/http URL（有则悬浮缩略图 + 点击看大图）。 */
  url?: string
  /** 原始文件名。 */
  name?: string
  kind?: "image" | "file" | "card" | "workspace"
}

/** quote token 的外部解析结果（点击弹出全文）。 */
export type PromptTokenQuoteMeta = {
  text: string
  /** 引用来源的一句话描述（如「agent 回复」「工具调用 vantaloom_read」）。 */
  source?: string
}

export type PromptTokenSegment = {
  type: "token"
  kind: PromptTokenKind
  /** 含语法的整段原文（如 `@"C:\a b"`、`/skill:review`）。 */
  raw: string
  /** 显示名基础：slash-head=命令名、skill=技能名、file=basename、chat=会话 id。 */
  name: string
}

export type PromptSegment = { type: "text"; text: string } | PromptTokenSegment

/** bare `@x` 是否按 chip 处理（含路径分隔符，或是 @chat: 会话引用）。 */
export function isBareAtChipBody(body: string): boolean {
  return (
    body.startsWith(CHAT_REF_PREFIX) ||
    body.includes("/") ||
    body.includes("\\")
  )
}

/** 路径显示名：basename（尾部分隔符先剥掉，空回退原文）。 */
export function pathDisplayName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, "")
  const cut = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"))
  const base = cut >= 0 ? trimmed.slice(cut + 1) : trimmed
  return base || path
}

/** 路径是否明确指向文件夹（仅尾部分隔符可判定；判不出按文件对待）。 */
export function isFolderPath(path: string): boolean {
  return /[\\/]$/.test(path)
}

/** 会话 id 的展示尾段（外部没给标题时的回退显示）。 */
export function chatIdTail(id: string): string {
  if (!id) return "会话"
  const parts = id.split("-").filter(Boolean)
  const tail = parts.length > 1 ? (parts[parts.length - 1] ?? id) : id
  return tail.length > 12 ? tail.slice(-8) : tail
}

function isWhitespaceChar(ch: string): boolean {
  return /\s/.test(ch)
}

/**
 * 把 wire 字符串解析为 文本/token 混排段。无损往返：
 * `segments.map(s => s.type === "text" ? s.text : s.raw).join("") === text`。
 */
export function parsePromptSegments(text: string): PromptSegment[] {
  const segments: PromptSegment[] = []
  let buffer = ""
  const flush = () => {
    if (buffer) {
      segments.push({ type: "text", text: buffer })
      buffer = ""
    }
  }

  let i = 0

  // 头部专属命令只认全文第 0 位（^ 锚定，前面连空白都不允许）。
  const model = MODEL_COMMAND_REGEX.exec(text)
  const head = model ? null : HEAD_COMMAND_REGEX.exec(text)
  if (model) {
    segments.push({
      type: "token",
      kind: "model",
      raw: model[0],
      // 引号形态取组 1、裸形态取组 2——两者互斥。
      name: model[1] ?? model[2] ?? "",
    })
    i = model[0].length
  }
  if (head) {
    segments.push({
      type: "token",
      kind: "slash-head",
      raw: head[0],
      name: head[1] ?? "",
    })
    i = head[0].length
  }

  while (i < text.length) {
    const ch = text[i] ?? ""
    const prev = i === 0 ? "" : (text[i - 1] ?? "")
    const boundary = i === 0 || isWhitespaceChar(prev)

    // 方括号 token 自界定，不要求前导空白（可嵌在中文句子里）。
    if (ch === "[") {
      const rest = text.slice(i)
      const attach = ANCHORED_ATTACH_REGEX.exec(rest)
      if (attach) {
        flush()
        segments.push({
          type: "token",
          kind: "attach",
          raw: attach[0],
          name: attach[1] ?? "",
        })
        i += attach[0].length
        continue
      }
      const quote = ANCHORED_QUOTE_TOKEN_REGEX.exec(rest)
      if (quote) {
        flush()
        segments.push({
          type: "token",
          kind: "quote",
          raw: quote[0],
          name: quote[1] ?? "",
        })
        i += quote[0].length
        continue
      }
    }

    if (boundary && ch === "/") {
      const canvas = ANCHORED_CANVAS_REGEX.exec(text.slice(i))
      if (canvas) {
        flush()
        segments.push({
          type: "token",
          kind: "canvas",
          raw: canvas[0],
          // 引号形态取组 1、裸形态取组 2——两者互斥，不会同时命中。
          name: canvas[1] ?? canvas[2] ?? "",
        })
        i += canvas[0].length
        continue
      }
      const m = ANCHORED_SKILL_REGEX.exec(text.slice(i))
      if (m) {
        flush()
        segments.push({
          type: "token",
          kind: "skill",
          raw: m[0],
          name: m[1] ?? "",
        })
        i += m[0].length
        continue
      }
      const command = ANCHORED_COMMAND_REGEX.exec(text.slice(i))
      if (command) {
        flush()
        segments.push({
          type: "token",
          kind: "command",
          raw: command[0],
          name: command[1] ?? "",
        })
        i += command[0].length
        continue
      }
    }

    if (boundary && ch === "@") {
      const rest = text.slice(i)
      const git = ANCHORED_GIT_REGEX.exec(rest)
      if (git) {
        const body = git[1] ?? ""
        const dot = body.indexOf(" · ")
        flush()
        segments.push({
          type: "token",
          kind: "git",
          raw: git[0],
          // chip 上只放「东西」；只有仓库名时就是仓库名。
          name: dot >= 0 ? body.slice(dot + 3) : body,
        })
        i += git[0].length
        continue
      }
      const quotedChat = ANCHORED_QUOTED_CHAT_REGEX.exec(rest)
      if (quotedChat) {
        const body = quotedChat[1] ?? ""
        const dot = body.lastIndexOf(" · ")
        flush()
        segments.push({
          type: "token",
          kind: "chat",
          raw: quotedChat[0],
          name: dot > 0 ? body.slice(0, dot) : body,
        })
        i += quotedChat[0].length
        continue
      }
      const quoted = ANCHORED_QUOTED_FILE_REGEX.exec(rest)
      if (quoted) {
        const path = quoted[1] ?? ""
        flush()
        segments.push({
          type: "token",
          kind: "file",
          raw: quoted[0],
          name: pathDisplayName(path),
        })
        i += quoted[0].length
        continue
      }
      const bare = ANCHORED_BARE_AT_REGEX.exec(rest)
      if (bare) {
        const body = bare[1] ?? ""
        if (body.startsWith(CHAT_REF_PREFIX)) {
          flush()
          segments.push({
            type: "token",
            kind: "chat",
            raw: bare[0],
            name: body.slice(CHAT_REF_PREFIX.length),
          })
          i += bare[0].length
          continue
        }
        if (isBareAtChipBody(body)) {
          flush()
          segments.push({
            type: "token",
            kind: "file",
            raw: bare[0],
            name: pathDisplayName(body),
          })
          i += bare[0].length
          continue
        }
      }
    }

    buffer += ch
    i += 1
  }
  flush()
  return segments
}

// ── 文法分隔符（2026-10-14，#75） ────────────────────────────────────────────
//
// 一部分 token 的文法要求两边有空白：`/skill:x`、`@chat:id`、裸 `@路径`、
// `/canvas:名字`、`/compact` 后面紧跟字母会被吞进 token；`/`、`@` 开头的 token
// 前面必须是空白或文首。这些空白是**文法要的**，不是用户想要的字——以前编辑器
// 插入 token 时固定补一个空格，显示成一个真空格，删的时候要多按一下。
//
// 现在：文法要的那一个空格**并进 token**（raw 首尾带上它）。wire 一个字节不变，
// 显示上它是 token 的外边距而不是一个字符；编辑器里退格一次连同空格一起删。
// `[pic_1]` `[quote_1]` `@"路径"` 自界定，后面不需要分隔，插入时也不再补空格。

/** token 后面是否需要一个空白作分隔（否则紧跟的正文会被吞进 token）。 */
export function tokenNeedsTrailingDelimiter(segment: PromptTokenSegment): boolean {
  const raw = segment.raw.trim()
  switch (segment.kind) {
    case "attach":
    case "quote":
    case "git":
      return false
    case "file":
      return !raw.startsWith('@"')
    case "chat":
      return !raw.startsWith('@chat:"')
    case "canvas":
      return !raw.startsWith('/canvas:"')
    case "model":
      return !raw.startsWith('/model:"')
    default:
      return true
  }
}

/** token 前面是否必须是空白或文首（`/`、`@` 开头的引用；头部命令只在文首）。 */
export function tokenNeedsLeadingBoundary(segment: PromptTokenSegment): boolean {
  return (
    segment.kind === "skill" ||
    segment.kind === "command" ||
    segment.kind === "canvas" ||
    segment.kind === "file" ||
    segment.kind === "chat" ||
    segment.kind === "git"
  )
}

/** 一段插入文本若恰好是一个 token，它后面要不要补分隔空格（不是 token 照旧补）。 */
export function insertNeedsTrailingDelimiter(insert: string): boolean {
  const segments = parsePromptSegments(insert)
  const only = segments.length === 1 ? segments[0] : undefined
  if (!only || only.type !== "token") return true
  return tokenNeedsTrailingDelimiter(only)
}

/**
 * 把文法要的那一个分隔空格并进相邻的 token（见本节开头）。只并 U+0020 一个，
 * 用户多打的空格、换行原样留在正文里。无损：拼接仍逐字节等于原文。
 */
export function absorbTokenDelimiters(segments: PromptSegment[]): PromptSegment[] {
  const out: PromptSegment[] = segments.map((segment) => ({ ...segment }))
  for (let index = 0; index < out.length; index += 1) {
    const segment = out[index]
    if (!segment || segment.type !== "token") continue
    const next = out[index + 1]
    if (
      tokenNeedsTrailingDelimiter(segment) &&
      !segment.raw.endsWith(" ") &&
      next?.type === "text" &&
      next.text.startsWith(" ")
    ) {
      segment.raw += " "
      next.text = next.text.slice(1)
    }
    const prev = out[index - 1]
    if (
      tokenNeedsLeadingBoundary(segment) &&
      !segment.raw.startsWith(" ") &&
      prev?.type === "text" &&
      prev.text.endsWith(" ")
    ) {
      segment.raw = ` ${segment.raw}`
      prev.text = prev.text.slice(0, -1)
    }
  }
  return out.filter((segment) => segment.type !== "text" || segment.text !== "")
}

// ── token 的显示：前缀符号与色调 ──────────────────────────────────────────

/**
 * 显示在 token 名前面的符号：内置命令 `/`；引用（文件 / 会话 / 画布）`@`；
 * 技能 / 智能体命令 / 附件 / 引文 `#`。
 */
export function tokenSegmentMark(segment: PromptTokenSegment): string {
  switch (segment.kind) {
    case "slash-head":
      return "/"
    case "model":
    case "skill":
    case "command":
    case "attach":
    case "quote":
      return "#"
    default:
      return "@"
  }
}

/**
 * 命名空间 token 名字前的类别（#79）：`@画布:名称`、`#技能:名称`、`#命令:名称`。
 * 其余 token 不带类别（文件、会话、附件本身就认得出来）。
 */
export function tokenSegmentNamespaceLabel(kind: PromptTokenKind): string {
  switch (kind) {
    case "canvas":
      return "画布:"
    case "skill":
      return "技能:"
    case "command":
      return "命令:"
    case "model":
      return "模型:"
    case "git":
      return "Git:"
    default:
      return ""
  }
}

/** 色调：内置命令 / 技能 / 智能体命令绿色，引用 / 附件蓝色。 */
export function tokenSegmentTone(segment: PromptTokenSegment): "command" | "reference" {
  return segment.kind === "slash-head" ||
    segment.kind === "model" ||
    segment.kind === "skill" ||
    segment.kind === "command"
    ? "command"
    : "reference"
}
