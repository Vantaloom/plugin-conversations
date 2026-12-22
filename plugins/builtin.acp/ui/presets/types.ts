import type { LucideIcon } from "lucide-react"

export type PresetCategory = "coding" | "review" | "research" | "ops" | "docs"

export const PRESET_CATEGORY_ORDER: readonly PresetCategory[] = [
  "coding",
  "review",
  "research",
  "ops",
  "docs",
]

export interface AgentPreset {
  id: string
  name: string
  category: PresetCategory
  icon: LucideIcon
  hue: number
  author: string
  official?: boolean
  uses: number
  summary: string
  description: string
  runtimes: readonly string[]
  model: string
  permission: "approval" | "auto" | "danger"
  tools: readonly string[]
  skills: readonly string[]
  rules: readonly string[]
  prompt: string
}

export const EMPTY_AGENT_PRESETS: readonly AgentPreset[] = Object.freeze([])
