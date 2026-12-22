/**
 * Lightweight ANSI escape sequence parser.
 *
 * Converts raw terminal output to an array of styled text segments that can
 * be rendered as `<span>` elements.  Handles SGR colour/attribute codes and
 * strips non-visual sequences (cursor movement, erase, mode switches, OSC
 * window titles, etc.) so the output is safe for static display.
 */

// ── SGR standard colours ────────────────────────────────────────────────────

const standardFg: Record<number, string> = {
  30: "#1e1e1e",
  31: "#cd3131",
  32: "#0dbc79",
  33: "#e5e510",
  34: "#2472c8",
  35: "#bc3fbc",
  36: "#11a8cd",
  37: "#e5e5e5",
}

const brightFg: Record<number, string> = {
  90: "#666666",
  91: "#f14c4c",
  92: "#23d18b",
  93: "#f5f543",
  94: "#3b8eea",
  95: "#d670d6",
  96: "#29b8db",
  97: "#e5e5e5",
}

const standardBg: Record<number, string> = {
  40: "#1e1e1e",
  41: "#cd3131",
  42: "#0dbc79",
  43: "#e5e510",
  44: "#2472c8",
  45: "#bc3fbc",
  46: "#11a8cd",
  47: "#e5e5e5",
}

const brightBg: Record<number, string> = {
  100: "#666666",
  101: "#f14c4c",
  102: "#23d18b",
  103: "#f5f543",
  104: "#3b8eea",
  105: "#d670d6",
  106: "#29b8db",
  107: "#e5e5e5",
}

// 256-colour palette (indices 0–255)
let palette256: string[] | undefined

function get256Palette(): string[] {
  if (palette256) return palette256
  palette256 = []
  // 0–7: standard
  const base = [
    "#000000", "#cd3131", "#0dbc79", "#e5e510",
    "#2472c8", "#bc3fbc", "#11a8cd", "#e5e5e5",
  ]
  // 8–15: bright
  const bright = [
    "#666666", "#f14c4c", "#23d18b", "#f5f543",
    "#3b8eea", "#d670d6", "#29b8db", "#ffffff",
  ]
  palette256.push(...base, ...bright)
  // 16–231: 6×6×6 colour cube
  const levels = [0, 95, 135, 175, 215, 255]
  for (let r = 0; r < 6; r++) {
    for (let g = 0; g < 6; g++) {
      for (let b = 0; b < 6; b++) {
        palette256.push(`rgb(${levels[r]},${levels[g]},${levels[b]})`)
      }
    }
  }
  // 232–255: greyscale
  for (let i = 0; i < 24; i++) {
    const v = 8 + i * 10
    palette256.push(`rgb(${v},${v},${v})`)
  }
  return palette256
}

// ── Types ───────────────────────────────────────────────────────────────────

export type AnsiSegment = {
  text: string
  style?: AnsiStyle
}

export type AnsiStyle = {
  color?: string
  backgroundColor?: string
  fontWeight?: "bold"
  fontStyle?: "italic"
  textDecoration?: "underline" | "line-through"
  opacity?: string // for dim
}

// ── Parser ──────────────────────────────────────────────────────────────────

/**
 * Parse a raw string containing ANSI escape sequences into an array of
 * `{text, style}` segments suitable for rendering.
 *
 * Non-printable sequences (cursor movement, clear screen, DEC private modes,
 * OSC titles, etc.) are silently stripped.
 */
