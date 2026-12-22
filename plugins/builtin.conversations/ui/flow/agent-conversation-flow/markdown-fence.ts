// 代码围栏起始行的解析器（纯 TS，无 React 依赖）。
//
// # 这个文件为什么存在
//
// 围栏行原本只取「``` 之后的第一个词」当语言、**其余全丢**。正常输入下这没问题
// （"```ts"、"```ts title=x"），但只要上游在拼接处丢了一个换行——续写把两段黏在
// 一起是真实发生过的——内容就会凭空消失：
//
//   "```textfix: 修复扣物品后按钮变量与物品快照不刷新\n\n- 新增 …\n```"
//
// 老解析器把整个 "textfix:" 当语言丢掉，于是灰框里只剩下面几条列表项，第一行
// 「fix: …」在界面上**不留任何痕迹**。更糟的是整块黏成一行（连闭合围栏也在同一行）
// 时，围栏行把内容全吞了、codeLines 为空 ⇒ 用户只看到一个空的灰框。
//
// 换行丢失的根在上游（续写拼接），但**解析器不能因为少了一个换行就把内容吃掉**：
// 渲染层的底线是「宁可语言认不出来，也不能让正文消失」。所以这里把围栏行拆成
// 三件事：语言、被黏在围栏行上的首行正文、以及这一行里是不是已经把块闭合了。

/** 围栏起始行的解析结果。 */
export type FenceOpener = {
  /** info string 的首词（小写）；认不出来时为 ""。 */
  lang: string
  /**
   * 被黏在围栏行上的首行正文（换行丢失的产物）。null = 这是一条正常的围栏行，
   * 正文从下一行开始。
   */
  gluedFirstLine: string | null
  /**
   * true = 这一行里已经出现了闭合围栏（整块黏成了一行），调用方不该再往下找
   * 闭合围栏。
   */
  closedInline: boolean
}

/**
 * 已知语言表：黏连发生时靠它把「语言 + 正文」从同一个词里切开。
 *
 * 只用于**首词不是合法 info string** 的那条退化路径（首词里出现了 ":"、"{"、
 * 引号、CJK 这类 CommonMark info string 里不会出现的字符）。表里没有的语言不会
 * 因此丢内容——切不开时整个首词都算正文，语言留空。
 */
const KNOWN_LANGS = [
  "text", "txt", "plaintext", "plain",
  "json", "jsonc", "json5", "yaml", "yml", "toml", "ini", "xml",
  "html", "css", "scss", "less",
  "md", "markdown", "mdx",
  "ts", "tsx", "typescript", "js", "jsx", "javascript", "mjs", "cjs",
  "go", "golang", "py", "python", "rb", "ruby", "rs", "rust",
  "java", "kt", "kotlin", "swift", "dart",
  "c", "cpp", "cc", "h", "hpp", "cs", "csharp",
  "php", "lua", "r", "sql",
  "sh", "bash", "zsh", "shell", "powershell", "ps1", "bat", "cmd",
  "dockerfile", "docker", "makefile",
  "diff", "patch", "mermaid", "graphql", "proto", "vtl", "http", "nginx",
  "csv", "tsv", "log", "env", "properties",
  "gradle", "groovy", "scala", "elixir", "erlang", "haskell", "hs", "ocaml",
  "perl", "pl", "vue", "svelte", "astro", "tex", "latex", "asm",
]

/**
 * 按长度降序的匹配顺序：必须取**最长**的那个前缀，否则 "textfix:" 会被 "tex"
 * 抢先切成 lang=tex + 正文 "tfix:"（凭空多出一个 t）。
 */
const KNOWN_LANGS_BY_LENGTH = [...KNOWN_LANGS].sort((a, b) => b.length - a.length)

/** CommonMark 的常规 info string 首词：语言名不含冒号/花括号/引号/CJK。 */
const PLAIN_INFO_WORD = /^[A-Za-z0-9_+#.-]*$/

const FENCE = "```"

/**
 * 解析一条代码围栏的起始行。非围栏行返回 null。
 *
 * 正常形态（"```"、"```ts"、"```ts title=x"）行为与老解析器逐字一致：只取首词当
 * 语言，gluedFirstLine 为 null。只有首词长得不像 info string、或围栏行尾部还带着
 * 闭合围栏时，才走「黏连」的解释。
 */
export function parseFenceOpener(line: string): FenceOpener | null {
  const trimmed = line.trim()
  if (!trimmed.startsWith(FENCE)) {
    return null
  }
  const info = trimmed.slice(FENCE.length).trim()
  const word = info.split(/\s+/)[0] ?? ""

  if (PLAIN_INFO_WORD.test(word)) {
    // 合法 info string。剩余部分正常是 "title=x" 这类属性，原样丢弃（老行为）；
    // 但如果它以闭合围栏结尾（"```text 内容```" 整块黏成一行），那就不是属性而是
    // 正文——正文绝不能丢。
    const rest = info.slice(word.length).trim()
    if (rest.endsWith(FENCE) && rest.length >= FENCE.length) {
      return {
        lang: word.toLowerCase(),
        gluedFirstLine: rest.slice(0, -FENCE.length).trim(),
        closedInline: true,
      }
    }
    return { lang: word.toLowerCase(), gluedFirstLine: null, closedInline: false }
  }

  // 首词不像 info string ⇒ 语言和正文黏在了一起。在已知语言表里找最长的前缀把
  // 它们切开；切不开就整段当正文（语言留空），一个字符也不丢。
  const lowered = word.toLowerCase()
  let lang = ""
  for (const candidate of KNOWN_LANGS_BY_LENGTH) {
    if (lowered.startsWith(candidate)) {
      lang = candidate
      break
    }
  }
  let glued = info.slice(lang.length)
  let closedInline = false
  if (glued.endsWith(FENCE) && glued.length >= FENCE.length) {
    glued = glued.slice(0, -FENCE.length)
    closedInline = true
  }
  return { lang, gluedFirstLine: glued, closedInline }
}
