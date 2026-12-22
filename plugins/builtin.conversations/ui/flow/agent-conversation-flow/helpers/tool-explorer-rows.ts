import {
  getFileDisplayName,
  type AgentConversationFlowEvent,
  type AgentConversationFlowFile,
  type ToolResultRow,
} from "../types"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"
import { getToolDetailContent } from "./status-tail"

export function buildToolResultRows(event: AgentConversationFlowEvent) {
  const fileRows = dedupeGhostFileRows(
    event.files?.map((file, index) => toolRowFromFile(event, file, index)) ?? []
  )
  const detail = getToolDetailContent(event)

  if (!detail) {
    return fileRows
  }

  if (event.actionLabel?.trim() === t(NS, "verb.explore")) {
    return decorateToolTreeRows(buildExplorerToolRows(fileRows, detail))
  }

  return [...fileRows, ...plainToolDetailRows(detail)]
}

function dedupeGhostFileRows(rows: ToolResultRow[]): ToolResultRow[] {
  const informative = new Set(
    rows
      .filter((row) => row.kind !== "plain" && (row.meta ?? "").trim())
      .map((row) => row.label.toLowerCase())
  )
  if (informative.size === 0) {
    return rows
  }
  return rows.filter(
    (row) => (row.meta ?? "").trim() || !informative.has(row.label.toLowerCase())
  )
}

export function toolRowFromFile(
  event: AgentConversationFlowEvent,
  file: AgentConversationFlowFile,
  index: number
): ToolResultRow {
  const isFolder =
    event.actionLabel?.trim() === t(NS, "verb.explore") ||
    file.meta?.toLowerCase().startsWith("depth") ||
    /[\\/]$/.test(file.name) ||
    Boolean(file.path && /[\\/]$/.test(file.path))
  const label = getFileDisplayName(file.name || file.path || "untitled")
  const openable = Boolean(file.path?.trim()) || Boolean(file.diff)

  return {
    key: file.id ?? `file-${index}-${file.path ?? file.name}`,
    label,
    level: 0,
    kind: isFolder ? "folder" : openable ? "file" : "plain",
    meta: file.lines ?? file.meta,
    file,
  }
}

export function buildExplorerToolRows(
  rootRows: ToolResultRow[],
  detail: string
): ToolResultRow[] {
  const parsed = parseExplorerDetail(detail)

  if (!parsed.sections.length && !parsed.orphans.length) {
    return [...rootRows, ...parsed.hints]
  }

  const usedSectionIndexes = new Set<number>()
  const rows: ToolResultRow[] = []

  rootRows.forEach((rootRow) => {
    rows.push(rootRow)

    const sectionIndex = parsed.sections.findIndex(
      (section, index) =>
        !usedSectionIndexes.has(index) &&
        normalizeToolLabel(section.root.label) ===
          normalizeToolLabel(rootRow.label)
    )

    if (sectionIndex >= 0) {
      usedSectionIndexes.add(sectionIndex)
      rows.push(
        ...attachExplorerPaths(
          parsed.sections[sectionIndex]?.children ?? [],
          rootRow.file?.path,
          rootRow.file?.machineId
        )
      )
    }
  })

  parsed.sections.forEach((section, index) => {
    if (usedSectionIndexes.has(index)) {
      return
    }
    rows.push(section.root, ...section.children)
  })

  rows.push(...parsed.orphans, ...parsed.hints)

  return rows
}

export function parseExplorerDetail(detail: string): {
  sections: Array<{ root: ToolResultRow; children: ToolResultRow[] }>
  orphans: ToolResultRow[]
  hints: ToolResultRow[]
} {
  const sections: Array<{ root: ToolResultRow; children: ToolResultRow[] }> = []
  const orphans: ToolResultRow[] = []
  const hints: ToolResultRow[] = []
  let currentSection: {
    root: ToolResultRow
    children: ToolResultRow[]
  } | null = null

  detail.split("\n").forEach((line, index) => {
    const text = line.trim()
    if (!text) return

    if (text.startsWith("hint:")) {
      hints.push({
        key: `hint-${index}`,
        label: text.replace(/^hint:\s*/, ""),
        level: 0,
        kind: "hint",
      })
      return
    }

    const leadingSpaces = line.match(/^ */)?.[0].length ?? 0
    const level = Math.max(0, Math.floor(leadingSpaces / 2))
    const isFolder = /[\\/]$/.test(text)
    const row: ToolResultRow = {
      key: `detail-${index}-${text}`,
      label: text.replace(/[\\/]+$/, ""),
      level,
      kind: isFolder ? "folder" : "file",
    }

    if (level === 0) {
      currentSection = { root: row, children: [] }
      sections.push(currentSection)
      return
    }

    if (currentSection) {
      currentSection.children.push(row)
      return
    }

    orphans.push(row)
  })

  return { sections, orphans, hints }
}

export function attachExplorerPaths(
  rows: ToolResultRow[],
  rootPath?: string,
  machineId?: string
) {
  if (!rootPath) {
    return rows
  }

  const stack: string[] = []

  return rows.map((row) => {
    const stackIndex = Math.max(0, row.level - 1)
    stack.length = stackIndex
    stack[stackIndex] = row.label

    if (row.kind !== "file") {
      return row
    }

    return {
      ...row,
      file: {
        id: row.key,
        name: row.label,
        machineId,
        path: joinToolPath(rootPath, stack.slice(0, stackIndex + 1)),
      },
    }
  })
}

export function plainToolDetailRows(detail: string): ToolResultRow[] {
  return detail
    .split("\n")
    .map((line, index): ToolResultRow | null => {
      const text = line.trim()
      if (!text) return null

      if (text.startsWith("hint:")) {
        return {
          key: `detail-hint-${index}`,
          label: text.replace(/^hint:\s*/, ""),
          level: 0,
          kind: "hint",
        }
      }

      const leadingSpaces = line.match(/^ */)?.[0].length ?? 0
      return {
        key: `detail-plain-${index}`,
        label: text,
        level: Math.max(0, Math.floor(leadingSpaces / 2)),
        kind: "plain",
      }
    })
    .filter((row): row is ToolResultRow => Boolean(row))
}

export function normalizeToolLabel(label: string) {
  return getFileDisplayName(label.replace(/[\\/]+$/, "")).toLowerCase()
}

export function joinToolPath(rootPath: string, parts: string[]) {
  const separator = rootPath.includes("\\") ? "\\" : "/"
  const cleanRoot = rootPath.replace(/[\\/]+$/, "")
  const cleanParts = parts.map((part) => part.replace(/^[\\/]+|[\\/]+$/g, ""))

  return [cleanRoot, ...cleanParts].filter(Boolean).join(separator)
}

export function decorateToolTreeRows(rows: ToolResultRow[]) {
  return rows.map((row, index) => {
    if (row.level <= 0) {
      return row
    }

    const ancestorLines = Array.from({ length: row.level - 1 }, (_, offset) =>
      hasFollowingLevel(rows, index, offset + 1)
    )

    return {
      ...row,
      branch: {
        ancestorLines,
        isLast: !hasFollowingLevel(rows, index, row.level),
      },
    }
  })
}

export function hasFollowingLevel(
  rows: ToolResultRow[],
  currentIndex: number,
  level: number
) {
  for (let index = currentIndex + 1; index < rows.length; index += 1) {
    const nextLevel = rows[index]?.level ?? 0
    if (nextLevel < level) return false
    if (nextLevel === level) return true
  }
  return false
}