export function parseAnsi(raw: string): AnsiSegment[] {
  const segments: AnsiSegment[] = []
  let style: AnsiStyle = {}

  // Match ESC sequences:
  //   \x1b[...m        — SGR (Select Graphic Rendition)
  //   \x1b[...X        — CSI with other final bytes (cursor, erase, etc.)
  //   \x1b]...BEL/ST   — OSC (Operating System Command)
  //   \x1b[?...h/l     — DEC private mode set/reset
  //   \r               — carriage return (strip for static display)
  // eslint-disable-next-line no-control-regex
  const re = /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b\[[?]?[\d;]*[a-zA-Z]|\r/g
  let lastIndex = 0

  for (const match of raw.matchAll(re)) {
    const offset = match.index!
    // Collect text between sequences
    if (offset > lastIndex) {
      const text = raw.slice(lastIndex, offset)
      if (text) {
        segments.push({ text, style: Object.keys(style).length ? { ...style } : undefined })
      }
    }
    lastIndex = offset + match[0].length

    const seq = match[0]
    // Only process SGR (ends with 'm' and isn't DEC private mode)
    if (seq.startsWith("\x1b[") && seq.endsWith("m") && !seq.startsWith("\x1b[?")) {
      const params = seq.slice(2, -1)
      style = applySgr(style, params)
    }
    // All other sequences (cursor, erase, DEC, OSC, \r) are stripped silently
  }

  // Remaining text after last sequence
  if (lastIndex < raw.length) {
    const text = raw.slice(lastIndex)
    if (text) {
      segments.push({ text, style: Object.keys(style).length ? { ...style } : undefined })
    }
  }

  return segments
}

function applySgr(current: AnsiStyle, params: string): AnsiStyle {
  const parts = params === "" ? [0] : params.split(";").map(Number)
  let next = { ...current }

  let i = 0
  while (i < parts.length) {
    const code = parts[i]!

    if (code === 0) {
      // Reset all
      next = {}
    } else if (code === 1) {
      next.fontWeight = "bold"
    } else if (code === 2) {
      next.opacity = "0.6"
    } else if (code === 3) {
      next.fontStyle = "italic"
    } else if (code === 4) {
      next.textDecoration = "underline"
    } else if (code === 9) {
      next.textDecoration = "line-through"
    } else if (code === 22) {
      delete next.fontWeight
      delete next.opacity
    } else if (code === 23) {
      delete next.fontStyle
    } else if (code === 24 || code === 29) {
      delete next.textDecoration
    } else if (code >= 30 && code <= 37) {
      next.color = standardFg[code]
    } else if (code === 38) {
      // Extended foreground
      const result = parseExtendedColor(parts, i + 1)
      if (result) {
        next.color = result.color
        i = result.nextIndex - 1
      }
    } else if (code === 39) {
      delete next.color
    } else if (code >= 40 && code <= 47) {
      next.backgroundColor = standardBg[code]
    } else if (code === 48) {
      // Extended background
      const result = parseExtendedColor(parts, i + 1)
      if (result) {
        next.backgroundColor = result.color
        i = result.nextIndex - 1
      }
    } else if (code === 49) {
      delete next.backgroundColor
    } else if (code >= 90 && code <= 97) {
      next.color = brightFg[code]
    } else if (code >= 100 && code <= 107) {
      next.backgroundColor = brightBg[code]
    }

    i++
  }

  return next
}

function parseExtendedColor(
  parts: number[],
  index: number
): { color: string; nextIndex: number } | undefined {
  const mode = parts[index]

  if (mode === 5 && index + 1 < parts.length) {
    // 256-colour
    const colorIndex = parts[index + 1]!
    const palette = get256Palette()
    const color = palette[colorIndex] ?? "#e5e5e5"
    return { color, nextIndex: index + 2 }
  }

  if (mode === 2 && index + 3 < parts.length) {
    // 24-bit RGB
    const r = parts[index + 1]!
    const g = parts[index + 2]!
    const b = parts[index + 3]!
    return { color: `rgb(${r},${g},${b})`, nextIndex: index + 4 }
  }

  return undefined
}

/**
 * Strip all ANSI escape sequences from a string, returning plain text.
 *
 * Handles:
 *  - CSI sequences: ESC[ ... letter  or  \x9b ... letter  (C1 single-byte CSI)
 *  - OSC sequences: ESC] ... BEL/ST
 *  - ESC + single character (SS2, SS3, RIS, etc.)
 *  - Carriage returns
 *  - Any remaining C0/C1 control characters except \n and \t
 */
export function stripAnsi(raw: string, { preserveCarriageReturns = false } = {}): string {
  // eslint-disable-next-line no-control-regex
  return raw
    .replace(
      /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b\[[?!>]?[\d;]*[a-zA-Z~]|\x9b[?!>]?[\d;]*[a-zA-Z~]|\x1b[()#][A-Z0-9]|\x1b[A-Z=><78]/gi,
      ""
    )
    .replace(/\r/g, preserveCarriageReturns ? "\r" : "")
    .replace(
      // Strip any remaining non-printable control chars (C0 except \n \t, and C1 range)
      // eslint-disable-next-line no-control-regex
      /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f\x80-\x9f]/g,
      ""
    )
}

/** Render raw command pages together so CRLF and overwritten progress can span pages. */
export function shellOutputText(raw: string): string {
  return stripAnsi(raw, { preserveCarriageReturns: true })
    .replace(/\r\n/g, "\n")
    .split("\n")
    .map((line) => {
      // Trailing CRs only move the cursor; retain the line until replacement text arrives.
      const visible = line.replace(/\r+$/, "")
      return visible.slice(visible.lastIndexOf("\r") + 1)
    })
    .join("\n")
}

/** Map the retained page's start into the same displayed text used by the viewport. */
export function shellOutputAnchorOffset(prefix: string, retained: string): number {
  const before = stripAnsi(prefix, { preserveCarriageReturns: true })
  const after = stripAnsi(retained, { preserveCarriageReturns: true })
  const newline = before.lastIndexOf("\n")
  const sharedLine = before.slice(newline + 1) + after.split("\n")[0]
  const lastReturn = sharedLine.lastIndexOf("\r")
  const boundary = before.length - newline - 1
  if (lastReturn >= boundary - 1 && lastReturn < sharedLine.length - 1) {
    return shellOutputText(before.slice(0, newline + 1)).length
  }
  return Math.min(shellOutputText(before).length, shellOutputText(prefix + retained).length)
}
