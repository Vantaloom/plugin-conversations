// ACP 运行时统筹插件（builtin.acp）开放的扩展点。
//
//   · 贡献列表 ACP_AGENT_KINDS：每个独立智能体前端插件（builtin.acp-*）登记一条完整的智能体种类描述：
//     基础 runtimeId、插件 id、默认名称、排序、是否内置引擎、品牌图标、名为 `default` 的模型默认图标、原生 `auto` 权限分类器支持、
//     子代理模型能力（列表勾选或固定档位）、官方/直连池思考强度推断函数；
//   · 停用某个智能体前端插件时，该条目随 Cordis 作用域自动撤下，acp 主体无需任何写死的厂商表或分支。

import type * as React from "react"
import type { AcpRuntimeOverride, ConversationLaunchSnapshot } from "./contract"

import type { ModelIconComponent } from "@vantaloom/plugin-sdk/plugins/model-gateway/model-icon"

export const ACP_AGENT_KINDS = "acp.agent-kinds"

export interface AcpPoolEffortSpec {
  levels: readonly string[]
  defaultLevel?: string
}

export interface AcpSubagentModelCapability {
  /** "list" = 勾选可用子代理模型列表；"tiers" = 按固定档位（如 flash_lite / flash / pro）指定模型。 */
  mode: "list" | "tiers"
  tiers?: readonly string[]
  /** 是否在非网关池也开放子代理模型列（内置智能体为 true；外部智能体缺省仅网关池 "custom" 开放）。 */
  allPools?: boolean
  /** 是否支持「允许不指定模型以继承主会话模型」开关。 */
  supportsInheritSwitch?: boolean
}

export interface AcpAgentKindEntry {
  /** 贡献列表唯一键（与 runtimeId 相同，供内核按 id 覆盖去重）。 */
  id: string
  /** 基础智能体运行时 id（派生智能体 `<runtimeId>--…` 自动继承）；同 runtimeId 后登记的取代先登记的。 */
  runtimeId: string
  /** 前后端一一对应的独立适配器插件 id（如 `official.acp-claude-code`）。 */
  pluginId: string
  /** 后端描述符尚未返回时的默认显示名。 */
  defaultName: string
  /** 在设置页与列表中的排序权重。 */
  order: number
  /** 智能体就是插件自己：不用另外安装程序，也没有启动别名和官方订阅。 */
  isBuiltinEngine?: boolean
  /** 智能体自身的正版品牌图标组件。 */
  brandIcon?: React.ComponentType<{ className?: string }>
  /** 名为 `default` 的模型在模型清单中使用的默认品牌图标；省略则不画默认图标。 */
  defaultModelIcon?: ModelIconComponent
  /** 官方订阅轨道是否提供智能体原生 `auto` 权限分类器模式。 */
  supportsNativeAutoPermission?: boolean
  /**
   * 自己没有自动模式的档走宿主的自动审批（JEV + 自动审批 + 危险反思，L75）：「自动」档只在 builtin.auto-approval
   * 插件开着时出现。官方订阅档自带自动模式的仍用它自己的（supportsNativeAutoPermission），没有的（Antigravity）也用宿主的。
   */
  supportsHostAutoMode?: boolean
  /** 专属直连的默认协议，由适配器声明。 */
  directProtocol?: "anthropic-messages" | "openai-responses" | "openai-chat"
  /** 直连档的附加设置。只固化公开选项，启动时经 VTL_ACP_DIRECT_OPTIONS 交给适配器。 */
  directSettings?: {
    Editor: React.ComponentType<{
      profile: AcpRuntimeOverride
      savePatch: (patch: AcpRuntimeOverride) => Promise<boolean>
    }>
    /** 只返回可公开的参数。空对象代表显式使用默认值，未配置此协议时返回 undefined。 */
    snapshot: (profile: AcpRuntimeOverride) => ConversationLaunchSnapshot["directOptions"]
  }
  /**「配置可用模型」弹窗中的子代理模型配置能力（E6 D）。 */
  subagentModels?: AcpSubagentModelCapability
  /**
   * 模型思考强度推断函数：只在智能体没报这个模型的档位时用（`effortsReported` 为假——专属直连池里来自端点 `/models` 的模型、
   * 升级前存下还没重新拉取的旧条目）；智能体报了（L87）一律用它报的。
   */
  resolvePoolEffort?: (modelId: string) => AcpPoolEffortSpec | null
}

/**
 * 统一解析智能体的基础 runtimeId：优先采用显式持久化的 `baseRuntimeId`（或覆盖项上的 `overrideBaseRuntimeId`），
 * 仅在均缺失时回退 `<base>--<suffix>` 命名约定（P1-06.3）。
 */
export function resolveAcpBaseRuntimeId(
  runtimeId: string | undefined,
  baseRuntimeId?: string,
  overrideBaseRuntimeId?: string
): string {
  const explicit = (baseRuntimeId || overrideBaseRuntimeId || "").trim().toLowerCase()
  if (explicit) return explicit
  const raw = (runtimeId ?? "").trim().toLowerCase()
  if (!raw) return ""
  return raw.includes("--") ? raw.split("--")[0]! : raw
}

/**
 * 按基础智能体 id 或派生智能体 id（优先显式 `explicitBaseId`，否则 `<base>--<suffix>`）查找已登记的智能体种类条目。
 */
export function pickAcpAgentKind<T extends Pick<AcpAgentKindEntry, "runtimeId">>(
  entries: readonly T[],
  runtimeOrBaseId: string | undefined,
  explicitBaseId?: string
): T | undefined {
  const base = resolveAcpBaseRuntimeId(runtimeOrBaseId, explicitBaseId)
  if (!base) return undefined
  let hit: T | undefined
  for (const entry of entries) {
    if (entry.runtimeId.toLowerCase() === base) {
      hit = entry
    }
  }
  return hit
}
