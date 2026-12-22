// 工具动词行标题里的「路径列表」→ 展示用的文件名列表。
//
// 读取 / 探索类工具的标题是它访问的地址本身，多个时用 ", " 连起来：
//   machine://local/D:/Projects/app/internal/loomnet/node.go, machine://local/D:/…
// 一行里真正有用的是末尾的文件名，而它正好最先被截断——前面全是协议、32 位
// 机器 id 和盘符。这里只做**展示层**的压缩：返回的 `full` 是原标题，调用方把它
// 放进悬停说明；事件数据一个字节都不改（展示美化不能吃掉真源）。

import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "../i18n"

/** 行内最多列出几个名字，其余折成「等 N 个」。 */
const MAX_NAMES = 3

// 一段要被当成「地址」必须长这样：VFS 地址（machine:// draft:// temp:// …）、
// Windows 盘符路径、或 POSIX 绝对路径。普通文字、命令行、网页地址一律不认——
// 认错的代价是把一句人话压成它的最后一个词。
const SCHEME_ADDRESS = /^([a-z][a-z0-9+.-]*):\/\/(\S*)$/i
const WINDOWS_PATH = /^[a-z]:[\\/]\S*$/i
const POSIX_PATH = /^\/\S+$/
const SEPARATORS = /[\\/]/

function isAddress(part: string): boolean {
  if (/^https?:\/\//i.test(part)) {
    // 网页地址不是文件路径：压成最后一段会丢掉域名这个最有用的信息。
    return false
  }
  return (
    SCHEME_ADDRESS.test(part) || WINDOWS_PATH.test(part) || POSIX_PATH.test(part)
  )
}

/** 地址里的路径段（去掉协议；machine:// 再去掉机器 id 那一段）。 */
function pathSegments(address: string): string[] {
  const match = SCHEME_ADDRESS.exec(address)
  const scheme = match ? (match[1] ?? "").toLowerCase() : ""
  const rest = match ? (match[2] ?? "") : address
  const segments = rest.split(SEPARATORS).filter(Boolean)
  if (scheme === "machine" && segments.length > 1) {
    segments.shift()
  }
  return segments
}

/** 地址末尾的 `count` 段；一段都取不出来（如裸 `draft://`）时原样返回。 */
function tailName(address: string, count: number): string {
  const segments = pathSegments(address)
  if (segments.length === 0) {
    return address
  }
  return segments.slice(-count).join("/")
}

export type CompactPathTitle = {
  /** 行内展示文本。 */
  text: string
  /** 原标题（放悬停说明）；标题没有被压缩时为 undefined。 */
  full?: string
}

/**
 * 标题**整个**是一串地址时压成文件名列表，否则原样返回。
 *
 * 「整个」是硬条件：只要有一段不是地址（"在 3 个文件中搜索 foo"、带参数的
 * 命令、一句说明），就什么都不动。
 */
export function compactPathListTitle(
  title: string | undefined
): CompactPathTitle {
  const raw = title ?? ""
  const trimmed = raw.trim()
  if (!trimmed) {
    return { text: raw }
  }
  const parts = trimmed.split(/,\s+|，\s*/).map((part) => part.trim())
  if (parts.some((part) => !part || !isAddress(part))) {
    return { text: raw }
  }
  // 只有一个地址时多带一级父目录（`loomnet/node.go`）：单看 `index.ts` 这种
  // 名字分不清是哪一个；多个并列时各取文件名，行才放得下。
  const names = parts.map((part) => tailName(part, parts.length === 1 ? 2 : 1))
  // 单个地址且压完还是它自己（没有可省的前缀）：不算压缩，不必给悬停说明。
  if (names.length === 1 && names[0] === trimmed) {
    return { text: raw }
  }
  const shown = names.slice(0, MAX_NAMES).join("、")
  return {
    text:
      names.length > MAX_NAMES ? t(NS, "path.andMore", { shown, count: names.length }) : shown,
    full: trimmed,
  }
}

// ── 正文里的 machine:// 地址（批次 3 · C16）─────────────────────────────────
//
// 助手回答里经常把跨机地址原样写出来：
//   `machine://33dec4b6ab7be92af6525c8a6bf0003b/C:/mcserver`
// 那 32 位机器 id 对读的人毫无意义，却占掉一行的大半、把真正有用的路径挤到
// 后面。展示时把 id 那一段收掉，只留路径；完整地址放悬停说明。
//
// 只认**整段**就是一个 32 位十六进制 id 的 machine:// 地址：`machine://local/…`
// 本来就短，别的协议与普通文字一概不动。事件数据不改——「复制」动作取的是
// 原文，这里只影响画出来的字。

const MACHINE_ADDRESS = /^machine:\/\/([0-9a-f]{32})\/(.+)$/i

export type MachineAddress = {
  machineId: string
  /** 机器上的路径（`C:/mcserver`、`home/me/app`）。 */
  path: string
}

export function parseMachineAddress(text: string): MachineAddress | null {
  const match = MACHINE_ADDRESS.exec(text.trim())
  if (!match) return null
  const path = match[2] ?? ""
  // 路径里不该有空白：有的话这多半是一句话里恰好带了个地址，不是一个地址。
  if (!path || /\s/.test(path)) return null
  return { machineId: (match[1] ?? "").toLowerCase(), path }
}
