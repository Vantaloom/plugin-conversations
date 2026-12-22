// 「导入已有会话」（L45）选择器的纯逻辑：把一页页读到的会话按工作文件夹分组、算选中、给大小与时间的显示文字。

/** 选择器里的一行：智能体本机已有的一个会话。 */
export interface ExternalSessionRow {
  sessionId: string
  runtimeId: string
  title: string
  cwd: string
  sourcePath: string
  updatedAtMs: number
  sizeBytes: number
  /** 早已导入成的 Vantaloom 会话（那个会话还在）。 */
  importedConversationId?: string
  /** 上次导入的实际轮数（旧记录未知时为空）。 */
  importedRounds?: number
  /** 上次导入时源会话的总轮数（未知时为空）。 */
  totalSourceRounds?: number
  /** 是否仅导入了尾部部分轮次（允许在选更大范围时勾选扩围重导）。 */
  partialImport?: boolean
  /** 会话记录的工作文件夹在本机已不存在。 */
  cwdMissing: boolean
  /** L101：老版 Vantaloom 所属工程关联元数据。 */
  legacyProjectId?: string
  legacyProjectName?: string
}

export type ImportRangePreset = "all" | "10" | "30" | "100" | "custom"

/** 解析正整数自定义轮数（空串、非整数、<= 0 或超上限均返回 null）。 */
export function parseCustomRoundsInput(raw: string): number | null {
  const trimmed = raw.trim()
  if (!/^[1-9]\d*$/.test(trimmed)) return null
  const num = Number(trimmed)
  if (!Number.isSafeInteger(num) || num < 1 || num > 100_000) return null
  return num
}

/** 根据导入范围选项解析目标 lastNRounds：`all` -> `{ valid: true, lastNRounds: null }`；非法自定义值 -> `{ valid: false, lastNRounds: null }`。 */
export function resolveImportRange(
  preset: ImportRangePreset,
  customInput: string
): { valid: boolean; lastNRounds: number | null } {
  if (preset === "all") return { valid: true, lastNRounds: null }
  if (preset === "10" || preset === "30" || preset === "100") {
    return { valid: true, lastNRounds: Number(preset) }
  }
  const parsed = parseCustomRoundsInput(customInput)
  return parsed === null ? { valid: false, lastNRounds: null } : { valid: true, lastNRounds: parsed }
}

/** 判断某一行在当前所选导入范围下是否允许勾选：未导入行始终可勾；仅部分导入的行在所选范围大于已导轮数（或选全部）时可勾选扩围重导。 */
export function canSelectSessionRow(
  row: Pick<ExternalSessionRow, "importedConversationId" | "partialImport" | "importedRounds">,
  lastNRounds: number | null = null
): boolean {
  if (!row.importedConversationId) return true
  if (!row.partialImport) return false
  if (lastNRounds === null) return true
  return lastNRounds > (row.importedRounds ?? 0)
}

/** 一个工作文件夹下的会话（cwd 为空 = 没有文件夹）。 */
export interface SessionGroup {
  key: string
  cwd: string
  name: string
  cwdMissing: boolean
  latestMs: number
  rows: ExternalSessionRow[]
}

export function sessionRowKey(row: Pick<ExternalSessionRow, "runtimeId" | "sessionId" | "sourcePath">): string {
  return `${row.runtimeId}\u0000${row.sessionId || row.sourcePath}`
}

/** 把新读到的一页接在已有的后面（同一个会话只留先到的那条）。 */
export function appendPage(
  existing: readonly ExternalSessionRow[],
  page: readonly ExternalSessionRow[]
): ExternalSessionRow[] {
  const seen = new Set(existing.map(sessionRowKey))
  const out = [...existing]
  for (const row of page) {
    const key = sessionRowKey(row)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(row)
  }
  return out
}

function folderKey(cwd: string): string {
  return cwd.trim().replace(/[\\/]+$/, "")
}

/** 路径最后一段（Windows 与 POSIX 分隔符都认）。 */
export function folderName(cwd: string): string {
  const clean = folderKey(cwd)
  const parts = clean.split(/[\\/]/).filter(Boolean)
  return parts.at(-1) ?? clean
}

/** 按文件夹分组：组按组里最新的会话排，组里按时间倒序；没有文件夹的会话归一组。 */
export function groupSessionsByFolder(rows: readonly ExternalSessionRow[]): SessionGroup[] {
  const groups = new Map<string, SessionGroup>()
  for (const row of rows) {
    const key = folderKey(row.cwd)
    let group = groups.get(key)
    if (!group) {
      group = { key, cwd: row.cwd.trim(), name: key ? folderName(key) : "", cwdMissing: false, latestMs: 0, rows: [] }
      groups.set(key, group)
    }
    group.rows.push(row)
    group.latestMs = Math.max(group.latestMs, row.updatedAtMs)
    group.cwdMissing = group.cwdMissing || (key !== "" && row.cwdMissing)
  }
  const out = [...groups.values()]
  for (const group of out) group.rows.sort((a, b) => b.updatedAtMs - a.updatedAtMs)
  out.sort((a, b) => b.latestMs - a.latestMs)
  return out
}

/** 能勾的行（未导入行，或当前范围可扩围补全的部分导入行）。 */
export function selectableKeys(
  rows: readonly ExternalSessionRow[],
  lastNRounds: number | null = null
): string[] {
  return rows.filter((row) => canSelectSessionRow(row, lastNRounds)).map(sessionRowKey)
}

/** 一组的勾选状态：全选 / 部分 / 没选（组里没有能勾的 = none）。 */
export function groupSelection(
  group: SessionGroup,
  selected: ReadonlySet<string>,
  lastNRounds: number | null = null
): "all" | "some" | "none" {
  const keys = selectableKeys(group.rows, lastNRounds)
  if (keys.length === 0) return "none"
  const n = keys.filter((key) => selected.has(key)).length
  if (n === 0) return "none"
  return n === keys.length ? "all" : "some"
}

/** 点组头的勾选框：没全选就全选，全选了就全不选。 */
export function toggleGroup(
  group: SessionGroup,
  selected: ReadonlySet<string>,
  lastNRounds: number | null = null
): Set<string> {
  const next = new Set(selected)
  const keys = selectableKeys(group.rows, lastNRounds)
  if (groupSelection(group, selected, lastNRounds) === "all") {
    for (const key of keys) next.delete(key)
  } else {
    for (const key of keys) next.add(key)
  }
  return next
}

/** 文件大小：B / KB / MB / GB，一位小数（整数时不带）。 */
export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 1024) return `${Math.max(0, Math.round(bytes || 0))} B`
  const units = ["KB", "MB", "GB", "TB"]
  let value = bytes / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  const text = value >= 100 || Number.isInteger(Math.round(value * 10) / 10) ? String(Math.round(value)) : value.toFixed(1)
  return `${text} ${units[unit]}`
}

/** 最后活动时间：今天的给时刻（交给 todayLabel 包一层），更早的给日期。 */
export function formatSessionTime(ms: number, now: Date, todayLabel: (time: string) => string): string {
  if (!ms) return ""
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, "0")
  const sameDay =
    d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()
  if (sameDay) return todayLabel(`${pad(d.getHours())}:${pad(d.getMinutes())}`)
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}
