import * as React from "react"
import { BrandIcon } from "@vantaloom/ui/components/brand-icon"
import { cn } from "@vantaloom/ui/lib/utils"
import { useContributions } from "@vantaloom/workbench-kernel"

import { VENDOR_ICONS } from "./vendor-icons"
import { ACP_AGENT_KINDS, type AcpAgentKindEntry, pickAcpAgentKind } from "../modules/acp/extension-points"

export type LobeBrandIconComp = React.ComponentType<{
  size?: number | string
  className?: string
  style?: React.CSSProperties
}> & {
  Color?: React.ComponentType<{
    size?: number | string
    className?: string
    style?: React.CSSProperties
  }>
}

/** 将 @lobehub/icons 品牌组件包装为工作台统一尺寸与彩色优先的智能体图标。 */
export function createLobeAgentBrandIcon(
  LobeComp: LobeBrandIconComp,
  displayName: string
): React.ComponentType<{ className?: string }> {
  const Target = LobeComp.Color ?? LobeComp
  const Comp: React.FC<{ className?: string }> = ({ className }) => (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex size-4 shrink-0 items-center justify-center [&>svg]:size-full",
        className
      )}
    >
      <Target size="1em" />
    </span>
  )
  Comp.displayName = displayName
  return Comp
}

/** 通用厂商 / 工具图标预设键（与已启用智能体插件登记的 runtimeId 合并后供派生智能体图标选择器使用）。 */
export const BRAND_ICON_PRESET_KEYS: readonly string[] = [
  "vantaloom",
  "claude",
  "openai",
  "gemini",
  "deepseek",
  "qwen",
  "kimi",
  "zhipu",
  "minimax",
  "grok",
  "mistral",
  "ollama",
  "cursor",
  "windsurf",
  "github-copilot",
]

export function useBrandIconPresetKeys(): readonly string[] {
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  return React.useMemo(() => {
    const seen = new Set<string>()
    const out: string[] = []
    for (const entry of [...agentKinds].sort((a, b) => a.order - b.order)) {
      if (!seen.has(entry.runtimeId)) {
        seen.add(entry.runtimeId)
        out.push(entry.runtimeId)
      }
    }
    for (const key of BRAND_ICON_PRESET_KEYS) {
      if (!seen.has(key)) {
        seen.add(key)
        out.push(key)
      }
    }
    return out
  }, [agentKinds])
}

function isSafeCustomIconUrl(url: string): boolean {
  const lower = url.toLowerCase()
  return (
    lower.startsWith("data:image/") ||
    lower.startsWith("https://") ||
    lower.startsWith("http://") ||
    lower.startsWith("/")
  )
}

function renderBrandGlyph(
  key: string,
  agentKinds: readonly AcpAgentKindEntry[],
  className?: string
): React.ReactElement {
  const kindHit = pickAcpAgentKind(agentKinds, key)
  if (kindHit?.brandIcon) {
    const BrandComp = kindHit.brandIcon
    return <BrandComp className={className} />
  }
  if (key === "vantaloom") {
    return (
      <span className={cn("inline-flex size-4 shrink-0 items-center justify-center", className)}>
        <BrandIcon className="h-2.5 w-4 shrink-0" />
      </span>
    )
  }
  const LobeComp = VENDOR_ICONS[key]
  if (LobeComp) {
    const Target = LobeComp.Color ?? LobeComp
    return (
      <span
        aria-hidden="true"
        className={cn(
          "inline-flex size-4 shrink-0 items-center justify-center [&>svg]:size-full",
          className
        )}
      >
        <Target size="1em" />
      </span>
    )
  }
  return (
    <svg viewBox="0 0 24 24" fill="none" className={cn("size-4 shrink-0", className)} aria-hidden="true">
      <rect x="4" y="5" width="16" height="14" rx="3.5" stroke="currentColor" strokeWidth="1.8" />
      <circle cx="9.5" cy="12" r="1.4" fill="currentColor" />
      <circle cx="14.5" cy="12" r="1.4" fill="currentColor" />
    </svg>
  )
}

export function RuntimeBrandIcon({
  runtimeId,
  baseRuntimeId,
  iconKey,
  customIconUrl,
  className,
}: {
  runtimeId: string
  baseRuntimeId?: string
  iconKey?: string
  customIconUrl?: string
  className?: string
}) {
  const agentKinds = useContributions<AcpAgentKindEntry>(ACP_AGENT_KINDS)
  const custom = customIconUrl?.trim()
  if (custom) {
    if (custom.startsWith("<svg")) {
      const encoded = `data:image/svg+xml;utf8,${encodeURIComponent(custom)}`
      return (
        // eslint-disable-next-line @next/next/no-img-element
        <img src={encoded} alt="" className={cn("size-4 shrink-0 rounded-xs object-contain", className)} />
      )
    }
    if (isSafeCustomIconUrl(custom)) {
      return (
        // eslint-disable-next-line @next/next/no-img-element
        <img src={custom} alt="" className={cn("size-4 shrink-0 rounded-xs object-contain", className)} />
      )
    }
  }
  const rawKey = (iconKey?.trim() || baseRuntimeId?.trim() || runtimeId.trim()).toLowerCase()
  const normalizedKey = rawKey.includes("--") ? rawKey.split("--")[0]! : rawKey
  const resolvedKey = VENDOR_ICONS[rawKey] ? rawKey : normalizedKey
  return renderBrandGlyph(resolvedKey, agentKinds, className)
}

const iconComponentCache = new Map<string, React.ComponentType<{ className?: string }>>()

export function getAcpRuntimeIconComponent(runtimeId: string): React.ComponentType<{ className?: string }> {
  const key = runtimeId.trim().toLowerCase()
  const hit = iconComponentCache.get(key)
  if (hit) return hit
  const Comp: React.FC<{ className?: string }> = ({ className }) => (
    <RuntimeBrandIcon runtimeId={key} className={className} />
  )
  Comp.displayName = `AcpBrandIcon(${key})`
  iconComponentCache.set(key, Comp)
  return Comp
}
