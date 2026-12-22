import * as React from "react"
import { LanguageDescription } from "@codemirror/language"
import { languages } from "@codemirror/language-data"
import { highlightTree, tagHighlighter, tags as t } from "@lezer/highlight"

import { useSyntaxHighlightService } from "../../../../builtin.syntax-highlight/ui/modules/syntax-highlight/api"
import { ShellCommandText } from "./shell-highlight"

// 回复里代码块的语法着色（2026-12-01）。按围栏写的语言（```python）用 CodeMirror 自带的语言包静态解析，
// 再按 lezer 的高亮标签上色（配色是 conversation.css 的 --hl-*，深浅两套，口径照 GitHub）。语言包按需加载，
// 加载完就同步着色——流式出字时每次都直接出彩色，不会先白后彩地闪。shell 类（bash / sh / zsh / console）
// 用命令卡片那套着色器（命令词、开关、引号串），两处看起来一样。没写语言、或认不出的语言，照原文显示。

const SHELL_LANGS = new Set(["bash", "sh", "shell", "zsh", "console", "shellsession", "terminal"])
const ALIASES: Record<string, string> = {
  js: "javascript",
  jsx: "jsx",
  ts: "typescript",
  tsx: "tsx",
  py: "python",
  rb: "ruby",
  yml: "yaml",
  md: "markdown",
  golang: "go",
  ps1: "powershell",
  rs: "rust",
  kt: "kotlin",
  cs: "c#",
  "c++": "cpp",
}
/** 超过这么大就不着色（解析一整份几十万字的日志不值得）。 */
const MAX_HIGHLIGHT_CHARS = 60_000

/** 解析器的样子（只用到 parse）。类型从 highlightTree 的参数里取，不必单独依赖 @lezer/common。 */
type Parser = { parse: (input: string) => Parameters<typeof highlightTree>[0] }

const highlighter = tagHighlighter([
  { tag: [t.comment, t.lineComment, t.blockComment, t.docComment], class: "hl-comment" },
  {
    tag: [t.keyword, t.controlKeyword, t.definitionKeyword, t.moduleKeyword, t.operatorKeyword, t.modifier, t.self],
    class: "hl-keyword",
  },
  { tag: [t.string, t.special(t.string), t.character, t.regexp, t.escape], class: "hl-string" },
  { tag: [t.number, t.integer, t.float, t.bool, t.null, t.atom, t.constant(t.name), t.standard(t.name)], class: "hl-constant" },
  {
    tag: [t.function(t.variableName), t.function(t.propertyName), t.function(t.definition(t.variableName))],
    class: "hl-function",
  },
  { tag: [t.typeName, t.className, t.namespace, t.standard(t.typeName)], class: "hl-type" },
  { tag: [t.tagName, t.angleBracket], class: "hl-tag" },
  { tag: t.attributeName, class: "hl-attr" },
  { tag: [t.meta, t.processingInstruction, t.documentMeta, t.annotation], class: "hl-meta" },
  { tag: t.inserted, class: "hl-inserted" },
  { tag: t.deleted, class: "hl-deleted" },
  { tag: t.heading, class: "hl-heading" },
  { tag: t.strong, class: "hl-strong" },
  { tag: t.emphasis, class: "hl-em" },
  { tag: t.strikethrough, class: "hl-strike" },
  { tag: [t.link, t.url], class: "hl-link" },
  { tag: t.monospace, class: "hl-mono" },
  { tag: t.quote, class: "hl-quote" },
  { tag: [t.list, t.contentSeparator], class: "hl-marker" },
])

/** 已加载好的解析器（null = 认不出这门语言）；还在加载的不在表里。 */
const loadedParsers = new Map<string, Parser | null>()
const pendingParsers = new Map<string, Promise<void>>()

function languageKey(lang: string): string {
  const key = lang.trim().toLowerCase().split(/[\s{]/)[0] ?? ""
  return ALIASES[key] ?? key
}

function loadParser(key: string): Promise<void> {
  let pending = pendingParsers.get(key)
  if (!pending) {
    const description = LanguageDescription.matchLanguageName(languages, key, true)
    pending = (description ? description.load() : Promise.resolve(null))
      .then((support) => {
        loadedParsers.set(key, support ? support.language.parser : null)
      })
      .catch(() => {
        loadedParsers.set(key, null)
      })
    pendingParsers.set(key, pending)
  }
  return pending
}

function highlightNodes(code: string, parser: Parser): React.ReactNode[] {
  const nodes: React.ReactNode[] = []
  let cursor = 0
  highlightTree(parser.parse(code), highlighter, (from, to, classes) => {
    if (from > cursor) nodes.push(code.slice(cursor, from))
    nodes.push(
      <span key={from} className={classes}>
        {code.slice(from, to)}
      </span>
    )
    cursor = to
  })
  if (cursor < code.length) nodes.push(code.slice(cursor))
  return nodes
}

/** 着好色的代码（React 节点）；语言包还没加载完、或不着色时就是原文。 */
export function useHighlightedCode(code: string, lang: string): React.ReactNode {
  const syntaxSvc = useSyntaxHighlightService()
  const key = languageKey(lang)
  const shell = SHELL_LANGS.has(key)
  const wanted = Boolean(key) && !shell && code.length <= MAX_HIGHLIGHT_CHARS && !syntaxSvc
  const [, setLoadedTick] = React.useState(0)

  React.useEffect(() => {
    if (!wanted || loadedParsers.has(key)) return
    let alive = true
    void loadParser(key).then(() => {
      if (alive) setLoadedTick((n) => n + 1)
    })
    return () => {
      alive = false
    }
  }, [key, wanted])

  const parser = wanted ? loadedParsers.get(key) : undefined
  return React.useMemo(() => {
    if (syntaxSvc) return syntaxSvc.highlightCode(code, lang)
    if (shell && code.length <= MAX_HIGHLIGHT_CHARS) return <ShellCommandText command={code} />
    if (!parser) return code
    try {
      return highlightNodes(code, parser)
    } catch {
      return code
    }
  }, [code, lang, parser, shell, syntaxSvc])
}
