import * as React from "react"

// 命令行的语法着色（命令卡片「命令」一节与侧边的命令标签共用）。只认 shell 的几样东西，够看清结构就行：
// 每段的命令词、操作符（&& || | ; 重定向）、参数里的开关（-x / --foo）、引号串、变量与数字；其余参数
// 统一一种颜色。配色走 conversation.css 的 --vtl-sh-*（深浅两套，口径照 GitHub 的 shell 高亮）。

type ShellTokenKind = "command" | "operator" | "flag" | "string" | "variable" | "number" | "arg" | "comment"

interface ShellToken {
  text: string
  kind?: ShellTokenKind
}

const OPERATOR = /^(?:\d?>&\d|&>>?|\d?>>?|<<<?|<|&&|\|\||\|&?|;;?|&|\(|\)|\$\()/
// 操作符之后又回到「下一个词是命令」。重定向（> 2>&1 …）后面跟的是文件名，不是命令。
const RESETS_COMMAND = new Set(["&&", "||", "|", "|&", ";", ";;", "&", "(", "$("])

export function tokenizeShell(src: string): ShellToken[] {
  const out: ShellToken[] = []
  let i = 0
  let expectCommand = true
  let wordStart = true
  while (i < src.length) {
    const ch = src[i]!
    if (ch === " " || ch === "\t" || ch === "\n" || ch === "\r") {
      let j = i
      while (j < src.length && /\s/.test(src[j]!)) j++
      const text = src.slice(i, j)
      out.push({ text })
      if (text.includes("\n")) expectCommand = true
      wordStart = true
      i = j
      continue
    }
    if (ch === "#" && wordStart) {
      let j = src.indexOf("\n", i)
      if (j < 0) j = src.length
      out.push({ text: src.slice(i, j), kind: "comment" })
      i = j
      continue
    }
    if (ch === "'" || ch === '"') {
      let j = i + 1
      while (j < src.length && src[j] !== ch) {
        if (ch === '"' && src[j] === "\\") j++
        j++
      }
      j = Math.min(src.length, j + 1)
      out.push({ text: src.slice(i, j), kind: "string" })
      if (expectCommand) expectCommand = false
      wordStart = false
      i = j
      continue
    }
    const op = OPERATOR.exec(src.slice(i))
    if (op && (wordStart || !/^\d/.test(op[0]))) {
      out.push({ text: op[0], kind: "operator" })
      if (RESETS_COMMAND.has(op[0])) expectCommand = true
      wordStart = true
      i += op[0].length
      continue
    }
    // 一个词：读到空白、引号或操作符为止。
    let j = i
    while (j < src.length && !/[\s'"|&;<>()]/.test(src[j]!)) j++
    if (j === i) j = i + 1
    const word = src.slice(i, j)
    let kind: ShellTokenKind
    if (/^\$/.test(word)) kind = "variable"
    else if (expectCommand && /^[A-Za-z_][A-Za-z0-9_]*=/.test(word)) kind = "variable"
    else if (expectCommand) {
      kind = "command"
      expectCommand = false
    } else if (/^--?[A-Za-z0-9]/.test(word)) kind = "flag"
    else if (/^\d+(?:\.\d+)?$/.test(word)) kind = "number"
    else kind = "arg"
    out.push({ text: word, kind })
    wordStart = false
    i = j
  }
  return out
}

export function ShellCommandText({ command }: { command: string }) {
  const tokens = React.useMemo(() => tokenizeShell(command), [command])
  return (
    <>
      {tokens.map((token, index) =>
        token.kind ? (
          <span key={index} data-sh={token.kind}>
            {token.text}
          </span>
        ) : (
          <React.Fragment key={index}>{token.text}</React.Fragment>
        )
      )}
    </>
  )
}
