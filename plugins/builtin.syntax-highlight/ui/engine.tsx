import * as React from "react"
import { LanguageDescription } from "@codemirror/language"
import { languages } from "@codemirror/language-data"
import { highlightTree, tagHighlighter, tags as t } from "@lezer/highlight"

import { ShellCommandText } from "../../builtin.conversations/ui/modules/conversation-flow/api"

import { resolveSyntaxLanguage } from "./languages"

const SHELL_LANGS = new Set(["bash", "sh", "shell", "zsh", "console", "shellsession", "terminal"])
const MAX_LEZER_AST_CHARS = 260_000
const MAX_LEXICAL_CHARS = 2_000_000

type Parser = { parse: (input: string) => Parameters<typeof highlightTree>[0] }

const lezerHighlighter = tagHighlighter([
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

const loadedParsers = new Map<string, Parser | null>()
const pendingParsers = new Map<string, Promise<void>>()
const parserListeners = new Set<() => void>()

function notifyParsersChanged(): void {
  for (const fn of [...parserListeners]) fn()
}

export function subscribeSyntaxParsers(listener: () => void): () => void {
  parserListeners.add(listener)
  return () => parserListeners.delete(listener)
}

export function getParserRevision(): number {
  return loadedParsers.size
}

function loadLezerParser(langKey: string): Promise<void> {
  let pending = pendingParsers.get(langKey)
  if (!pending) {
    const description = LanguageDescription.matchLanguageName(languages, langKey, true)
    pending = (description ? description.load() : Promise.resolve(null))
      .then((support) => {
        loadedParsers.set(langKey, support ? support.language.parser : null)
        notifyParsersChanged()
      })
      .catch(() => {
        loadedParsers.set(langKey, null)
        notifyParsersChanged()
      })
    pendingParsers.set(langKey, pending)
  }
  return pending
}

function highlightWithLezer(code: string, parser: Parser): React.ReactNode[] {
  const nodes: React.ReactNode[] = []
  let cursor = 0
  highlightTree(parser.parse(code), lezerHighlighter, (from, to, classes) => {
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

/* ── Fast O(N) Structured Lexical Fallback (gomod, proto, zig, prisma, graphql, hcl, makefile, ini, >260KB files) ── */

const UNIVERSAL_KEYWORDS = new Set([
  // Go / go.mod / go.work / Protobuf
  "module", "go", "use", "require", "replace", "exclude", "retract", "toolchain",
  "syntax", "package", "import", "option", "message", "service", "rpc", "returns", "stream",
  "enum", "oneof", "repeated", "optional", "reserved", "map",
  "func", "type", "struct", "interface", "const", "var", "return", "defer", "range", "select", "chan",
  // TS / JS / Rust / Zig / General
  "export", "default", "from", "as", "async", "await", "function", "class", "extends", "implements",
  "public", "private", "protected", "readonly", "static", "let", "new", "try", "catch", "finally", "throw",
  "if", "else", "for", "while", "switch", "case", "break", "continue", "match", "pub", "fn", "impl", "trait",
  "mut", "use", "mod", "crate", "where", "comptime", "errdefer", "orelse",
  // Prisma / GraphQL / HCL / Terraform / Makefile / Batch / PowerShell
  "model", "datasource", "generator", "query", "mutation", "subscription", "fragment", "scalar", "input",
  "resource", "variable", "output", "locals", "provider", "data", "terraform",
  "ifdef", "ifndef", "ifeq", "ifneq", "endif", "include", "define", "endef", "phony",
  "param", "begin", "process", "end", "foreach", "echo", "set", "rem",
])

const UNIVERSAL_TYPES = new Set([
  "string", "bytes", "bool", "boolean", "number", "any", "void", "never", "unknown", "object",
  "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
  "sint32", "sint64", "fixed32", "fixed64", "sfixed32", "sfixed64", "float", "float32", "float64", "double",
  "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64",
  "String", "Int", "Float", "Boolean", "DateTime", "Json", "BigInt", "Decimal", "ID",
])

const UNIVERSAL_CONSTANTS = new Set([
  "true", "false", "null", "nil", "undefined", "iota", "none", "True", "False", "None", "indirect",
])

function isIdentStart(ch: number): boolean {
  return (ch >= 65 && ch <= 90) || (ch >= 97 && ch <= 122) || ch === 95 || ch === 36 || ch === 64
}

function isIdentPart(ch: number): boolean {
  return isIdentStart(ch) || (ch >= 48 && ch <= 57) || ch === 45 || ch === 46
}

function highlightWithLexicalScanner(code: string, lang: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = []
  const len = code.length
  let i = 0
  let plainStart = 0

  const flushPlain = (end: number) => {
    if (end > plainStart) {
      nodes.push(code.slice(plainStart, end))
    }
  }
  const emitSpan = (from: number, to: number, cls: string) => {
    flushPlain(from)
    nodes.push(
      <span key={from} className={cls}>
        {code.slice(from, to)}
      </span>
    )
    plainStart = to
  }

  const hashComments =
    lang === "ini" ||
    lang === "makefile" ||
    lang === "dockerfile" ||
    lang === "powershell" ||
    lang === "graphql" ||
    lang === "hcl" ||
    lang === "python" ||
    lang === "ruby" ||
    lang === "yaml" ||
    lang === "toml"

  while (i < len) {
    const ch = code.charCodeAt(i)

    // Line comments: // or #
    if (ch === 47 && i + 1 < len && code.charCodeAt(i + 1) === 47) {
      const nl = code.indexOf("\n", i + 2)
      const end = nl < 0 ? len : nl
      emitSpan(i, end, "hl-comment")
      i = end
      continue
    }
    if (ch === 35 && hashComments) {
      const nl = code.indexOf("\n", i + 1)
      const end = nl < 0 ? len : nl
      emitSpan(i, end, "hl-comment")
      i = end
      continue
    }
    // Block comments: /* ... */
    if (ch === 47 && i + 1 < len && code.charCodeAt(i + 1) === 42) {
      const close = code.indexOf("*/", i + 2)
      const end = close < 0 ? len : close + 2
      emitSpan(i, end, "hl-comment")
      i = end
      continue
    }

    // Quoted strings: "...", '...', `...`
    if (ch === 34 || ch === 39 || ch === 96) {
      const quote = ch
      let j = i + 1
      while (j < len) {
        const c = code.charCodeAt(j)
        if (c === 92) {
          j += 2
          continue
        }
        if (c === quote) {
          j++
          break
        }
        if (c === 10 && quote !== 96) break
        j++
      }
      emitSpan(i, j, "hl-string")
      i = j
      continue
    }

    // Section headers `[section]` in INI/TOML
    if (ch === 91 && lang === "ini" && (i === 0 || code.charCodeAt(i - 1) === 10)) {
      const close = code.indexOf("]", i + 1)
      const nl = code.indexOf("\n", i + 1)
      if (close > i && (nl < 0 || close < nl)) {
        emitSpan(i, close + 1, "hl-type")
        i = close + 1
        continue
      }
    }

    // Numbers & SemVer versions (v1.24.0, 0x1a, 42)
    if (
      (ch >= 48 && ch <= 57) ||
      ((ch === 118 || ch === 86) && i + 1 < len && code.charCodeAt(i + 1) >= 48 && code.charCodeAt(i + 1) <= 57 && (i === 0 || !isIdentPart(code.charCodeAt(i - 1))))
    ) {
      let j = i + 1
      while (j < len) {
        const c = code.charCodeAt(j)
        if (
          (c >= 48 && c <= 57) ||
          (c >= 65 && c <= 90) ||
          (c >= 97 && c <= 122) ||
          c === 46 ||
          c === 45 ||
          c === 43 ||
          c === 95
        ) {
          j++
        } else {
          break
        }
      }
      emitSpan(i, j, "hl-constant")
      i = j
      continue
    }

    // Identifiers, keywords, types, functions, and KEY= in .env/ini/makefile
    if (isIdentStart(ch)) {
      let j = i + 1
      while (j < len && isIdentPart(code.charCodeAt(j))) j++
      const word = code.slice(i, j)

      // PowerShell `$var` or `@decorator`
      if (ch === 36) {
        emitSpan(i, j, "hl-constant")
        i = j
        continue
      }
      if (ch === 64) {
        emitSpan(i, j, "hl-meta")
        i = j
        continue
      }

      // Look ahead past spaces for `(` (function call/decl) or `=`/`:` at start of line
      let k = j
      while (k < len && (code.charCodeAt(k) === 32 || code.charCodeAt(k) === 9)) k++
      const nextCh = k < len ? code.charCodeAt(k) : 0

      if (UNIVERSAL_KEYWORDS.has(word) || (lang === "dockerfile" && word === word.toUpperCase() && word.length >= 2)) {
        emitSpan(i, j, "hl-keyword")
      } else if (UNIVERSAL_TYPES.has(word) || (word.charCodeAt(0) >= 65 && word.charCodeAt(0) <= 90 && /[a-z]/.test(word))) {
        emitSpan(i, j, "hl-type")
      } else if (UNIVERSAL_CONSTANTS.has(word)) {
        emitSpan(i, j, "hl-constant")
      } else if (nextCh === 40) {
        emitSpan(i, j, "hl-function")
      } else if ((lang === "ini" || lang === "makefile") && (nextCh === 61 || nextCh === 58)) {
        emitSpan(i, j, "hl-function")
      }
      i = j
      continue
    }

    i++
  }

  flushPlain(len)
  return nodes
}

export function highlightSyntaxCode(code: string, langOrPath: string): React.ReactNode {
  if (!code) return code
  const lang = resolveSyntaxLanguage(langOrPath)
  if (!lang || code.length > MAX_LEXICAL_CHARS) return code

  if (SHELL_LANGS.has(lang) && code.length <= MAX_LEZER_AST_CHARS) {
    return <ShellCommandText command={code} />
  }

  if (code.length <= MAX_LEZER_AST_CHARS) {
    if (!loadedParsers.has(lang)) {
      void loadLezerParser(lang)
    }
    const parser = loadedParsers.get(lang)
    if (parser) {
      try {
        return highlightWithLezer(code, parser)
      } catch {
        // Fall through to lexical scanner
      }
    }
  }

  return highlightWithLexicalScanner(code, lang)
}
