import type { AcpOfficialModel, AcpTrackMode } from "../modules/acp/api"
import {
  type AcpAgentKindEntry,
  type AcpPoolEffortSpec,
  pickAcpAgentKind,
} from "../modules/acp/extension-points"

export interface GatedComposerOptionInput {
  id: string
  label: string
  description?: string
  disabled?: boolean
}

export interface GatedComposerOptionResult {
  id: string
  label: string
  description?: string
  disabled: boolean
  source: "official" | "direct" | "custom"
}

/**
 * 纯函数三档模型池物理隔离计算（会话中途严格锁池，禁止跨池混列或中途切池）：
 *   · `trackMode === "official"`：严格锁定在官方订阅池（即使 `supportsOfficial` 暂时为 false 也绝不跨池回退到全局网关渠道）；
 *   · `trackMode === "direct"`：严格锁定在智能体专属直连池（即使 `supportsDirect` 暂时为 false 也绝不跨池回退到全局网关渠道）；
 *   · `trackMode === "custom"`（或内置 Vantaloom）：仅暴露全局模型渠道池；
 *   · 当 `allowedModelIds` 显式传入数组（含空数组 `[]`）时严格按集合过滤（`[]` => 0 个可用模型）。
 */
export function computeAcpComposerModelState(params: {
  supportsOfficial: boolean
  supportsDirect?: boolean
  trackMode: AcpTrackMode
  officialModels: readonly AcpOfficialModel[]
  directModels?: readonly AcpOfficialModel[]
  customModels: readonly GatedComposerOptionInput[]
  allowedModelIds?: readonly string[]
  currentModelId?: string
}): {
  activePool: "official" | "direct" | "custom"
  isOfficial: boolean
  isDirect: boolean
  options: GatedComposerOptionResult[]
  effectiveModelId: string | undefined
} {
  const {
    supportsOfficial,
    supportsDirect = false,
    trackMode,
    officialModels,
    directModels = [],
    customModels,
    allowedModelIds,
    currentModelId,
  } = params

  const allowSet = Array.isArray(allowedModelIds) ? new Set(allowedModelIds) : null

  if (trackMode === "official") {
    const baseOfficial = supportsOfficial ? officialModels : []
    const filtered = allowSet
      ? baseOfficial.filter((m) => allowSet.has(m.id))
      : baseOfficial
    const options: GatedComposerOptionResult[] = filtered.map((m) => ({
      id: m.id,
      label: m.label || m.id,
      description: m.description,
      disabled: false,
      source: "official",
    }))
    const idSet = new Set(options.map((o) => o.id))
    let effectiveModelId = currentModelId && idSet.has(currentModelId) ? currentModelId : undefined
    if (!effectiveModelId && !currentModelId) {
      effectiveModelId = filtered.find((m) => m.isDefault)?.id
    }
    return {
      activePool: "official",
      isOfficial: true,
      isDirect: false,
      options,
      effectiveModelId,
    }
  }

  if (trackMode === "direct") {
    const baseDirect = supportsDirect ? directModels : []
    const filtered = allowSet
      ? baseDirect.filter((m) => allowSet.has(m.id))
      : baseDirect
    const options: GatedComposerOptionResult[] = filtered.map((m) => ({
      id: m.id,
      label: m.label || m.id,
      description: m.description,
      disabled: false,
      source: "direct",
    }))
    const idSet = new Set(options.map((o) => o.id))
    const effectiveModelId = currentModelId && idSet.has(currentModelId) ? currentModelId : undefined
    return {
      activePool: "direct",
      isOfficial: false,
      isDirect: true,
      options,
      effectiveModelId,
    }
  }

  const filteredCustom = allowSet
    ? customModels.filter((m) => allowSet.has(m.id))
    : customModels
  const options: GatedComposerOptionResult[] = filteredCustom.map((m) => ({
    id: m.id,
    label: m.label,
    description: m.description,
    disabled: Boolean(m.disabled),
    source: "custom",
  }))
  const enabledCustom = options.filter((o) => !o.disabled)
  const enabledIdSet = new Set(enabledCustom.map((o) => o.id))
  const effectiveModelId =
    currentModelId && enabledIdSet.has(currentModelId) ? currentModelId : undefined
  return {
    activePool: "custom",
    isOfficial: false,
    isDirect: false,
    options,
    effectiveModelId,
  }
}

/**
 * 纯函数双级递进模型可见性过滤：
 *   · 第一级（ACP 设置启用）：未勾选模型在「配置可用模型」与输入框下拉菜单中完全不可见；
 *   · 第二级（「配置可用模型」勾选）：仅在第一级启用子集之上控制输入框下拉菜单显示。
 */
