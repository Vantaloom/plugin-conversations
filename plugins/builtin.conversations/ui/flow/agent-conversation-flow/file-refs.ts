// 回复里的文件引用（L68 第 10、17 条）：认出智能体在回复里写的文件路径，画成可点的 token。纯函数：markdown.tsx 按它画、
// row-layout 按它算宽（两边用同一份结果，行高才算得准），单测钉住各平台路径形态与误判。
//
// 认三种场合，宽严不同：
//   · 正文里的裸路径（findFileRefs）：最严。按「路径字符」切出一段，遇到空白、中日韩文字、中文标点就停（路径里有空格
//     或中文请写进反引号）；网址（含 ://）整段跳过；相对路径必须以认得的扩展名结尾（或者是 Makefile、.env 这类认得的
//     文件名），绝对路径要么以认得的扩展名结尾，要么至少两层（POSIX 的还要从认得的根目录开始：/home、/Users、/tmp……，
//     /api/v1/users 这种接口路径不算）；
//   · 反引号里的整段（parseFileRefTarget(_, "code")）：整段是一个路径才算；绝对路径里可以有空格与中文；相对路径不能有
//     空白，结尾的分隔符表示文件夹（`src/`）；没有扩展名的相对路径不算（`origin/main`、`feature/x` 是分支名）；
//   · Markdown 链接的目标（parseFileRefTarget(_, "link")）：写成链接就是要指向它——除了网址、#锚点、别的协议，都算。
// 三种都认 `file://` 地址（解码成路径）和行号后缀：`:12`、`:12:5`、`:12-20`、`#L12`、`#L12-L20`。
//
// 不算文件的（误判）：版本号（v1.2.3、1.0）、日期（2026/12/16）、分数（1/2）、and/or、TCP/IP、域名（example.com、
// github.com/a/b.go）、网址里的路径、Node.js 这类库名、e.g.、12:30。

export interface FileRef {
  /** 路径（去掉了行号后缀；file:// 解码成路径；分隔符照原文）。 */
  path: string
  line?: number
  column?: number
  /** 以分隔符结尾：一个文件夹。 */
  folder?: boolean
}

/** 正文里认出来的一个引用：[start, end) 是它在这段字里的位置（原文，含行号后缀）。 */
export interface FileRefMatch {
  start: number
  end: number
  ref: FileRef
}

// 认得的扩展名（小写）：只认这些，宁可漏认，不把 example.com、e.g. 当成文件。
const KNOWN_EXTENSIONS = new Set(
  (
    "ts tsx mts cts js jsx mjs cjs go mod sum py pyi ipynb rs toml java kt kts c h cc cpp cxx hpp hh cs fs swift m mm rb php lua " +
    "sh bash zsh fish ps1 psm1 bat cmd sql vue svelte astro css scss sass less html htm xhtml dart scala r pl ex exs zig nim hs " +
    "clj elm erl proto gradle cmake mk dockerfile tf hcl nix " +
    "json jsonc json5 jsonl ndjson yaml yml xml ini cfg conf env lock properties plist " +
    "md mdx markdown txt rst adoc tex log csv tsv pdf doc docx rtf odt xls xlsx ods ppt pptx odp key numbers pages epub " +
    "png jpg jpeg gif webp svg bmp ico avif heic tif tiff psd ai sketch fig " +
    "mp4 mov webm mkv avi m4v mp3 wav flac aac ogg m4a opus " +
    "zip rar 7z tar gz tgz bz2 xz zst jar war apk ipa dmg iso msi exe dll so dylib wasm vtlx whl deb rpm " +
    "db sqlite sqlite3 parquet pem crt key pub patch diff map snap"
  ).split(" ")
)

/** 没有扩展名、但一看就是文件的名字。 */
const KNOWN_BARE_NAMES = new Set([
  "makefile", "dockerfile", "containerfile", "license", "licence", "readme", "changelog", "gemfile", "procfile",
  "jenkinsfile", "vagrantfile", "rakefile", "codeowners", "brewfile", "justfile", "caddyfile",
])

