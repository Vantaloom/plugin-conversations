import * as React from "react"

import "katex/dist/katex.min.css"

type KatexModule = { renderToString(tex: string, options?: object): string }

let katexModule: KatexModule | null = null
let katexLoading: Promise<KatexModule | null> | null = null

export function loadKatex(): Promise<KatexModule | null> {
  if (!katexLoading) {
    katexLoading = import("katex")
      .then((mod) => {
        const resolved =
          (mod as { default?: KatexModule }).default ??
          (mod as unknown as KatexModule)
        katexModule = resolved
        return resolved
      })
      .catch(() => null)
  }
  return katexLoading
}

function useKatex(): KatexModule | null {
  const [mod, setMod] = React.useState<KatexModule | null>(katexModule)
  React.useEffect(() => {
    if (mod) return
    let alive = true
    void loadKatex().then((loaded) => {
      if (alive && loaded) {
        setMod(loaded)
      }
    })
    return () => {
      alive = false
    }
  }, [mod])
  return mod
}

const TEX_RENDER_CACHE_LIMIT = 512
const texRenderCache = new Map<string, string>()

function renderTexHTML(
  katex: KatexModule,
  tex: string,
  displayMode: boolean
): string {
  const cacheKey = `${displayMode ? "D" : "I"}:${tex}`
  const cached = texRenderCache.get(cacheKey)
  if (cached !== undefined) {
    return cached
  }
  let html = ""
  try {
    html = katex.renderToString(tex, {
      throwOnError: false,
      displayMode,
      strict: "ignore",
      output: "html",
    })
  } catch {
    html = ""
  }
  texRenderCache.set(cacheKey, html)
  if (texRenderCache.size > TEX_RENDER_CACHE_LIMIT) {
    const oldest = texRenderCache.keys().next().value
    if (oldest !== undefined) {
      texRenderCache.delete(oldest)
    }
  }
  return html
}

export function InlineMath({ tex }: { tex: string }) {
  const katex = useKatex()
  const html = katex ? renderTexHTML(katex, tex, false) : ""
  if (!html) {
    return <span>{tex}</span>
  }
  return (
    <span
      className="vtl-agent-math-inline"
      dangerouslySetInnerHTML={{ __html: html }}
    />
  )
}

export function MathBlock({ tex }: { tex: string }) {
  const katex = useKatex()
  const html = katex ? renderTexHTML(katex, tex, true) : ""
  if (!html) {
    return (
      <div className="vtl-agent-markdown-math">
        <span>{tex}</span>
      </div>
    )
  }
  return (
    <div
      className="vtl-agent-markdown-math"
      dangerouslySetInnerHTML={{ __html: html }}
    />
  )
}
