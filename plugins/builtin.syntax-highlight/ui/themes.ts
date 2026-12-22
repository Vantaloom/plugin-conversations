import type { SyntaxThemeId, SyntaxThemePair, SyntaxTokenPalette } from "./modules/syntax-highlight/api"

export const SYNTAX_THEMES: Record<Exclude<SyntaxThemeId, "custom">, SyntaxThemePair> = {
  vantaloom: {
    id: "vantaloom",
    dark: {
      plain: "#e8e8ec",
      comment: "#7d828f",
      keyword: "#f28b73",
      string: "#9cd6a6",
      constant: "#7dc4f4",
      function: "#cdb4ff",
      type: "#f2c47e",
      tag: "#7ee0a0",
      accent: "#f59e62",
    },
    light: {
      plain: "#23252a",
      comment: "#737985",
      keyword: "#c73a2c",
      string: "#1e6f43",
      constant: "#0f5bb5",
      function: "#6639ba",
      type: "#9a5b13",
      tag: "#1b7c3d",
      accent: "#c95614",
    },
  },
  github: {
    id: "github",
    dark: {
      plain: "#e6edf3",
      comment: "#8b949e",
      keyword: "#ff7b72",
      string: "#a5d6ff",
      constant: "#79c0ff",
      function: "#d2a8ff",
      type: "#ffa657",
      tag: "#7ee787",
      accent: "#ffa657",
    },
    light: {
      plain: "#24292e",
      comment: "#6a737d",
      keyword: "#d73a49",
      string: "#032f62",
      constant: "#005cc5",
      function: "#6f42c1",
      type: "#e36209",
      tag: "#22863a",
      accent: "#e36209",
    },
  },
  catppuccin: {
    id: "catppuccin",
    dark: {
      plain: "#cdd6f4",
      comment: "#7f849c",
      keyword: "#cba6f7",
      string: "#a6e3a1",
      constant: "#fab387",
      function: "#89b4fa",
      type: "#f9e2af",
      tag: "#94e2d5",
      accent: "#f38ba8",
    },
    light: {
      plain: "#4c4f69",
      comment: "#8c8fa1",
      keyword: "#8839ef",
      string: "#40a02b",
      constant: "#fe640b",
      function: "#1e66f5",
      type: "#df8e1d",
      tag: "#179299",
      accent: "#d20f39",
    },
  },
  nord: {
    id: "nord",
    dark: {
      plain: "#d8dee9",
      comment: "#7b88a1",
      keyword: "#81a1c1",
      string: "#a3be8c",
      constant: "#b48ead",
      function: "#88c0d0",
      type: "#8fbcbb",
      tag: "#81a1c1",
      accent: "#ebcb8b",
    },
    light: {
      plain: "#2e3440",
      comment: "#7b8394",
      keyword: "#5e81ac",
      string: "#4f7a38",
      constant: "#8f4f87",
      function: "#2b6f86",
      type: "#377375",
      tag: "#4c6b94",
      accent: "#a87019",
    },
  },
  solar: {
    id: "solar",
    dark: {
      plain: "#ece7df",
      comment: "#8b8378",
      keyword: "#ff8c61",
      string: "#b8db80",
      constant: "#7cc6fe",
      function: "#f7c873",
      type: "#e0aaff",
      tag: "#7bd389",
      accent: "#ff9f1c",
    },
    light: {
      plain: "#2b2620",
      comment: "#7d7468",
      keyword: "#bf3b1b",
      string: "#3a6b1e",
      constant: "#135d99",
      function: "#8a5200",
      type: "#6a329f",
      tag: "#256d3b",
      accent: "#b84a00",
    },
  },
}

const STYLE_ELEMENT_ID = "vtl-syntax-highlight-theme-vars"

function sanitizeHex(input: string, fallback: string): string {
  const trimmed = input.trim()
  return /^#[0-9a-fA-F]{6}$/.test(trimmed) ? trimmed : fallback
}

export function normalizePalette(raw: Partial<SyntaxTokenPalette> | undefined, base: SyntaxTokenPalette): SyntaxTokenPalette {
  if (!raw) return { ...base }
  return {
    plain: sanitizeHex(raw.plain ?? "", base.plain),
    comment: sanitizeHex(raw.comment ?? "", base.comment),
    keyword: sanitizeHex(raw.keyword ?? "", base.keyword),
    string: sanitizeHex(raw.string ?? "", base.string),
    constant: sanitizeHex(raw.constant ?? "", base.constant),
    function: sanitizeHex(raw.function ?? "", base.function),
    type: sanitizeHex(raw.type ?? "", base.type),
    tag: sanitizeHex(raw.tag ?? "", base.tag),
    accent: sanitizeHex(raw.accent ?? "", base.accent),
  }
}

function buildPaletteRules(selector: string, p: SyntaxTokenPalette): string {
  return `${selector} {
  --hl-plain: ${p.plain};
  --hl-comment: ${p.comment};
  --hl-keyword: ${p.keyword};
  --hl-string: ${p.string};
  --hl-constant: ${p.constant};
  --hl-function: ${p.function};
  --hl-type: ${p.type};
  --hl-green: ${p.tag};
  --hl-orange: ${p.accent};
  --vtl-cm-foreground: ${p.plain};
  --vtl-cm-comment: ${p.comment};
  --vtl-cm-keyword: ${p.keyword};
  --vtl-cm-string: ${p.string};
  --vtl-cm-number: ${p.constant};
  --vtl-sh-plain: ${p.plain};
  --vtl-sh-comment: ${p.comment};
  --vtl-sh-command: ${p.function};
  --vtl-sh-operator: ${p.keyword};
  --vtl-sh-flag: ${p.constant};
  --vtl-sh-arg: ${p.string};
}`
}

export function applySyntaxThemeStyle(light: SyntaxTokenPalette, dark: SyntaxTokenPalette): void {
  if (typeof document === "undefined") return
  let el = document.getElementById(STYLE_ELEMENT_ID) as HTMLStyleElement | null
  if (!el) {
    el = document.createElement("style")
    el.id = STYLE_ELEMENT_ID
    document.head.appendChild(el)
  }
  el.textContent = `${buildPaletteRules(":root", light)}\n${buildPaletteRules(".dark", dark)}`
}

export function clearSyntaxThemeStyle(): void {
  if (typeof document === "undefined") return
  document.getElementById(STYLE_ELEMENT_ID)?.remove()
}