/** 点开头的配置文件。 */
const KNOWN_DOTFILES = new Set([
  ".env", ".gitignore", ".gitattributes", ".gitmodules", ".editorconfig", ".npmrc", ".nvmrc", ".yarnrc", ".prettierrc",
  ".prettierignore", ".eslintrc", ".eslintignore", ".dockerignore", ".bashrc", ".zshrc", ".profile", ".bash_profile",
  ".vimrc", ".tmux.conf", ".mailmap", ".browserslistrc", ".babelrc", ".stylelintrc", ".tool-versions",
])

/** 「X.js」是库名不是文件（只在没有目录、单独一个名字时）。 */
const LIBRARY_NAMES = new Set([
  "node.js", "next.js", "nuxt.js", "vue.js", "three.js", "d3.js", "chart.js", "express.js", "nest.js", "react.js",
  "angular.js", "ember.js", "backbone.js", "alpine.js", "solid.js", "socket.io", "p5.js", "deno.js", "bun.js", "anime.js",
])

/** 第一节像域名（以这些结尾）就是网址不是路径：github.com/a/b.go。 */
const TOP_LEVEL_DOMAINS = new Set([
  "com", "org", "net", "io", "dev", "cn", "co", "ai", "app", "me", "gov", "edu", "info", "xyz", "cc", "tv", "uk", "de",
  "jp", "ru", "fr", "gg", "so", "ly", "tech", "site", "cloud",
])

/** POSIX 绝对路径要从这些根目录开始（/api/v1/users 这种接口路径不是文件）。 */
const POSIX_ROOTS = new Set([
  "home", "users", "usr", "etc", "tmp", "var", "opt", "mnt", "root", "bin", "sbin", "srv", "volumes", "private",
  "workspace", "workspaces", "data", "proc", "dev", "lib", "lib64", "library", "applications", "system", "nix", "snap",
  "media", "run", "boot", "app", "code", "src", "project", "projects", "repo", "repos",
])

