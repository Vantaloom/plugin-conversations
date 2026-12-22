import type { ForkHandoffDepth } from "../../../../builtin.conversations/ui/modules/conversation-data/api"

export type ForkKeepRangePreset = "all" | "5" | "15" | "30" | "custom"

export function parseForkCustomRounds(raw: string): number | null {
  const trimmed = raw.trim()
  if (!/^[1-9]\d*$/.test(trimmed)) return null
  const num = Number(trimmed)
  if (!Number.isSafeInteger(num) || num < 1 || num > 100_000) return null
  return num
}

export function resolveForkKeepRange(
  preset: ForkKeepRangePreset,
  customInput: string,
  sourceRoundCount: number
): { valid: boolean; keepLastNRounds?: number; effectiveKeptRounds: number } {
  if (sourceRoundCount <= 0) {
    return { valid: true, keepLastNRounds: undefined, effectiveKeptRounds: 0 }
  }
  if (preset === "all") {
    return { valid: true, keepLastNRounds: undefined, effectiveKeptRounds: sourceRoundCount }
  }
  if (preset === "5" || preset === "15" || preset === "30") {
    const n = Number(preset)
    return {
      valid: true,
      keepLastNRounds: n,
      effectiveKeptRounds: Math.min(sourceRoundCount, n),
    }
  }
  const parsed = parseForkCustomRounds(customInput)
  if (parsed === null) {
    return { valid: false, keepLastNRounds: undefined, effectiveKeptRounds: 0 }
  }
  return {
    valid: true,
    keepLastNRounds: parsed,
    effectiveKeptRounds: Math.min(sourceRoundCount, parsed),
  }
}

export function usesCrossAgentDeepLinkHandoff(params: {
  retainContext: boolean
  sourceRoundCount: number
  sourceRuntimeId: string
  targetRuntimeId: string
  sourceTrackMode: string
  targetTrackMode: string
}): boolean {
  if (!params.retainContext || params.sourceRoundCount <= 0) return false
  return (
    params.sourceRuntimeId !== params.targetRuntimeId ||
    params.sourceTrackMode !== params.targetTrackMode ||
    params.sourceRoundCount > 24
  )
}

export function effectiveHandoffDepth(
  showHandoffSelector: boolean,
  chosen: ForkHandoffDepth
): ForkHandoffDepth | undefined {
  return showHandoffSelector ? chosen : undefined
}