export function filterTwoStageRuntimeModels(params: {
  allModels: readonly AcpOfficialModel[]
  stage1Initialized?: boolean
  stage1EnabledIds?: readonly string[]
  stage2Initialized?: boolean
  stage2VisibleIds?: readonly string[]
}): {
  stage1Models: readonly AcpOfficialModel[]
  composerModels: readonly AcpOfficialModel[]
} {
  const {
    allModels,
    stage1Initialized = false,
    stage1EnabledIds = [],
    stage2Initialized = false,
    stage2VisibleIds = [],
  } = params
  const stage1Allow = stage1Initialized ? new Set(stage1EnabledIds) : null
  const stage1Models = stage1Allow
    ? allModels.filter((m) => stage1Allow.has(m.id))
    : allModels
  if (!stage2Initialized) {
    return { stage1Models, composerModels: stage1Models }
  }
  const stage2Allow = new Set(stage2VisibleIds)
  return {
    stage1Models,
    composerModels: stage1Models.filter((m) => stage2Allow.has(m.id)),
  }
}

/**
 * 纯函数解析 ACP 智能体在官方订阅或专属直连池中的思考强度档位（左 → 右依次增强）：
 *   1. 智能体自己报的档位（`poolModel.effortsReported`，L87）：原样用，报了「不分档」就是不分档、默认档也用它报的，绝不再猜；
 *   2. 没报的（自定义 ACP 客户端、专属直连池里来自端点 `/models` 的模型、升级前存下还没重新拉取的旧条目）才猜：
 *      当前智能体前端插件在 `ACP_AGENT_KINDS` 声明的 `resolvePoolEffort` 先，
 *   3. 再不中按与智能体无关的通用模型族前缀推断。
 */
export function resolveAcpPoolEffortSpec(
  runtimeId: string,
  baseRuntimeId: string | undefined,
  modelId: string,
  poolModel: AcpOfficialModel | undefined,
  agentKinds?: ReadonlyArray<Pick<AcpAgentKindEntry, "runtimeId" | "resolvePoolEffort">>
): AcpPoolEffortSpec | null {
  if (poolModel?.effortsReported || (poolModel?.supportedEfforts?.length ?? 0) > 0) {
    const levels = poolModel?.supportedEfforts ?? []
    const defaultLevel = poolModel?.defaultEffort
    return {
      levels,
      defaultLevel: defaultLevel && levels.includes(defaultLevel) ? defaultLevel : undefined,
    }
  }

  const kindHit = agentKinds ? pickAcpAgentKind(agentKinds, baseRuntimeId || runtimeId) : undefined
  if (kindHit?.resolvePoolEffort) {
    const spec = kindHit.resolvePoolEffort(modelId)
    if (spec) return spec
  }

  const mid = modelId.trim().toLowerCase()

  if (
    mid.startsWith("claude-") ||
    mid === "opus" ||
    mid === "sonnet" ||
    mid === "fable" ||
    mid === "haiku"
  ) {
    if (mid.includes("claude-3-haiku") || mid.includes("claude-3-5-haiku")) {
      return { levels: [] }
    }
    if (mid.includes("haiku")) {
      return { levels: ["low", "medium", "high"], defaultLevel: "medium" }
    }
    if (mid.includes("opus-4-6") || mid.includes("sonnet-4-6")) {
      return { levels: ["low", "medium", "high", "max"], defaultLevel: "high" }
    }
    if (mid.includes("claude-3-7") || mid.includes("opus-4-0") || mid.includes("sonnet-4-0")) {
      return { levels: ["low", "medium", "high"], defaultLevel: "medium" }
    }
    return {
      levels: ["low", "medium", "high", "xhigh", "max"],
      defaultLevel: "high",
    }
  }

  if (
    mid.startsWith("gpt-5") ||
    mid.startsWith("o1") ||
    mid.startsWith("o3") ||
    mid.startsWith("o4")
  ) {
    return {
      levels: ["low", "medium", "high", "xhigh"],
      defaultLevel: "medium",
    }
  }

  if (mid.startsWith("gemini-")) {
    if (mid.includes("flash-lite")) {
      return { levels: [] }
    }
    return {
      levels: ["low", "medium", "high"],
      defaultLevel: "high",
    }
  }

  if (mid.includes("deepseek-reasoner") || mid.includes("qwq") || mid.includes("-r1")) {
    return { levels: [] }
  }
  if (mid.includes("deepseek")) {
    return { levels: ["low", "medium", "high"], defaultLevel: "medium" }
  }

  return null
}

/**
 * 这个模型这一轮用哪一档（纯函数，输入框选档与提交共用）：选中的档还在这个模型的档位里就用它；不在（切了模型、旧档新模型没有）
 * 就换成模型的默认档；智能体没报默认档（Claude Code 不报）时按 high → medium → 第一档；模型不分档 = 空串。
 */
export function pickPoolEffort(
  levels: readonly string[],
  selected: string | undefined,
  defaultLevel: string | undefined
): string {
  if (levels.length === 0) return ""
  if (selected && levels.includes(selected)) return selected
  if (defaultLevel && levels.includes(defaultLevel)) return defaultLevel
  if (levels.includes("high")) return "high"
  if (levels.includes("medium")) return "medium"
  return levels[0]!
}