const DRIVE = /^[A-Za-z]:[\\/]/
const LINE_SUFFIX = /^(.*?)(?::(\d{1,7})(?::(\d{1,7})|-\d{1,7})?|#L(\d{1,7})(?:-L?\d{1,7})?)$/

function extensionOf(name: string): string {
  const dot = name.lastIndexOf(".")
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : ""
}

/** 最后一节是不是一个认得的文件名。 */
function isKnownFileName(name: string): boolean {
  const lower = name.toLowerCase()
  if (KNOWN_BARE_NAMES.has(lower) || KNOWN_DOTFILES.has(lower) || lower.startsWith(".env.")) return true
  const ext = extensionOf(lower)
  if (!ext || !KNOWN_EXTENSIONS.has(ext)) return false
  // 扩展名前面得有个名字（不是 1.2 这种纯数字）。
  const stem = lower.slice(0, lower.length - ext.length - 1)
  return stem.length > 0 && !/^[\d.]+$/.test(stem)
}

function segmentsOf(path: string): string[] {
  return path.split(/[\\/]/)
}

/** 拆出行号后缀（`a.ts:12:5`、`a.ts#L12`）。 */
function splitLineSuffix(raw: string): { path: string; line?: number; column?: number } {
  const m = LINE_SUFFIX.exec(raw)
  if (!m || !m[1]) return { path: raw }
  const line = Number(m[2] ?? m[4])
  if (!(line > 0)) return { path: raw }
  // a.ts:12-20 是行范围（只跳到第一行）；a.ts:12:5 才有列。
  const column = m[3] ? Number(m[3]) : undefined
  return { path: m[1], line, ...(column ? { column } : {}) }
}

function decodeFileUrl(raw: string): string | null {
  if (!/^file:\/\//i.test(raw)) return null
  let rest = raw.slice(7)
  if (rest.toLowerCase().startsWith("localhost/")) rest = rest.slice(9)
  try {
    rest = decodeURIComponent(rest)
  } catch {
    return null
  }
  // file:///D:/a → /D:/a → D:/a
  if (/^\/[A-Za-z]:[\\/]/.test(rest)) rest = rest.slice(1)
  return rest.startsWith("/") || DRIVE.test(rest) ? rest : null
}

type Mode = "text" | "code" | "link"

function withFolder(path: string, folder: boolean): FileRef {
  return folder ? { path, folder: true } : { path }
}

/** 一段（已去掉行号后缀的）路径是不是文件引用。 */
function classifyPath(path: string, mode: Mode): FileRef | null {
  if (!path || path.length > 1024) return null
  if (/[<>"|*?\n\r\t]/.test(path)) return null
  const folder = /[\\/]$/.test(path)
  const trimmed = path.replace(/[\\/]+$/, "")
  const segments = segmentsOf(trimmed)
  const last = segments[segments.length - 1] ?? ""
  const named = isKnownFileName(last)

  // Windows 绝对路径 / UNC
  if (DRIVE.test(path) || /^\\\\[^\\]/.test(path)) {
    const depth = segments.filter(Boolean).length - (DRIVE.test(path) ? 1 : 0)
    if (depth < 1) return null
    if (mode === "text" && !named && !folder && depth < 2) return null
    return withFolder(path, folder)
  }
  // ~/…
  if (/^~[\\/]./.test(path)) {
    return withFolder(path, folder)
  }
  // POSIX 绝对路径
  if (path.startsWith("/")) {
    if (path.startsWith("//")) return null
    const parts = segments.slice(1).filter(Boolean)
    if (parts.length === 0) return null
    if (mode === "link") return withFolder(path, folder)
    const msysDrive = /^[a-z]$/i.test(parts[0]!) && parts.length >= 2
    if (named || msysDrive || POSIX_ROOTS.has(parts[0]!.toLowerCase())) {
      if (mode === "text" && !named && parts.length < 2) return null
      return withFolder(path, folder)
    }
    return null
  }
  // 相对路径
  if (/\s/.test(path) && mode !== "link") return null
  const first = segments[0] ?? ""
  if (segments.length > 1 && /^[\w-]+(\.[\w-]+)+$/.test(first) && TOP_LEVEL_DOMAINS.has(extensionOf(first))) return null
  if (segments.some((segment, index) => segment === "" && index > 0)) return null
  if (mode === "link") return withFolder(path, folder)
  if (folder) return mode === "code" && segments.every((s) => s !== "") ? { path, folder: true } : null
  if (!named) return null
  if (segments.length === 1 && LIBRARY_NAMES.has(last.toLowerCase())) return null
  return { path }
}

/**
 * 整段是不是一个文件引用：反引号里的内容（code）或 Markdown 链接的目标（link）。
 */
export function parseFileRefTarget(raw: string, mode: "code" | "link"): FileRef | null {
  let text = raw.trim()
  if (!text) return null
  // 网址（https://…）不是文件；file:// 下面单独认。
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(text) && !/^file:/i.test(text)) return null
  if (mode === "link") {
    if (text.startsWith("#") || text.startsWith("<")) return null
    // 别的协议（http、mailto、vscode……）；file:// 下面单独认。
    if (/^[a-z][a-z0-9+.-]*:/i.test(text) && !/^file:/i.test(text) && !DRIVE.test(text)) return null
    try {
      if (!/^file:/i.test(text)) text = decodeURI(text)
    } catch {
      return null
    }
  }
  const fromUrl = decodeFileUrl(text)
  if (/^file:/i.test(text) && fromUrl === null) return null
  const { path, line, column } = splitLineSuffix(fromUrl ?? text)
  const ref = classifyPath(path, fromUrl !== null ? "link" : mode)
  if (!ref) return null
  return { ...ref, ...(line ? { line } : {}), ...(column ? { column } : {}) }
}

// 正文里能出现在路径里的字（不含空白、中日韩文字、中文标点、引号括号）。
const PATH_CHAR = /[\p{L}\p{N}_\-.~/\\:@+#%$]/u
const CJK = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u
const TRAILING = /[.,:;!?#@~-]+$/

function isPathChar(ch: string): boolean {
  return PATH_CHAR.test(ch) && !CJK.test(ch)
}

/** 一段纯文字（不含 Markdown 记号）里的全部文件引用，按出现顺序。 */
export function findFileRefs(text: string): FileRefMatch[] {
  const out: FileRefMatch[] = []
  // 快速排除：没有分隔符、也没有点的字不可能有引用。
  if (!/[./\\]/.test(text)) return out
  let i = 0
  // 上一段是被空格切断的绝对路径（D:\My 没认）：紧跟着一个空格的下一段是它的后半截（Docs\a.txt），也不认。
  let cutAbsoluteEnd = -1
  while (i < text.length) {
    const ch = text[i]!
    if (!isPathChar(ch)) {
      i += 1
      continue
    }
    let j = i
    while (j < text.length && isPathChar(text[j]!)) j += 1
    const run = text.slice(i, j)
    const tail = cutAbsoluteEnd >= 0 && i === cutAbsoluteEnd + 1 && text[cutAbsoluteEnd] === " "
    const found = tail ? null : matchRun(run)
    if (found) out.push({ start: i + found.offset, end: i + found.offset + found.length, ref: found.ref })
    cutAbsoluteEnd = !found && !tail && /^(?:[A-Za-z]:[\\/]|~[\\/]|\/)/.test(run) ? j : -1
    i = j
  }
  return out
}

function matchRun(run: string): { offset: number; length: number; ref: FileRef } | null {
  let offset = 0
  let body = run
  // @src/a.ts：@ 是提到它，不是路径的一部分；开头的冒号、井号、加减号是前面那句话的标点。
  while (/^[@:#+-]/.test(body)) {
    body = body.slice(1)
    offset += 1
  }
  if (/^file:\/\//i.test(body)) {
    const trimmedUrl = body.replace(TRAILING, "")
    const ref = parseFileRefTarget(trimmedUrl, "link")
    return ref ? { offset, length: trimmedUrl.length, ref } : null
  }
  // 网址（https://…、ws://…）连同它的路径整段不算。
  if (/[a-z][a-z0-9+.-]*:\/\//i.test(body)) return null
  const trimmed = body.replace(TRAILING, "")
  if (!trimmed) return null
  const { path, line, column } = splitLineSuffix(trimmed)
  // 正文里以分隔符结尾的不算（句子里的 / 多半是「或」）。
  if (/[\\/]$/.test(path)) return null
  const ref = classifyPath(path, "text")
  if (!ref) return null
  return { offset, length: trimmed.length, ref: { ...ref, ...(line ? { line } : {}), ...(column ? { column } : {}) } }
}

/** 引用显示用的文件名（最后一节；文件夹也是最后一节）。 */
export function fileRefName(ref: FileRef): string {
  const segments = segmentsOf(ref.path.replace(/[\\/]+$/, ""))
  return segments[segments.length - 1] || ref.path
}

/**
 * 文件引用在界面上显示什么（12-16 用户定）：只显示文件名，带行号的跟上「:行号」；完整路径在悬停提示里，
 * 右键可以复制。渲染（deliverable-media.tsx）与行高（row-layout）都用它，两边宽度才对得上。
 */
export function fileRefDisplay(ref: FileRef): string {
  return ref.line ? `${fileRefName(ref)}:${ref.line}` : fileRefName(ref)
}

/** Markdown 链接的显示字：作者写的不是路径就照用；写的就是路径（或没写）只显示文件名。 */
export function fileRefLinkLabel(label: string, ref: FileRef): string {
  const text = label.trim()
  return text && !/[\\/]/.test(text) ? text : fileRefDisplay(ref)
}

/** 绝对路径（Windows 盘符 / UNC / POSIX / ~）：不用再按工作文件夹去找。 */
export function isAbsoluteFileRef(ref: FileRef): boolean {
  return DRIVE.test(ref.path) || ref.path.startsWith("\\\\") || ref.path.startsWith("/") || /^~[\\/]/.test(ref.path)
}
