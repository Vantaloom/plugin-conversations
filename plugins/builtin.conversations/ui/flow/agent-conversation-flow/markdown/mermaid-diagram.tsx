import * as React from "react"

import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "../../i18n"

type MermaidModule = {
  initialize(config: Record<string, unknown>): void
  parse(text: string, options?: { suppressErrors?: boolean }): Promise<unknown>
  render(id: string, text: string): Promise<{ svg: string }>
}

let mermaidLoading: Promise<MermaidModule | null> | null = null

function loadMermaid(): Promise<MermaidModule | null> {
  if (!mermaidLoading) {
    mermaidLoading = import("mermaid")
      .then((mod) => {
        const resolved =
          (mod as { default?: MermaidModule }).default ??
          (mod as unknown as MermaidModule)
        ensureMermaidTheme(resolved)
        return resolved
      })
      .catch(() => null)
  }
  return mermaidLoading
}

function prefersDarkTheme(): boolean {
  if (typeof document === "undefined") {
    return true
  }
  return (
    !document.documentElement.classList.contains("light") &&
    !document.body.classList.contains("light")
  )
}

let mermaidAppliedDark: boolean | null = null

function ensureMermaidTheme(mermaid: MermaidModule) {
  const dark = prefersDarkTheme()
  if (mermaidAppliedDark === dark) {
    return
  }
  mermaidAppliedDark = dark
  mermaid.initialize({
    startOnLoad: false,
    securityLevel: "strict",
    theme: dark ? "dark" : "default",
    fontFamily: "inherit",
    suppressErrorRendering: true,
  })
}

let mermaidSeq = 0

const MERMAID_SVG_CACHE_LIMIT = 64
const mermaidSvgCache = new Map<string, string>()

function mermaidCacheKey(source: string): string {
  return `${prefersDarkTheme() ? "D" : "L"}:${source}`
}

function rememberMermaidSvg(key: string, svg: string) {
  mermaidSvgCache.delete(key)
  mermaidSvgCache.set(key, svg)
  if (mermaidSvgCache.size > MERMAID_SVG_CACHE_LIMIT) {
    const oldest = mermaidSvgCache.keys().next().value
    if (oldest !== undefined) mermaidSvgCache.delete(oldest)
  }
}

function sweepMermaidLeftovers(id?: string) {
  if (typeof document === "undefined") {
    return
  }
  const selector = id
    ? `#${id}, #d${id}, #i${id}`
    : `body > [id^="dvtl-mermaid-"], body > [id^="ivtl-mermaid-"], body > [id^="vtl-mermaid-"]`
  try {
    document.querySelectorAll(selector).forEach((node) => {
      if (node.parentElement === document.body || id) {
        node.remove()
      }
    })
  } catch {
    // Ignore DOM cleanup failure
  }
}

const MERMAID_SHADOW_STYLE =
  "<style>*,::before,::after{box-sizing:border-box;margin:0;padding:0;border:0 solid}" +
  "svg{display:block;vertical-align:middle;max-width:100%;height:auto}</style>"

function MermaidSvg({ svg }: { svg: string }): React.ReactElement {
  const hostRef = React.useRef<HTMLDivElement>(null)
  React.useLayoutEffect(() => {
    const host = hostRef.current
    if (!host) return
    const root = host.shadowRoot ?? host.attachShadow({ mode: "open" })
    root.innerHTML = MERMAID_SHADOW_STYLE + svg
  }, [svg])
  return <div ref={hostRef} className="vtl-mermaid-svg" />
}

export function MermaidDiagram({ code }: { code: string }): React.ReactElement {
  const _t = useT(NS)
  const [svg, setSvg] = React.useState(
    () => mermaidSvgCache.get(mermaidCacheKey(code.trim())) ?? ""
  )
  const [failed, setFailed] = React.useState(false)

  React.useEffect(() => {
    let alive = true
    const source = code.trim()
    const cacheKey = mermaidCacheKey(source)
    const cached = mermaidSvgCache.get(cacheKey)
    setFailed(false)
    if (cached) {
      setSvg(cached)
      return
    }
    setSvg("")
    if (!source) {
      return
    }
    void loadMermaid()
      .then(async (mermaid) => {
        if (!alive || !mermaid) {
          return null
        }
        ensureMermaidTheme(mermaid)
        if (typeof mermaid.parse === "function") {
          const ok = await mermaid
            .parse(source, { suppressErrors: true })
            .catch(() => false)
          if (ok === false) {
            if (alive) {
              setFailed(true)
            }
            return null
          }
        }
        if (!alive) {
          return null
        }
        mermaidSeq += 1
        const id = `vtl-mermaid-${mermaidSeq}`
        try {
          return await mermaid.render(id, source)
        } finally {
          sweepMermaidLeftovers(id)
        }
      })
      .then((result) => {
        if (result?.svg) {
          rememberMermaidSvg(cacheKey, result.svg)
        }
        if (alive && result?.svg) {
          setSvg(result.svg)
        }
      })
      .catch(() => {
        if (alive) {
          setFailed(true)
        }
      })
    return () => {
      alive = false
    }
  }, [code])

  if (svg) {
    return <MermaidSvg svg={svg} />
  }
  if (failed) {
    return (
      <figure className="vtl-mermaid-fallback">
        <figcaption className="vtl-mermaid-fallback-label">
          {_t("mermaid.syntaxError")}
        </figcaption>
        <pre className="vtl-mermaid-source">{code}</pre>
      </figure>
    )
  }
  return <pre className="vtl-mermaid-source">{code}</pre>
}
